package managedcloudplatform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// ErrManifest is returned when the deployment manifest cannot be built
// from the journal or does not match it.
var ErrManifest = errors.New("the deployment manifest")

// HostingRecord is what a cloud's journal keeps of its worker pool
// deployment's hosting output: the namespace the workers run in and the
// resource name of each pool and their capacity together, which the
// manifest's workers entry names, and the identity every pool declares,
// from the launcher_identity output, when the run gave its launchers one.
type HostingRecord struct {
	Namespace    string                     `json:"namespace"`
	NamespaceUID string                     `json:"namespaceUid"`
	Pools        []string                   `json:"pools"`
	Capacity     int                        `json:"capacity"`
	Identity     *deployment.WorkerIdentity `json:"identity,omitempty"`
}

// launcherProviders are the WorkerPool identity provider of each worker
// pool cloud's launchers.
var launcherProviders = map[string]string{
	"aws": "AWS_IAM_ROLE", "azure": "AZURE_MANAGED_IDENTITY", "gcp": "GCP_SERVICE_ACCOUNT",
}

// launcherIdentity decodes a launcher_identity output: null when declared
// is false, as a deployment without a launcher variable prints, and
// otherwise exactly provider, issuer, subject and aws_principal_arn, the
// provider cloud's launchers declare.
func launcherIdentity(raw json.RawMessage, cloud string, declared bool) (*deployment.WorkerIdentity, error) {
	if string(bytes.TrimSpace(raw)) == "null" {
		if declared {
			return nil, fmt.Errorf("%w: the %s worker pool deployment was given a launcher identity and printed none", ErrWorkers, cloud)
		}
		return nil, nil //nolint:nilnil // a deployment without a launcher identity records none
	}
	if !declared {
		return nil, fmt.Errorf("%w: the %s worker pool deployment printed a launcher identity it was not given", ErrWorkers, cloud)
	}
	fields, err := exactKeys(raw, "the "+cloud+" launcher_identity output", "provider", "issuer", "subject", "aws_principal_arn")
	if err != nil {
		return nil, err
	}
	var id deployment.WorkerIdentity
	for name, into := range map[string]*string{"provider": &id.Provider, "issuer": &id.Issuer, "subject": &id.Subject, "aws_principal_arn": &id.AWSPrincipalARN} {
		if err := json.Unmarshal(fields[name], into); err != nil || *into == "" {
			return nil, fmt.Errorf("%w: the %s launcher_identity output's %s is not a string", ErrWorkers, cloud, name)
		}
	}
	if id.Provider != launcherProviders[cloud] {
		return nil, fmt.Errorf("%w: the %s launcher_identity output's provider is not %s's", ErrWorkers, cloud, cloud)
	}
	return &id, nil
}

// hostingRecord is the part of a checked hosting output the journal
// keeps, with the identity of the deployment's launcher_identity output.
func hostingRecord(raw, identity json.RawMessage, cloud string, declared bool) (json.RawMessage, error) {
	var h hostingOutput
	var n hostingNamespace
	var pools []hostingPool
	if err := json.Unmarshal(raw, &h); err != nil {
		return nil, fmt.Errorf("%w: the hosting output: %w", ErrWorkers, err)
	}
	if err := json.Unmarshal(h.Namespace, &n); err != nil {
		return nil, fmt.Errorf("%w: the hosting output's namespace: %w", ErrWorkers, err)
	}
	if err := json.Unmarshal(h.Pools, &pools); err != nil {
		return nil, fmt.Errorf("%w: the hosting output's pools: %w", ErrWorkers, err)
	}
	record := HostingRecord{Namespace: n.Name, NamespaceUID: n.UID, Pools: make([]string, 0, len(pools))}
	for _, p := range pools {
		record.Pools = append(record.Pools, p.ResourceName)
		record.Capacity += p.Capacity
	}
	declaredIdentity, err := launcherIdentity(identity, cloud, declared)
	if err != nil {
		return nil, err
	}
	record.Identity = declaredIdentity
	out, err := json.Marshal(record)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	return out, nil
}

