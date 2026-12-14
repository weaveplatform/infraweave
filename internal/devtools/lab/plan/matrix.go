package plan

import (
	"errors"
	"fmt"
	"slices"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// The local-machine capability profiles whose jobs an acceptance CI matrix
// lists, by their names under test/lab/hosting-environments/local-machine.
const (
	// GoAcceptancePackages is the FIPS matrix's shard of the Go
	// acceptance packages, which runs no parallel job partition.
	GoAcceptancePackages = "go-acceptance-packages"
	// ProductFeatureAcceptance runs the parallel job partitions.
	ProductFeatureAcceptance = "product-feature-acceptance"
)

// ErrMatrix is returned for a matrix the capability profile files cannot
// print.
var ErrMatrix = errors.New("matrix")

// Shard is one job of an acceptance CI matrix.
type Shard struct {
	Shard string `json:"shard"`
	// CapabilityProfile is the name of the local-machine capability
	// profile the shard runs.
	CapabilityProfile string `json:"capabilityProfile"`
	// ParallelJobPartition is the parallel job partition the shard runs;
	// empty for GoAcceptancePackages.
	ParallelJobPartition string `json:"parallelJobPartition,omitempty"`
	Timeout              int    `json:"timeout"`
}

// JobBudget is every shard's Actions budget in minutes: the sixty-minute
// Go package deadline of a partition and of the native suite, plus setup,
// compilation and coverage upload, so the Go deadline, which names the
// test still running, fires before Actions cancels the job.
const JobBudget = 75

// ParallelJobPartitionMatrix is the GitHub Actions matrix of the
// acceptance shards: go-acceptance-packages first under FIPS, where it is
// a shard of the matrix (without FIPS it is a job of its own), then every
// parallel job partition in placement order. With a plan that does not
// select everything, it keeps each parallel job partition the plan names,
// which the shard runs whole; under FIPS it keeps no shard unless the plan
// selects FIPS, and then go-acceptance-packages, which runs on Go's test
// cache, beside those partitions.
func ParallelJobPartitionMatrix(p *capabilityprofile.Placement, fips bool, pl *Plan) map[string][]Shard {
	narrow := pl != nil && pl.Everything == nil
	jobs := make([]Shard, 0, 1+len(p.ParallelJobPartitions))
	if fips && narrow && !pl.FIPS.Selected {
		return map[string][]Shard{"include": jobs}
	}
	if fips {
		jobs = append(jobs, Shard{Shard: GoAcceptancePackages, CapabilityProfile: GoAcceptancePackages, Timeout: JobBudget})
	}
	for _, q := range p.ParallelJobPartitions {
		s := Shard{Shard: q.Name, CapabilityProfile: ProductFeatureAcceptance, ParallelJobPartition: q.Name, Timeout: JobBudget}
		if narrow && !slices.ContainsFunc(pl.Features.ParallelJobPartitions, func(e Entry) bool { return e.Name == q.Name }) {
			continue
		}
		jobs = append(jobs, s)
	}
	return map[string][]Shard{"include": jobs}
}

// CapabilityProfileJobBudget is the Actions budget in minutes of a
// capability profile job whose file declares no bounds: provisioning on
// the runner, the gherkin feature scenarios and the teardown.
const CapabilityProfileJobBudget = 30

// CapabilityProfileJob is one job of the capability-profiles matrix. A
// workflow job reads its fields as matrix.capabilityProfile and so on, and
// conditions a step on matrix.provisionedTestInfrastructure, never on a
// capability profile's name.
type CapabilityProfileJob struct {
	CapabilityProfile             string `json:"capabilityProfile"`
	HostingEnvironment            string `json:"hostingEnvironment"`
	ProvisionedTestInfrastructure string `json:"provisionedTestInfrastructure"`
	Timeout                       int    `json:"timeout"`
}

// OwnWorkflows are the pull-request capability profiles that a pull
// request workflow of their own runs, by ID, with that workflow's file
// name; the gate's matrix leaves them out.
var OwnWorkflows = map[string]string{
	capabilityprofile.HostingEnvironmentLocalMachine + "/scim-protocol-compliance": "scim-protocol-compliance.yml",
}

// InGateMatrix reports whether the gate workflow's capability-profiles
// matrix runs d: a pull-request capability profile of gherkin feature
// scenarios outside the parallel job partitions, whose target is a
// process and which no workflow of its own runs. The gate runs the
// parallel job partitions, the Go packages and the deployed target in jobs
// of their own.
func InGateMatrix(d capabilityprofile.Definition) bool { return InGateMatrixBeside(d, OwnWorkflows) }

// InGateMatrixBeside is InGateMatrix with own in place of OwnWorkflows.
func InGateMatrixBeside(d capabilityprofile.Definition, own map[string]string) bool {
	_, ownWorkflow := own[d.ID()]
	return d.RunTriggerCadence == capabilityprofile.CadencePullRequest && d.Runs == capabilityprofile.RunsGherkinFeatures &&
		!PlacedInParallelJobPartitions(d) && d.Target != capabilityprofile.TargetDeployed && !ownWorkflow
}

// CapabilityProfileFilter narrows the capability-profiles matrix.
type CapabilityProfileFilter struct {
	// Cadence is the run trigger cadence listed; empty is pull-request.
	Cadence capabilityprofile.Cadence
	// HostingEnvironment keeps one hosting environment's capability
	// profiles; empty keeps every one.
	HostingEnvironment string
}

// CapabilityProfileMatrix is the GitHub Actions matrix of the capability
// profiles of c that f selects, in catalogue order. Of cadence
// pull-request it lists those InGateMatrix holds, and with a plan only
// those the plan's capability profile section names; of any other
// cadence it lists every one, and refuses a plan, which selects
// pull-request runs alone.
func CapabilityProfileMatrix(c *capabilityprofile.Catalog, f CapabilityProfileFilter, pl *Plan) (map[string][]CapabilityProfileJob, error) {
	cadence := f.Cadence
	if cadence == "" {
		cadence = capabilityprofile.CadencePullRequest
	}
	if !slices.Contains(capabilityprofile.Cadences, cadence) {
		return nil, fmt.Errorf("%w: cadence %q is none of %v", ErrMatrix, cadence, capabilityprofile.Cadences)
	}
	if f.HostingEnvironment != "" && !slices.Contains(capabilityprofile.HostingEnvironments, f.HostingEnvironment) {
		return nil, fmt.Errorf("%w: hosting environment %q is none of %v", ErrMatrix, f.HostingEnvironment, capabilityprofile.HostingEnvironments)
	}
	if pl != nil && cadence != capabilityprofile.CadencePullRequest {
		return nil, fmt.Errorf("%w: a plan selects %s runs alone, not %s ones", ErrMatrix, capabilityprofile.CadencePullRequest, cadence)
	}
	jobs := []CapabilityProfileJob{}
	for _, d := range c.Definitions() {
		switch {
		case d.RunTriggerCadence != cadence,
			f.HostingEnvironment != "" && d.HostingEnvironment != f.HostingEnvironment,
			cadence == capabilityprofile.CadencePullRequest && !InGateMatrix(d),
			pl != nil && !has(pl.CapabilityProfiles.Entries, d.ID()):
			continue
		}
		timeout := CapabilityProfileJobBudget
		if d.Bounds != nil {
			timeout = d.Bounds.JobTimeoutMinutes()
		}
		jobs = append(jobs, CapabilityProfileJob{
			CapabilityProfile: d.Name, HostingEnvironment: d.HostingEnvironment,
			ProvisionedTestInfrastructure: string(d.ProvisionedTestInfrastructure), Timeout: timeout,
		})
	}
	return map[string][]CapabilityProfileJob{"include": jobs}, nil
}

// VersionControlProviderJob is one job of the version-control-providers
// matrix: a provider's run is optional when its missing prerequisites
// skip it.
type VersionControlProviderJob struct {
	VersionControlProvider string `json:"versionControlProvider"`
	Optional               bool   `json:"optional"`
}

// VersionControlProviderMatrix is the GitHub Actions matrix of d's runs,
// one per provider of providers, the registry's in its order, each
// optional when d's file lists it under optionalVersionControlProviders.
// d must run on the hosted version control providers, and every optional
// provider must be one of providers.
func VersionControlProviderMatrix(d capabilityprofile.Definition, providers []string) (map[string][]VersionControlProviderJob, error) {
	if d.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureHostedVCSProviders {
		return nil, fmt.Errorf("%w: capability profile %s runs on %s, not %s", ErrMatrix, d.ID(),
			d.ProvisionedTestInfrastructure, capabilityprofile.InfrastructureHostedVCSProviders)
	}
	for _, o := range d.OptionalVersionControlProviders {
		if !slices.Contains(providers, o) {
			return nil, fmt.Errorf("%w: optional version control provider %s of %s is none of %v", ErrMatrix, o, d.ID(), providers)
		}
	}
	jobs := make([]VersionControlProviderJob, 0, len(providers))
	for _, p := range providers {
		jobs = append(jobs, VersionControlProviderJob{VersionControlProvider: p, Optional: slices.Contains(d.OptionalVersionControlProviders, p)})
	}
	return map[string][]VersionControlProviderJob{"include": jobs}, nil
}
