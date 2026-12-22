package managedcloudplatform

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// The checks a cloud's readback records.
const (
	readOwnerSearch = "owner-search"
	readCluster     = "cluster"
	readUnlabelled  = "unlabelled"
	readReadback    = "readback"
)

// entries decodes a cloud's journalled inventory and, for the hosting
// cloud, its hosting deployment's and its run-sources stage's. The
// engine held every entry to its shape when it was journalled.
func entries(c *journal.Cloud) []stages.Entry {
	var out []stages.Entry
	for _, raw := range slices.Concat(c.Inventory, c.PlatformInventory, c.SourcesInventory, c.RelyingPartiesInventory) {
		var e stages.Entry
		if json.Unmarshal(raw, &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

// readCloudBack reads cloud back until nothing the run owns there
// remains or the deadline passes. A cloud whose stages were never
// applied passes without a call.
func (t *teardown) readCloudBack(ctx context.Context, cloud string) error {
	entry := t.d.Clouds[cloud]
	var rb *Readback
	if !slices.ContainsFunc(stageStatuses(entry), func(s string) bool { return s != stages.StatusPending }) {
		rb = &Readback{Checks: []Check{}, Inventory: []InventoryOutcome{}, Passed: true, Reason: "never applied"}
	} else if pr, err := t.p.providers().Lookup(cloud); err != nil {
		rb = &Readback{
			Checks:    []Check{{Check: readReadback, Outcome: Unknown, Error: err.Error()}},
			Inventory: []InventoryOutcome{}, Reason: Unknown,
		}
	} else {
		rb = t.readback(ctx, pr, cloud, entry)
	}
	cc := t.cleanup(cloud)
	t.mu.Lock()
	cc.Readback = rb
	t.mu.Unlock()
	if !rb.Passed {
		return fmt.Errorf("%w: %s readback: %s", ErrCleanup, cloud, rb.Reason)
	}
	return nil
}

// stageStatuses are the statuses of entry's stages that a cloud's
// readback covers, the runner's services left out: they run on the
// runner, not in the cloud. A cloud the journal never reached has none.
func stageStatuses(entry *journal.Cloud) []string {
	var out []string
	if entry == nil {
		return nil
	}
	for role, status := range entry.Stages {
		if role != string(capabilityprofile.RootRunnerServices) {
			out = append(out, status)
		}
	}
	return out
}

// readback reads cloud back every ReadbackInterval until every check is
// absent or the deadline passes: the owner search lists nothing, an owned
// cluster is absent, and every inventory entry of a kind the owner search
// cannot list is absent by Present. Each journalled entry is recorded
// borrowed when the run does not own it, or present or absent. An answer
// that cannot be read ends the readback at once as unknown: it is never
// retried into a pass. Entries of a kind read outside the clouds are left
// to that readback.
func (t *teardown) readback(ctx context.Context, pr provider.Provider, cloud string, entry *journal.Cloud) *Readback {
	ids := provider.Identifiers(entry.Identifiers)
	var cluster struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Owned bool   `json:"owned"`
	}
	_ = json.Unmarshal(entry.Cluster, &cluster)
	unlabelled := map[string]bool{}
	if u, ok := pr.(provider.Unlabelled); ok {
		for _, k := range u.UnlabelledKinds() {
			unlabelled[k] = true
		}
	}
	items := slices.DeleteFunc(entries(entry), func(e stages.Entry) bool { return t.outside(e.Kind) })
	for {
		rb, err := t.readOnce(ctx, pr, ids, items, unlabelled, cluster.ID, cluster.Name, cluster.Owned)
		if err != nil {
			answer := t.e.Redactor.Scrub(err.Error())
			rb.Checks = append(rb.Checks, Check{Check: readReadback, Outcome: Unknown, Error: answer})
			rb.Reason = Unknown
			t.line(cloud, "readback: unknown: "+answer)
			return rb
		}
		if !slices.ContainsFunc(rb.Checks, func(c Check) bool { return c.Outcome != Absent }) {
			rb.Passed = true
			t.line(cloud, "readback: every owned resource is absent")
			return rb
		}
		if !time.Now().Before(t.deadline) {
			var present []string
			for _, i := range rb.Inventory {
				if i.Outcome == Present {
					present = append(present, i.Kind+" "+i.ID)
				}
			}
			if s := rb.Checks[0].Unjournalled; s != "" {
				present = append(present, s)
			}
			rb.Reason = "still present at the deadline"
			t.line(cloud, "readback: still present at the deadline: "+strings.Join(present, ", "))
			return rb
		}
		if err := sleepUntil(ctx, min(ReadbackInterval, time.Until(t.deadline))); err != nil {
			rb.Checks = append(rb.Checks, Check{Check: readReadback, Outcome: Unknown, Error: err.Error()})
			rb.Reason = Unknown
			return rb
		}
	}
}

// readOnce is one pass of a readback.
func (t *teardown) readOnce(ctx context.Context, pr provider.Provider, ids provider.Identifiers, items []stages.Entry,
	unlabelled map[string]bool, clusterID, clusterName string, clusterOwned bool,
) (*Readback, error) {
	rb := &Readback{Checks: []Check{}, Inventory: []InventoryOutcome{}}
	found, err := pr.Owned(ctx, ids, t.owner)
	if err != nil {
		return rb, err //nolint:wrapcheck // the provider names its readback
	}
	rb.Checks = append(rb.Checks, Check{Check: readOwnerSearch, Outcome: outcome(len(found) > 0), Remaining: len(found)})
	clusterPresent := false
	if clusterOwned && clusterName != "" {
		state, err := pr.Cluster(ctx, ids, clusterName)
		if err != nil {
			return rb, err //nolint:wrapcheck // the provider names its readback
		}
		clusterPresent = state != provider.ClusterAbsent
		rb.Checks = append(rb.Checks, Check{Check: readCluster, Outcome: outcome(clusterPresent)})
	}
	described, remaining := 0, 0
	for _, e := range items {
		o := Absent
		switch {
		case !e.Owned:
			o = Borrowed
		case unlabelled[e.Kind]:
			ok, err := pr.Present(ctx, ids, provider.Resource{Kind: e.Kind, ID: e.ID, Scope: e.Scope, Owner: e.Owner})
			if err != nil {
				return rb, err //nolint:wrapcheck // the provider names its readback
			}
			described++
			if ok {
				o = Present
				remaining++
			}
		case clusterPresent && strings.EqualFold(e.ID, clusterID),
			slices.ContainsFunc(found, func(r provider.Resource) bool { return strings.HasSuffix(strings.ToLower(r.ID), strings.ToLower(e.ID)) }):
			o = Present
		}
		rb.Inventory = append(rb.Inventory, InventoryOutcome{Kind: e.Kind, ID: e.ID, Owned: e.Owned, Lifecycle: e.Lifecycle, Outcome: o})
	}
	rb.Checks[0].Unjournalled = strings.Join(unjournalled(found, items), ", ")
	if described > 0 {
		rb.Checks = append(rb.Checks, Check{Check: readUnlabelled, Outcome: outcome(remaining > 0), Remaining: remaining})
	}
	return rb, nil
}

// unjournalled names, as kind and ID, each resource of found that no
// entry of items names by the suffix readOnce matches entries by.
func unjournalled(found []provider.Resource, items []stages.Entry) []string {
	var out []string
	for _, r := range found {
		if !slices.ContainsFunc(items, func(e stages.Entry) bool {
			return e.ID != "" && strings.HasSuffix(strings.ToLower(r.ID), strings.ToLower(e.ID))
		}) {
			out = append(out, r.Kind+" "+r.ID)
		}
	}
	return out
}

func outcome(present bool) string {
	if present {
		return Present
	}
	return Absent
}