// clusterRecord is the part of a cloud's journalled cluster the manifest
// and its verification read.
type clusterRecord struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Attach builds the deployment manifest of the run in r from its journal
// j: the runner's services, which this process started and so still
// holds, Dex naming the journalled tunnel issuer; one workers entry per
// worker pool cloud of the capability profile, in the catalogue's order,
// from the journalled cluster and hosting; and the platform section with
// the onboarded organization and account, the key files in the run's
// onboarding directory and the run space; and the sources section naming
// the run's journalled sources repository. The platform's public URL is
// reached through a certificate the system roots verify; the CA file the
// section names is the run's, which the Docker services use and which is
// harmless beside the system roots. It returns the manifest only after
// verifyManifest holds it to the journal.
func (p *Platform) Attach(_ context.Context, r testinfrastructure.Run, j journal.Deployment) (deployment.Manifest, error) {
	services, ok := p.attachedServices(j.Owner)
	if !ok {
		return deployment.Manifest{}, fmt.Errorf("%w: the runner's services of %s were not started by this process", ErrManifest, j.Owner)
	}
	host := j.Clouds[j.HostingEnvironment]
	if host == nil {
		return deployment.Manifest{}, fmt.Errorf("%w: the journal has no entry for %s, the hosting environment", ErrManifest, j.HostingEnvironment)
	}
	var out PlatformOutput
	var record onboard.Record
	if err := json.Unmarshal(host.Platform, &out); err != nil || out.PublicURL == "" {
		return deployment.Manifest{}, fmt.Errorf("%w: the journal records no platform output", ErrManifest)
	}
	if err := json.Unmarshal(host.Onboarding, &record); err != nil || record.Status != onboard.StatusOnboarded {
		return deployment.Manifest{}, fmt.Errorf("%w: the journal records no completed onboarding", ErrManifest)
	}
	if dex := services.Dex; dex != nil && j.Issuer != "" {
		issued := *dex
		issued.Issuer = j.Issuer
		services.Dex = &issued
	}
	platform := record.PlatformSection(j.HostingEnvironment, out.PublicURL, filepath.Join(r.Directory, OnboardingDirectory))
	platform.CAFile = services.Gitea.CAFile
	if len(record.Organizations) > 0 && record.Organizations[0].Entitlement != nil {
		platform.PrivateWorkers = record.Organizations[0].Entitlement.Granted
	}
	sources, err := journalledSources(host, j.Owner)
	if err != nil {
		return deployment.Manifest{}, err
	}
	m := deployment.Manifest{
		Schema: deployment.Schema, Owner: j.Owner, CapabilityProfile: r.Suite.ID(),
		Services: &services, Platform: &platform, Sources: &sources,
	}
	for _, cloud := range r.Suite.WorkerPoolClouds {
		entry := j.Clouds[cloud]
		if entry == nil {
			return deployment.Manifest{}, fmt.Errorf("%w: the journal has no entry for the worker pool cloud %s", ErrManifest, cloud)
		}
		var cluster clusterRecord
		var hosting HostingRecord
		if err := json.Unmarshal(entry.Cluster, &cluster); err != nil || cluster.ID == "" {
			return deployment.Manifest{}, fmt.Errorf("%w: the journal records no %s cluster", ErrManifest, cloud)
		}
		if err := json.Unmarshal(entry.Hosting, &hosting); err != nil {
			return deployment.Manifest{}, fmt.Errorf("%w: the journal records no %s hosting", ErrManifest, cloud)
		}
		kubeconfig, err := filepath.Abs(filepath.Join(r.Directory, cloud, KubeconfigFile))
		if err != nil {
			return deployment.Manifest{}, fmt.Errorf("%w: the %s kubeconfig: %w", ErrManifest, cloud, err)
		}
		m.Workers = append(m.Workers, deployment.WorkerHosting{
			Provider: cloud, Owner: j.Owner, CapabilityProfile: m.CapabilityProfile, ClusterID: cluster.ID,
			Namespace: hosting.Namespace, NamespaceUID: hosting.NamespaceUID, Pools: hosting.Pools, Capacity: hosting.Capacity, Kubeconfig: kubeconfig,
			Identity: hosting.Identity,
		})
	}
	if m.RelyingParties, m.Federation, err = journalledFederation(j, slices.Sorted(maps.Keys(j.Clouds))); err != nil {
		return deployment.Manifest{}, err
	}
	if err := verifyManifest(m, j); err != nil {
		return deployment.Manifest{}, err
	}
	return m, nil
}

