package cloudplatform

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"encoding/pem"
	"fmt"
	"maps"
	"net/url"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

type clusterRecord struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	Owned       bool   `json:"owned"`
	Endpoint    string `json:"endpoint,omitempty"`
	Certificate string `json:"caCertificate,omitempty"`
}

type rootOutput struct {
	Schema    int             `json:"schema"`
	Kind      string          `json:"kind"`
	Owner     string          `json:"owner"`
	Suite     string          `json:"batch"`
	Provider  string          `json:"provider"`
	Cloud     cloudIdentity   `json:"cloud"`
	Inventory json.RawMessage `json:"inventory"`

	// Cluster output.
	ID          string `json:"id"`
	Name        string `json:"name"`
	Owned       *bool  `json:"owned"`
	Endpoint    string `json:"endpoint"`
	Certificate string `json:"ca_certificate"` //nolint:tagliatelle // Terraform output key

	// Hosting output.
	Cluster   clusterRecord   `json:"cluster"`
	Namespace namespaceOutput `json:"namespace"`

	// Platform output.
	PublicURL string `json:"public_url"` //nolint:tagliatelle // Terraform output key
	IDP       struct {
		Issuer string `json:"issuer"`
	} `json:"idp"`
}

type platformRecord struct {
	PublicURL string `json:"publicUrl"`
	Issuer    string `json:"issuer"`
}

type namespaceOutput struct {
	Name  string `json:"name"`
	UID   string `json:"uid"`
	Owned *bool  `json:"owned"`
}

type workerAttachment struct {
	Owner        string          `json:"owner"`
	Suite        string          `json:"batch"`
	Cloud        cloudIdentity   `json:"cloud"`
	Cluster      clusterRecord   `json:"cluster"`
	Namespace    namespaceOutput `json:"namespace"`
	Installation struct {
		Name    string `json:"release_name"`  //nolint:tagliatelle // Terraform output key
		Version string `json:"chart_version"` //nolint:tagliatelle // Terraform output key
		SHA256  string `json:"chart_sha256"`  //nolint:tagliatelle // Terraform output key
	} `json:"installation"`
	Artifacts struct {
		ModuleRevision  string            `json:"module_revision"`  //nolint:tagliatelle // Terraform output key
		ControllerImage string            `json:"controller_image"` //nolint:tagliatelle // Terraform output key
		BootstrapImage  string            `json:"bootstrap_image"`  //nolint:tagliatelle // Terraform output key
		RunnerImages    map[string]string `json:"runner_images"`    //nolint:tagliatelle // Terraform output key
	} `json:"artifacts"`
	Pools []struct {
		Name           string  `json:"resource_name"` //nolint:tagliatelle // Terraform output key
		UID            string  `json:"resource_uid"`  //nolint:tagliatelle // Terraform output key
		Mode           string  `json:"mode"`
		Capacity       *int    `json:"capacity"`
		CredentialsRef string  `json:"credentials_ref"`   //nolint:tagliatelle // Terraform output key
		PoolID         *string `json:"requested_pool_id"` //nolint:tagliatelle // Terraform output key
	} `json:"pools"`
}

// attachWorker validates the namespace, installation and pools against
// the inputs before handing the deployment to any scenario.
func (release Release) attachWorker(raw json.RawMessage, values Variables, kubeconfig string) (deployment.WorkerHosting, error) {
	var out workerAttachment
	var ns namespaceInput
	if jsonv2.Unmarshal(raw, &out) != nil || jsonv2.Unmarshal(values["namespace"], &ns) != nil ||
		ns.Name == "" || ns.Name != out.Namespace.Name || out.Namespace.UID == "" ||
		out.Namespace.Owned == nil || ns.Owned == nil || *out.Namespace.Owned != *ns.Owned {
		return deployment.WorkerHosting{}, fmt.Errorf("%w: hosting must report the configured namespace and its UID", ErrStage)
	}
	if err := out.checkArtifacts(release.moduleRevision, release.worker); err != nil {
		return deployment.WorkerHosting{}, err
	}
	pools, err := out.matchPools(values["pools"])
	if err != nil {
		return deployment.WorkerHosting{}, err
	}
	var execution *deployment.WorkerExecution
	for _, pool := range out.Pools {
		if pool.Mode == "Managed" && *pool.Capacity > 0 {
			execution = &deployment.WorkerExecution{
				Kubeconfig: kubeconfig, PoolName: pool.Name, PoolUID: pool.UID,
				Revision: release.moduleRevision, Image: release.worker.RunnerImages["terraform"], Coverage: release.coverage,
			}
			break
		}
	}
	if execution == nil || execution.Image == "" {
		return deployment.WorkerHosting{}, fmt.Errorf("%w: execution needs a managed pool with a slot and the pinned Terraform runner image", ErrStage)
	}
	return deployment.WorkerHosting{
		Provider: out.Cloud.Provider, Owner: out.Owner, Suite: out.Suite, ClusterID: out.Cluster.ID,
		Namespace: out.Namespace.Name, NamespaceUID: out.Namespace.UID, Pools: pools, Execution: execution,
	}, nil
}

