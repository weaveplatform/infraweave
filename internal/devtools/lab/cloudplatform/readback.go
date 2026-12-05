package cloudplatform

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
)

// DeletionState is a provider's readback of an owned resource.
type DeletionState string

const (
	// ByOwnerTag uses the result of the provider's owner search.
	ByOwnerTag DeletionState = ""
	// Present requires cleanup or another readback before state can be retired.
	Present DeletionState = "present"
	// Absent means the provider confirmed the resource is gone.
	Absent DeletionState = "absent"
	// Scheduled means the provider will delete the resource automatically.
	Scheduled DeletionState = "scheduled-deletion"
)

// ReadbackProvider reads the cloud that a run used, including resources the
// owner tag search cannot find. An unknown answer is returned as an error.
type ReadbackProvider interface {
	CheckIdentity(context.Context, map[string]string) error
	FindOwned(ctx context.Context, ids map[string]string, owner string) ([]string, error)
	ClusterPresent(ctx context.Context, ids map[string]string, name string) (bool, error)
	ResourceState(ctx context.Context, ids map[string]string, kind, id string) (DeletionState, error)
}

// CloudReadback is the provider's evidence after its Terraform roots are down.
type CloudReadback struct {
	Remaining []string           `json:"remaining"`
	Scheduled []ScheduledRemoval `json:"scheduledDeletion"`
	Error     string             `json:"error,omitempty"`
}

// ScheduledRemoval identifies a run resource the provider will delete.
type ScheduledRemoval struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// ErrReadback indicates that a provider could not confirm teardown.
var ErrReadback = errors.New("cloud teardown readback failed")

// Retire verifies cloud cleanup, publishes redacted readback and retires
// the state for a worker run. The Terraform stages must already be down.
func (w WorkerStages) Retire(ctx context.Context, providers map[string]ReadbackProvider) error {
	if err := retireWithReadback(ctx, w.State, w.Directory, providers); err != nil {
		return fmt.Errorf("retire worker run: %w", err)
	}
	return nil
}

func retireWithReadback(ctx context.Context, state runstate.Run, directory string, providers map[string]ReadbackProvider) error {
	const file = "cloud-readback.json"
	err := state.Retire(ctx, func(ctx context.Context, j *journal.Deployment) error {
		report, err := readClouds(ctx, j, providers)
		if err != nil {
			return errors.Join(err, evidence.Publish(directory, file, report, nil))
		}
		redacted, err := json.Marshal(report)
		if err != nil {
			return fmt.Errorf("encode provider readback: %w", err)
		}
		j.TeardownReadback = redacted
		return nil
	}, func(j *journal.Deployment) error {
		if len(j.TeardownReadback) == 0 {
			return nil
		}
		return evidence.Publish(directory, file, j.TeardownReadback, nil) //nolint:wrapcheck // Publish names the evidence file
	})
	if err != nil {
		return fmt.Errorf("finish cloud state retirement: %w", err)
	}
	return nil
}

func readClouds(ctx context.Context, j *journal.Deployment, providers map[string]ReadbackProvider) (map[string]CloudReadback, error) {
	names := slices.Sorted(maps.Keys(j.Clouds))
	results := make([]CloudReadback, len(names))
	var group sync.WaitGroup
	for i, name := range names {
		group.Go(func() {
			results[i] = readProvider(ctx, j, j.Clouds[name], providers[name])
		})
	}
	group.Wait()
	report := make(map[string]CloudReadback, len(names))
	redactor := j.Redactor()
	var failures []error
	for i, name := range names {
		result := results[i]
		result.Error = redactor.Scrub(result.Error)
		for i, id := range result.Remaining {
			result.Remaining[i] = redactor.Scrub(id)
		}
		for i, removal := range result.Scheduled {
			result.Scheduled[i] = ScheduledRemoval{Kind: redactor.Scrub(removal.Kind), ID: redactor.Scrub(removal.ID)}
		}
		if result.Error != "" {
			failures = append(failures, fmt.Errorf("%w: %s: %s", ErrReadback, name, result.Error))
		}
		report[name] = result
	}
	return report, errors.Join(failures...)
}

func readProvider(ctx context.Context, j *journal.Deployment, cloud *journal.Cloud, provider ReadbackProvider) CloudReadback {
	if provider == nil || cloud == nil || j.CleanupSeconds <= 0 {
		return CloudReadback{Error: "readback needs a provider, a cloud journal and a cleanup bound"}
	}
	if err := provider.CheckIdentity(ctx, cloud.Identifiers); err != nil {
		return CloudReadback{Error: err.Error()}
	}
	result, err := waitForReadback(ctx, provider, j.Owner, cloud, time.Duration(j.CleanupSeconds)*time.Second, j.Kind != journal.KindCloudFixture)
	if err != nil {
		result.Error = err.Error()
	}
	return result
}