// verifyManifest holds m to the journal j: its owner is the journal's,
// it has exactly one workers entry for each cloud the journal holds and
// each names the journalled cluster, its platform's public URL is the
// journalled one, its sources repository is the journalled one, and
// every key file it names exists and, where the host
// reports a mode, only its owner can read it.
func verifyManifest(m deployment.Manifest, j journal.Deployment) error {
	if m.Owner != j.Owner {
		return fmt.Errorf("%w: it belongs to another owner than the journal's", ErrManifest)
	}
	clouds := journalledClouds(j)
	var attached []string
	for _, w := range m.Workers {
		attached = append(attached, w.Provider)
	}
	slices.Sort(attached)
	if !slices.Equal(attached, clouds) {
		return fmt.Errorf("%w: its workers are not exactly one per journalled cloud", ErrManifest)
	}
	for _, w := range m.Workers {
		var cluster clusterRecord
		if err := json.Unmarshal(j.Clouds[w.Provider].Cluster, &cluster); err != nil || cluster.ID == "" || w.ClusterID != cluster.ID {
			return fmt.Errorf("%w: the %s worker names another cluster than the journal's", ErrManifest, w.Provider)
		}
	}
	if m.Platform == nil {
		return fmt.Errorf("%w: it has no platform section", ErrManifest)
	}
	var out PlatformOutput
	if host := j.Clouds[j.HostingEnvironment]; host == nil || json.Unmarshal(host.Platform, &out) != nil || m.Platform.PublicURL != out.PublicURL {
		return fmt.Errorf("%w: the platform's public URL is not the journal's", ErrManifest)
	}
	if want, err := journalledSources(j.Clouds[j.HostingEnvironment], j.Owner); err != nil || m.Sources == nil || *m.Sources != want {
		return fmt.Errorf("%w: its sources repository is not the journal's", ErrManifest)
	}
	for tenant, file := range m.Platform.KeyFiles {
		if err := privateFile(file); err != nil {
			return fmt.Errorf("%w: the %s key file %w", ErrManifest, tenant, err)
		}
	}
	for _, w := range m.Workers {
		if err := privateFile(w.Kubeconfig); err != nil {
			return fmt.Errorf("%w: the %s kubeconfig %w", ErrManifest, w.Provider, err)
		}
	}
	return nil
}

// privateFile says, as the end of a sentence, why file is not a regular
// file only its owner can read, or is nil.
func privateFile(file string) error {
	info, err := os.Stat(file)
	switch {
	case err != nil:
		return fmt.Errorf("is not readable: %w", err)
	case !info.Mode().IsRegular():
		return errNotRegular
	case runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0:
		return errReadableByOthers
	}
	return nil
}

var (
	errNotRegular       = errors.New("is not a regular file")
	errReadableByOthers = errors.New("is readable by others")
)

// journalledClouds are the clouds the journal j has an entry for, sorted:
// every entry but a version control provider's, which journals only its
// repositories' stage, under the provider's name, and holds no cluster.
func journalledClouds(j journal.Deployment) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(j.Clouds)) {
		if !versionControlProviderEntry(j.Clouds[name]) {
			out = append(out, name)
		}
	}
	return out
}

// versionControlProviderEntry reports whether c journals stages, all of
// them of the version-control-provider role.
func versionControlProviderEntry(c *journal.Cloud) bool {
	if c == nil || len(c.Stages) == 0 {
		return false
	}
	for role := range c.Stages {
		if capabilityprofile.RootRole(role) != capabilityprofile.RootVersionControlProvider {
			return false
		}
	}
	return true
}
