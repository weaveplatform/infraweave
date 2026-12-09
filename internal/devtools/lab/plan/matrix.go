package plan

import (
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

// Matrix is the GitHub Actions matrix of the acceptance shards:
// go-acceptance-packages first under FIPS, where it is a shard of the
// matrix (without FIPS it is a job of its own), then every parallel job
// partition in placement order. With a plan that does not select
// everything, it keeps each parallel job partition the plan names, which
// the shard runs whole; under FIPS it keeps no shard unless the plan selects FIPS,
// and then go-acceptance-packages, which runs on Go's test cache, beside
// those partitions.
func Matrix(p *capabilityprofile.Placement, fips bool, pl *Plan) map[string][]Shard {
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