func waitForReadback(ctx context.Context, provider ReadbackProvider, owner string, cloud *journal.Cloud, bound time.Duration, requireCluster bool) (CloudReadback, error) {
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	interval := time.NewTicker(15 * time.Second)
	defer interval.Stop()
	for {
		report, err := readCloud(ctx, provider, owner, cloud, requireCluster)
		if err != nil || len(report.Remaining) == 0 {
			return report, err
		}
		select {
		case <-ctx.Done():
			return report, fmt.Errorf("%d owned resources still present: %w", len(report.Remaining), context.Cause(ctx))
		case <-interval.C:
		}
	}
}

func readCloud(ctx context.Context, provider ReadbackProvider, owner string, cloud *journal.Cloud, requireCluster bool) (CloudReadback, error) {
	var cluster clusterRecord
	if requireCluster && (jsonv2.Unmarshal(cloud.Cluster, &cluster) != nil || !clusterName.MatchString(cluster.Name)) {
		return CloudReadback{}, fmt.Errorf("%w: the expected cluster is missing or malformed", ErrReadback)
	}
	for _, status := range cloud.Stages {
		if status == "unrecorded" {
			return CloudReadback{}, fmt.Errorf("%w: an attempted stage has no recorded Terraform state", ErrReadback)
		}
	}
	remaining, err := provider.FindOwned(ctx, cloud.Identifiers, owner)
	if err != nil {
		return CloudReadback{}, fmt.Errorf("owner search: %w", err)
	}
	if cluster.Owned && cloud.Stages[string(Cluster)] != "pending" {
		present, err := provider.ClusterPresent(ctx, cloud.Identifiers, cluster.Name)
		if err != nil {
			return CloudReadback{}, fmt.Errorf("cluster readback: %w", err)
		}
		if present {
			remaining = append(remaining, "cluster "+cluster.Name)
		}
	}
	report := CloudReadback{Remaining: slices.Clone(remaining)}
	return checkInventoryReadback(ctx, provider, owner, cloud, report)
}

func checkInventoryReadback(ctx context.Context, provider ReadbackProvider, owner string, cloud *journal.Cloud, report CloudReadback) (CloudReadback, error) {
	for _, raw := range slices.Concat(cloud.Inventory, cloud.PlatformInventory) {
		var item inventoryEntry
		if jsonv2.Unmarshal(raw, &item, jsonv2.RejectUnknownMembers(true)) != nil || item.Kind == "" || item.ID == "" || item.Owned == nil {
			return report, fmt.Errorf("%w: invalid journaled inventory", ErrReadback)
		}
		if !*item.Owned {
			continue
		}
		if item.Owner != owner {
			return report, fmt.Errorf("%w: foreign journaled inventory", ErrReadback)
		}
		status, err := provider.ResourceState(ctx, cloud.Identifiers, item.Kind, item.ID)
		if err != nil {
			return report, fmt.Errorf("resource readback: %w", err)
		}
		switch status {
		case ByOwnerTag:
		case Present:
			report.Remaining = append(report.Remaining, item.ID)
		case Absent, Scheduled:
			report.Remaining = slices.DeleteFunc(report.Remaining, func(id string) bool {
				return sameResource(id, item.ID, cloud.Identifiers)
			})
			if status == Scheduled {
				report.Scheduled = append(report.Scheduled, ScheduledRemoval{Kind: item.Kind, ID: item.ID})
			}
		default:
			return report, fmt.Errorf("%w: unrecognized resource readback", ErrReadback)
		}
	}
	slices.Sort(report.Remaining)
	report.Remaining = slices.Compact(report.Remaining)
	return report, nil
}

func sameResource(found, recorded string, identifiers map[string]string) bool {
	if strings.HasPrefix(found, "//") {
		_, found, _ = strings.Cut(strings.TrimPrefix(found, "//"), "/")
	}
	if strings.HasPrefix(strings.ToLower(recorded), "/subscriptions/") {
		return strings.EqualFold(found, recorded)
	}
	if number := identifiers["project_number"]; number != "" && identifiers["project_id"] != "" {
		if resource, ok := strings.CutPrefix(found, "projects/"+number+"/"); ok {
			found = "projects/" + identifiers["project_id"] + "/" + resource
		}
	}
	return found == recorded
}