func (out workerAttachment) checkArtifacts(revision string, expected workerArtifacts) error {
	artifacts := out.Artifacts
	if artifacts.ModuleRevision != revision || artifacts.ControllerImage != expected.ControllerImage ||
		artifacts.BootstrapImage != expected.BootstrapImage || !maps.Equal(artifacts.RunnerImages, expected.RunnerImages) ||
		out.Installation.Version != expected.Chart.Version || out.Installation.SHA256 != strings.TrimPrefix(expected.Chart.SHA256, "sha256:") {
		return fmt.Errorf("%w: hosting must use the run's pinned worker artifacts", ErrStage)
	}
	return nil
}

func (out workerAttachment) matchPools(raw json.RawMessage) ([]string, error) {
	var expected []poolInput
	if jsonv2.Unmarshal(raw, &expected) != nil || len(out.Pools) == 0 || len(expected) != len(out.Pools) {
		return nil, fmt.Errorf("%w: hosting must report every configured worker pool", ErrStage)
	}
	byName := make(map[string]poolInput, len(expected))
	for _, pool := range expected {
		byName[pool.Name] = pool
	}
	pools := make([]string, 0, len(out.Pools))
	for _, pool := range out.Pools {
		want, ok := byName[pool.Name]
		if !ok || pool.UID == "" || pool.Mode != want.Mode || pool.CredentialsRef != want.CredentialsRef ||
			pool.Capacity == nil || want.Capacity == nil || *pool.Capacity != *want.Capacity ||
			!equalPoolID(pool.PoolID, want.PoolID) {
			return nil, fmt.Errorf("%w: hosting reported a pool with unexpected identity or settings", ErrStage)
		}
		pools = append(pools, pool.Name)
		delete(byName, pool.Name)
	}
	return pools, nil
}

func equalPoolID(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// inventoryEntry is a Terraform resource identity with ownership and stage.
type inventoryEntry struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	Owned     *bool  `json:"owned"`
	Owner     string `json:"owner"`
	Lifecycle string `json:"lifecycle"`
}

func (w WorkerStages) recordOutput(ctx context.Context, stage *terraform.Stage, j *journal.Deployment, cloud string, name Stage, raw json.RawMessage, inputs Variables) error {
	entry := j.Clouds[cloud]
	out, err := validateOutput(j, cloud, name, raw)
	if err != nil {
		return fmt.Errorf("%s %s: %w", cloud, name, err)
	}
	invent := out.Inventory
	if name == Host {
		var expectedIssuer string
		if json.Unmarshal(inputs["oidc_issuer"], &expectedIssuer) != nil || out.IDP.Issuer != expectedIssuer {
			return fmt.Errorf("%w: the %s platform output must name this run's Dex issuer", ErrStage, cloud)
		}
		invent, err = stage.Output(ctx, "inventory")
		if err != nil {
			return fmt.Errorf("read %s platform inventory: %w", cloud, err)
		}
	}
	inventory, err := readInventory(invent, j.Owner)
	if err != nil {
		return fmt.Errorf("%s %s inventory: %w", cloud, name, err)
	}
	record, err := outputRecord(name, out, entry)
	if err != nil {
		return fmt.Errorf("encode %s %s journal record: %w", cloud, name, err)
	}
	var controller json.RawMessage
	if j.RuntimeCoverage && name == Deployment {
		var expected workerArtifacts
		if err := json.Unmarshal(inputs["artifacts"], &expected); err != nil {
			return fmt.Errorf("%w: coverage requires the pinned %s worker artifacts", ErrStage, cloud)
		}
		controller, err = controllerJournal(raw, j.Revision, expected)
		if err != nil {
			return fmt.Errorf("checkpoint %s coverage target: %w", cloud, err)
		}
	}
	if err := w.State.UpdateCloud(ctx, cloud, func(entry *journal.Cloud) error {
		if entry.Stages[string(name)] != "applied" {
			return fmt.Errorf("%w: %s %s is no longer applied", ErrStage, cloud, name)
		}
		switch name {
		case Host:
			entry.Platform, entry.PlatformInventory = record, inventory
		case Cluster:
			entry.Cluster, entry.Inventory = record, inventory
		case Deployment:
			entry.Inventory = append(entry.Inventory, inventory...)
			entry.Controller = controller
		}
		return nil
	}); err != nil {
		return fmt.Errorf("checkpoint Terraform output: %w", err)
	}
	return nil
}

