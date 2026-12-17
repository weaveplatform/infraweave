package managedcloudplatform

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// ErrBounds is returned when a run in flight uses more than its hosting
// environment's bounds allow.
var ErrBounds = errors.New("the run exceeds its hosting environment's bounds")

// ProblemJobTimeoutRequired is the problem of a workflow job that states
// no timeout: without it no rule can hold the job to the TTL.
const ProblemJobTimeoutRequired = "run.job-timeout-minutes is required in a workflow job"

// Request is what a run asks of its hosting environment's bounds.
type Request struct {
	// WorkerPoolClouds are the clouds the run attaches worker pools on.
	WorkerPoolClouds []string `json:"workerPoolClouds"`
	// PoolCapacity is the sum of each cloud's pools' capacities.
	PoolCapacity map[string]int `json:"poolCapacity"`
	// DeclaredVCPUs holds the vCPUs of each cloud whose cluster declares
	// a count; a cloud whose clusters declare none has no entry.
	DeclaredVCPUs map[string]int `json:"declaredVCPUs"` //nolint:tagliatelle // the camelCase form of VCPUs is vcpUs, which no reader would recognise
	// JobTimeoutMinutes is the CI job's timeout; 0 is a run outside a
	// job.
	JobTimeoutMinutes int `json:"jobTimeoutMinutes"`
	// InWorkflow reports whether the run is a GitHub Actions job, which
	// must state its timeout.
	InWorkflow bool `json:"inWorkflow"`
}

// CheckBounds returns one problem for each rule of b that r breaks, each
// naming the bound, the value it allows and the value r requests.
//
// Parallelism is never requested: the stage engine runs at most
// min(b.Parallelism, len(r.WorkerPoolClouds)) clouds at once, and nothing
// raises it. ProvisionSeconds, ReadinessSeconds and CleanupSeconds are the
// limits the run applies to its own phases, so only their sum is checked
// here, against the TTL.
func CheckBounds(b capabilityprofile.Bounds, r Request) []string {
	problems := []string{}
	phases := b.ProvisionSeconds + b.ReadinessSeconds + b.CleanupSeconds
	if phases > b.TTLMinutes*60 {
		problems = append(problems, fmt.Sprintf(
			"ttlMinutes: provisionSeconds, readinessSeconds and cleanupSeconds total %d seconds; the TTL of %d minutes allows at most %d",
			phases, b.TTLMinutes, b.TTLMinutes*60))
	}
	switch {
	case r.JobTimeoutMinutes == 0 && r.InWorkflow:
		problems = append(problems, ProblemJobTimeoutRequired)
	case r.JobTimeoutMinutes > 0 && r.JobTimeoutMinutes < b.TTLMinutes:
		// A job killed before the TTL never runs its cleanup to the end.
		problems = append(problems, fmt.Sprintf(
			"ttlMinutes: the job's timeout is %d minutes; it must be at least the TTL of %d minutes",
			r.JobTimeoutMinutes, b.TTLMinutes))
	}
	for _, cloud := range slices.Sorted(maps.Keys(r.DeclaredVCPUs)) {
		if n := r.DeclaredVCPUs[cloud]; n > b.VCPUs {
			problems = append(problems, fmt.Sprintf("vcpus: %s's cluster declares %d vCPUs; the bound allows at most %d", cloud, n, b.VCPUs))
		}
	}
	for _, cloud := range slices.Sorted(maps.Keys(r.PoolCapacity)) {
		if n := r.PoolCapacity[cloud]; n > b.PoolCapacity {
			problems = append(problems, fmt.Sprintf("poolCapacity: %s's pools request a capacity of %d; the bound allows at most %d",
				cloud, n, b.PoolCapacity))
		}
	}
	return problems
}

// Deadline is when a run that starts at start expires, and the last
// moment a capability profile may start: CleanupSeconds before expiry,
// so the cleanup that follows it ends within the TTL.
func Deadline(start time.Time, b capabilityprofile.Bounds) (expiresAt, lastProfileStart time.Time) {
	expiresAt = start.Add(time.Duration(b.TTLMinutes) * time.Minute)
	return expiresAt, expiresAt.Add(-time.Duration(b.CleanupSeconds) * time.Second)
}

// CheckRunning sums the vCPUs owner's instances run on each cloud of
// identifiers and returns ErrBounds, naming every cloud whose sum exceeds
// b.VCPUs. A cluster that autoscales past its declared size is caught
// here, and only here on a cloud whose clusters declare no count. A cloud
// that cannot be read is an error, never a pass.
func CheckRunning(ctx context.Context, providers *provider.Registry, identifiers map[string]provider.Identifiers, owner string, b capabilityprofile.Bounds) error {
	var over []string
	var errs []error
	for _, cloud := range slices.Sorted(maps.Keys(identifiers)) {
		pr, err := providers.Lookup(cloud)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", cloud, err))
			continue
		}
		n, err := pr.RunningVCPUs(ctx, identifiers[cloud], owner)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: the running vCPUs could not be read: %w", cloud, err))
			continue
		}
		if n > b.VCPUs {
			over = append(over, fmt.Sprintf("%s runs %d vCPUs; the bound allows at most %d", cloud, n, b.VCPUs))
		}
	}
	if len(over) > 0 {
		errs = append([]error{fmt.Errorf("%w: %s", ErrBounds, strings.Join(over, "; "))}, errs...)
	}
	return errors.Join(errs...)
}

// ConcurrentTotal is what the cloud hosting environments can hold at
// once. Each has its own GitHub App and its own concurrency group, so
// at most one run of each is in flight, and they run beside each other.
type ConcurrentTotal struct {
	Runs           int                   `json:"runs"`
	Deployments    int                   `json:"deployments"`
	WorkerClusters int                   `json:"workerClusters"`
	PerCloud       map[string]CloudTotal `json:"perCloud"`
}

// CloudTotal is one worker pool cloud's share of a ConcurrentTotal.
type CloudTotal struct {
	WorkerClusters int `json:"workerClusters"`
	VCPUs          int `json:"vcpus"`
	PoolCapacity   int `json:"poolCapacity"`
}

// Concurrent is the total of every environment that has a managed cloud
// platform: one run and one deployment each, and on each of its worker
// pool clouds one worker cluster with its bounds' vCPUs and pool
// capacity. It is what each cloud's quotas must allow, since preflight's
// quota check sees one run alone; the bounds a run is refused on stay per
// run.
func Concurrent(environments []capabilityprofile.Environment) ConcurrentTotal {
	t := ConcurrentTotal{PerCloud: map[string]CloudTotal{}}
	for _, e := range environments {
		m := e.ManagedCloudPlatform
		if m == nil {
			continue
		}
		t.Runs++
		t.Deployments++
		for _, cloud := range m.WorkerPoolClouds {
			c := t.PerCloud[cloud]
			c.WorkerClusters++
			c.VCPUs += m.Bounds.VCPUs
			c.PoolCapacity += m.Bounds.PoolCapacity
			t.PerCloud[cloud] = c
			t.WorkerClusters++
		}
	}
	return t
}
