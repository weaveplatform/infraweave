package testselection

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
// Go package deadline of a parallel job partition and of
// go-acceptance-packages, plus setup,
// compilation and coverage upload, so the Go deadline, which names the
// test still running, fires before Actions cancels the job.
const JobBudget = 75

// ParallelJobPartitionMatrix is the GitHub Actions matrix of the
// acceptance shards: go-acceptance-packages first under FIPS, where it is
// a shard of the matrix (without FIPS it is a job of its own), then every
// parallel job partition in placement order. With a test selection that does not
// select everything, it keeps each parallel job partition the test selection names,
// which the shard runs whole; under FIPS it keeps no shard unless the test selection
// selects FIPS, and then go-acceptance-packages, which runs on Go's test
// cache, beside those parallel job partitions.
func ParallelJobPartitionMatrix(p *capabilityprofile.Placement, fips bool, pl *Selection) map[string][]Shard {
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

// InGateMatrix reports whether the gate workflow's capability-profiles
// matrix runs d: a pull-request capability profile of
// gherkin feature scenarios outside the parallel job partitions whose target is a
// process. The gate runs the parallel job partitions, the Go packages and
// the deployed target in jobs of their own.
func InGateMatrix(d capabilityprofile.Definition) bool {
	return d.RunTriggerCadence == capabilityprofile.CadencePullRequest && d.Runs == capabilityprofile.RunsGherkinFeatures &&
		!PlacedInParallelJobPartitions(d) && d.Target != capabilityprofile.TargetDeployed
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
// pull-request it lists those InGateMatrix holds, and with a test selection only
// those the test selection's capability profile section names; of any other
// cadence it lists every one, and refuses a sel, which selects
// pull-request runs alone.
func CapabilityProfileMatrix(c *capabilityprofile.Catalog, f CapabilityProfileFilter, pl *Selection) (map[string][]CapabilityProfileJob, error) {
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
		return nil, fmt.Errorf("%w: a test selection selects %s runs alone, not %s ones", ErrMatrix, capabilityprofile.CadencePullRequest, cadence)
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

// PostgresNextJob is one job of the next-PostgreSQL matrix: a
// local-machine capability profile, and the parallel job partition it
// runs when it is placed in them.
type PostgresNextJob struct {
	CapabilityProfile    string `json:"capabilityProfile"`
	ParallelJobPartition string `json:"parallelJobPartition,omitempty"`
}

// PostgresNextMatrix is the GitHub Actions matrix of the nightly
// next-PostgreSQL run: in catalogue order, each capability profile of c
// whose file declares postgresNext, once per parallel job partition it
// names, or once for a profile that runs whole. The schema holds those
// profiles to local-machine.
func PostgresNextMatrix(c *capabilityprofile.Catalog) map[string][]PostgresNextJob {
	jobs := []PostgresNextJob{}
	for _, d := range c.Definitions() {
		switch {
		case d.PostgresNext == nil:
		case len(d.PostgresNext.ParallelJobPartitions) == 0:
			jobs = append(jobs, PostgresNextJob{CapabilityProfile: d.Name})
		default:
			for _, q := range d.PostgresNext.ParallelJobPartitions {
				jobs = append(jobs, PostgresNextJob{CapabilityProfile: d.Name, ParallelJobPartition: q})
			}
		}
	}
	return map[string][]PostgresNextJob{"include": jobs}
}

// StressJob is one job of the stress matrix.
type StressJob struct {
	CapabilityProfile    string `json:"capabilityProfile"`
	ParallelJobPartition string `json:"parallelJobPartition"`
}

// StressMatrix is the GitHub Actions matrix of the weekly stress run: in
// catalogue order, each capability profile of c whose file declares
// stress, once per parallel job partition it names.
func StressMatrix(c *capabilityprofile.Catalog) map[string][]StressJob {
	jobs := []StressJob{}
	for _, d := range c.Definitions() {
		if d.Stress == nil {
			continue
		}
		for _, q := range d.Stress.ParallelJobPartitions {
			jobs = append(jobs, StressJob{CapabilityProfile: d.Name, ParallelJobPartition: q})
		}
	}
	return map[string][]StressJob{"include": jobs}
}

// VendorsUpstreamJob is one job of the release index matrix: the go test
// function that reads the vendors' real indexes, and its package.
type VendorsUpstreamJob struct {
	CapabilityProfile string `json:"capabilityProfile"`
	Package           string `json:"package"`
	Test              string `json:"test"`
}

// VendorsUpstreamMatrix is the GitHub Actions matrix of the nightly
// release index run: in catalogue order, each capability profile of c
// whose file declares vendorsUpstream.
func VendorsUpstreamMatrix(c *capabilityprofile.Catalog) map[string][]VendorsUpstreamJob {
	jobs := []VendorsUpstreamJob{}
	for _, d := range c.Definitions() {
		if u := d.VendorsUpstream; u != nil {
			jobs = append(jobs, VendorsUpstreamJob{CapabilityProfile: d.Name, Package: u.Package, Test: u.Test})
		}
	}
	return map[string][]VendorsUpstreamJob{"include": jobs}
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

// ChatServiceJob is one job of the chat-services matrix.
type ChatServiceJob struct {
	ChatService string `json:"chatService"`
}

// ChatServiceMatrix is the GitHub Actions matrix of d's runs, one per
// service of services, the registry's in its order. d must run on the hosted
// chat services.
func ChatServiceMatrix(d capabilityprofile.Definition, services []string) (map[string][]ChatServiceJob, error) {
	if d.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureHostedChatServices {
		return nil, fmt.Errorf("%w: capability profile %s runs on %s, not %s", ErrMatrix, d.ID(),
			d.ProvisionedTestInfrastructure, capabilityprofile.InfrastructureHostedChatServices)
	}
	jobs := make([]ChatServiceJob, 0, len(services))
	for _, s := range services {
		jobs = append(jobs, ChatServiceJob{ChatService: s})
	}
	return map[string][]ChatServiceJob{"include": jobs}, nil
}