func validateOutput(j *journal.Deployment, cloud string, name Stage, raw json.RawMessage) (rootOutput, error) {
	var out rootOutput
	if jsonv2.Unmarshal(raw, &out) != nil || out.Schema != 1 || out.Owner != j.Owner || out.Suite != j.Suite {
		return out, fmt.Errorf("%w: output must identify the run and suite", ErrStage)
	}
	entry := j.Clouds[cloud]
	switch name {
	case Host:
		if out.Kind != "platform" || out.Provider != cloud || !httpsOrigin(out.PublicURL) || !httpsOrigin(out.IDP.Issuer) {
			return out, fmt.Errorf("%w: platform output needs the expected provider and public HTTPS origins", ErrStage)
		}
	case Cluster, Deployment:
		var expected clusterRecord
		if jsonv2.Unmarshal(entry.Cluster, &expected) != nil || expected.Name == "" {
			return out, fmt.Errorf("%w: journal has no expected cluster", ErrStage)
		}
		if err := validateWorkerOutput(cloud, name, expected, entry.Identifiers, out); err != nil {
			return out, err
		}
		if name == Deployment && len(entry.Setup) != 0 {
			var setup setupRecord
			if jsonv2.Unmarshal(entry.Setup, &setup, jsonv2.RejectUnknownMembers(true)) != nil || !validSetup(setup) ||
				setup.Status != "applied" && setup.Status != namespaceObserved || out.Namespace.UID != setup.NamespaceUID || out.Namespace.Name != setup.Namespace ||
				out.Namespace.Owned == nil || *out.Namespace.Owned != setup.NamespaceOwned {
				return out, fmt.Errorf("%w: hosting namespace does not match the Kubernetes setup checkpoint", ErrStage)
			}
		}
	}
	return out, nil
}

func validateWorkerOutput(cloud string, name Stage, expected clusterRecord, ids map[string]string, out rootOutput) error {
	if name == Deployment {
		if out.Kind != "worker-hosting" || out.Cloud.Provider != cloud || !maps.Equal(out.Cloud.IDs, ids) || expected.ID == "" ||
			out.Cluster.ID != expected.ID || out.Cluster.Name != expected.Name || out.Cluster.Owned != expected.Owned {
			return fmt.Errorf("%w: hosting output does not match the expected cloud and cluster", ErrStage)
		}
		return nil
	}
	cert, _ := pem.Decode([]byte(out.Certificate))
	if out.Kind != "worker-cluster" || out.Provider != cloud || out.ID == "" || out.Name != expected.Name ||
		out.Owned == nil || *out.Owned != expected.Owned || expected.ID != "" && !strings.EqualFold(expected.ID, out.ID) ||
		!httpsOrigin(out.Endpoint) || cert == nil || cert.Type != "CERTIFICATE" {
		return fmt.Errorf("%w: cluster output does not match the expected cloud, cluster or trust", ErrStage)
	}
	return nil
}

func httpsOrigin(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Opaque == "" &&
		(u.Path == "" || u.Path == "/") && !u.ForceQuery && u.RawQuery == "" && u.Fragment == ""
}

func readInventory(raw json.RawMessage, owner string) ([]json.RawMessage, error) {
	var values []json.RawMessage
	if jsonv2.Unmarshal(raw, &values) != nil || values == nil {
		return nil, fmt.Errorf("%w: expected an inventory list", ErrStage)
	}
	for _, raw := range values {
		var item inventoryEntry
		if jsonv2.Unmarshal(raw, &item, jsonv2.RejectUnknownMembers(true)) != nil || item.ID == "" || item.Kind == "" ||
			item.Owned == nil || *item.Owned && item.Owner != owner {
			return nil, fmt.Errorf("%w: malformed or foreign inventory entry", ErrStage)
		}
		switch item.Lifecycle {
		case "cluster", "deployment", "setup", "external":
		default:
			return nil, fmt.Errorf("%w: unexpected inventory lifecycle", ErrStage)
		}
	}
	return values, nil
}

func outputRecord(name Stage, out rootOutput, entry *journal.Cloud) (json.RawMessage, error) {
	var value any
	switch name {
	case Host:
		value = platformRecord{PublicURL: out.PublicURL, Issuer: out.IDP.Issuer}
	case Cluster:
		value = clusterRecord{ID: out.ID, Name: out.Name, Owned: *out.Owned, Endpoint: out.Endpoint, Certificate: out.Certificate}
	case Deployment:
		return entry.Cluster, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode private stage record: %w", err)
	}
	return raw, nil
}
