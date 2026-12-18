package managedcloudplatform_test

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// bounds are the committed values of every cloud hosting environment.
func bounds() capabilityprofile.Bounds {
	return capabilityprofile.Bounds{
		Parallelism: 3, TTLMinutes: 300, VCPUs: 16, PoolCapacity: 4,
		ProvisionSeconds: 3600, ReadinessSeconds: 900, CleanupSeconds: 1800,
	}
}

// within is a request every rule of bounds accepts.
func within() managedcloudplatform.Request {
	return managedcloudplatform.Request{
		WorkerPoolClouds:  []string{"aws", "azure", "gcp"},
		PoolCapacity:      map[string]int{"aws": 4, "azure": 1, "gcp": 3},
		DeclaredVCPUs:     map[string]int{"azure": 16, "gcp": 8},
		JobTimeoutMinutes: bounds().JobTimeoutMinutes(),
		InWorkflow:        true,
	}
}

func checkOne(t *testing.T, b capabilityprofile.Bounds, r managedcloudplatform.Request, want ...string) {
	t.Helper()
	got := managedcloudplatform.CheckBounds(b, r)
	if len(got) != 1 {
		t.Fatalf("CheckBounds = %q; want one problem", got)
	}
	for _, w := range want {
		if !strings.Contains(got[0], w) {
			t.Errorf("CheckBounds = %q; want it to contain %q", got[0], w)
		}
	}
}

func TestUnitCheckBoundsRefusesMorePoolCapacityThanTheBound(t *testing.T) {
	if got := managedcloudplatform.CheckBounds(bounds(), within()); len(got) != 0 {
		t.Fatalf("a request within the bounds = %q", got)
	}
	r := within()
	r.PoolCapacity["azure"] = 5
	checkOne(t, bounds(), r, "poolCapacity:", "azure", "capacity of 5", "at most 4")
}

func TestUnitCheckBoundsRefusesMoreDeclaredVCPUsThanTheBound(t *testing.T) {
	r := within()
	r.DeclaredVCPUs["gcp"] = 17
	checkOne(t, bounds(), r, "vcpus:", "gcp", "17 vCPUs", "at most 16")
	r = within()
	r.DeclaredVCPUs = map[string]int{}
	if got := managedcloudplatform.CheckBounds(bounds(), r); len(got) != 0 {
		t.Errorf("clouds that declare no vCPUs = %q", got)
	}
}

func TestUnitCheckBoundsRefusesATTLShorterThanItsPhases(t *testing.T) {
	b := bounds()
	b.TTLMinutes = (b.ProvisionSeconds + b.ReadinessSeconds + b.CleanupSeconds) / 60
	r := within()
	r.JobTimeoutMinutes = b.TTLMinutes
	if got := managedcloudplatform.CheckBounds(b, r); len(got) != 0 {
		t.Fatalf("phases that fill the TTL exactly = %q", got)
	}
	b.ReadinessSeconds++
	checkOne(t, b, r, "ttlMinutes:", "total 6301 seconds", "allows at most 6300")
}

func TestUnitCheckBoundsRefusesAJobShorterThanTheTTL(t *testing.T) {
	r := within()
	r.JobTimeoutMinutes = bounds().TTLMinutes
	if got := managedcloudplatform.CheckBounds(bounds(), r); len(got) != 0 {
		t.Fatalf("a job as long as the TTL = %q", got)
	}
	r.JobTimeoutMinutes = bounds().TTLMinutes - 1
	checkOne(t, bounds(), r, "ttlMinutes:", "299 minutes", "at least the TTL of 300")
	r.JobTimeoutMinutes, r.InWorkflow = 0, false
	if got := managedcloudplatform.CheckBounds(bounds(), r); len(got) != 0 {
		t.Errorf("a run outside a job = %q", got)
	}
}

func TestUnitCheckBoundsRequiresTheJobTimeoutInAWorkflow(t *testing.T) {
	r := within()
	r.JobTimeoutMinutes = 0
	if got := managedcloudplatform.CheckBounds(bounds(), r); !slices.Equal(got, []string{managedcloudplatform.ProblemJobTimeoutRequired}) {
		t.Errorf("a workflow job without a timeout = %q", got)
	}
}

// committedEnvironments are the environment.yaml files of every hosting
// environment that has one.
func committedEnvironments(t *testing.T) []capabilityprofile.Environment {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	var out []capabilityprofile.Environment
	for _, name := range capabilityprofile.HostingEnvironments {
		if e, err := c.Environment(name); err == nil {
			out = append(out, e)
		}
	}
	return out
}

// Each committed cloud hosting environment passes its own bounds with the
// timeout the workflow's capability-profiles matrix gives its job, the TTL
// and then the cleanup bound, as a workflow job whose clusters declare the
// most the bounds allow. A bootstrapped-cloud-resources job of the same
// matrix provisions no cluster, and its hosting environment's bounds do
// not apply to it.
func TestUnitCheckBoundsAcceptsTheCommittedHostingEnvironments(t *testing.T) {
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, e := range committedEnvironments(t) {
		m := e.ManagedCloudPlatform
		if m == nil {
			continue
		}
		matrix, err := testselection.CapabilityProfileMatrix(c,
			testselection.CapabilityProfileFilter{Cadence: capabilityprofile.CadenceWeeklyIfChanged, HostingEnvironment: e.Name}, nil)
		if err != nil {
			t.Fatal(err)
		}
		jobs := matrix["include"]
		if len(jobs) == 0 {
			t.Errorf("%s: the matrix lists no job", e.Name)
		}
		for _, job := range jobs {
			if job.ProvisionedTestInfrastructure != string(capabilityprofile.InfrastructureManagedCloudPlatform) {
				continue
			}
			timeout := job.Timeout
			if want := m.Bounds.TTLMinutes + (m.Bounds.CleanupSeconds+59)/60; timeout != want {
				t.Errorf("%s: the matrix gives %s a job of %d minutes; want the TTL and the cleanup bound, %d", e.Name, job.CapabilityProfile, timeout, want)
			}
			r := managedcloudplatform.Request{
				WorkerPoolClouds: m.WorkerPoolClouds, PoolCapacity: map[string]int{}, DeclaredVCPUs: map[string]int{},
				JobTimeoutMinutes: timeout, InWorkflow: true,
			}
			for _, cloud := range m.WorkerPoolClouds {
				r.PoolCapacity[cloud] = m.Bounds.PoolCapacity
				r.DeclaredVCPUs[cloud] = m.Bounds.VCPUs
			}
			if got := managedcloudplatform.CheckBounds(m.Bounds, r); len(got) != 0 {
				t.Errorf("%s with a job timeout of %d minutes = %q", e.Name, timeout, got)
			}
		}
		checked++
	}
	if checked != 3 {
		t.Errorf("checked %d cloud hosting environments; want 3", checked)
	}
}

func TestUnitDeadlineLeavesTheCleanupBoundBeforeExpiry(t *testing.T) {
	start := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	expires, last := managedcloudplatform.Deadline(start, bounds())
	if want := start.Add(300 * time.Minute); !expires.Equal(want) {
		t.Errorf("expiresAt = %v; want %v", expires, want)
	}
	if got := expires.Sub(last); got != 30*time.Minute {
		t.Errorf("the last capability profile starts %v before expiry; want the cleanup bound of 30m", got)
	}
}

func TestUnitCheckRunningFailsWhenAClusterGrowsPastTheBound(t *testing.T) {
	registry := &provider.Registry{}
	fakes := map[string]*fake.Provider{}
	ids := map[string]provider.Identifiers{}
	for _, cloud := range []string{"aws", "azure", "gcp"} {
		fakes[cloud] = fake.New(cloud, &fake.Cloud{Directory: t.TempDir()})
		fakes[cloud].VCPUs(64, 16)
		registry.Register(fakes[cloud])
		ids[cloud] = provider.Identifiers{fake.AccountKey: account(cloud)}
	}
	if err := managedcloudplatform.CheckRunning(t.Context(), registry, ids, owner, bounds()); err != nil {
		t.Fatalf("clusters at the bound = %v", err)
	}
	fakes["aws"].VCPUs(64, 20)
	fakes["gcp"].VCPUs(64, 17)
	err := managedcloudplatform.CheckRunning(t.Context(), registry, ids, owner, bounds())
	if !errors.Is(err, managedcloudplatform.ErrBounds) || !strings.Contains(err.Error(), "aws runs 20 vCPUs") ||
		!strings.Contains(err.Error(), "gcp runs 17 vCPUs") || strings.Contains(err.Error(), "azure") {
		t.Errorf("clusters past the bound = %v", err)
	}
	fakes["aws"].VCPUs(64, 0)
	fakes["gcp"].VCPUs(64, 0)
	fakes["azure"].Unavailable("RunningVCPUs")
	err = managedcloudplatform.CheckRunning(t.Context(), registry, ids, owner, bounds())
	if err == nil || errors.Is(err, managedcloudplatform.ErrBounds) || !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("an unreadable cloud = %v; want an error that is not a bounds verdict", err)
	}
	ids["elsewhere"] = provider.Identifiers{}
	if err := managedcloudplatform.CheckRunning(t.Context(), registry, ids, owner, bounds()); err == nil {
		t.Error("a cloud without a provider passed")
	}
}

func environment(name string, b capabilityprofile.Bounds, clouds ...string) capabilityprofile.Environment {
	return capabilityprofile.Environment{
		Name:                 name,
		ManagedCloudPlatform: &capabilityprofile.ManagedCloudPlatform{WorkerPoolClouds: clouds, Bounds: b},
	}
}

func TestUnitConcurrentTotalSumsEveryCloudHostingEnvironment(t *testing.T) {
	small := capabilityprofile.Bounds{VCPUs: 8, PoolCapacity: 2}
	large := capabilityprofile.Bounds{VCPUs: 32, PoolCapacity: 4}
	local := capabilityprofile.Environment{Name: capabilityprofile.HostingEnvironmentLocalMachine}
	for _, tc := range []struct {
		name string
		envs []capabilityprofile.Environment
		want managedcloudplatform.ConcurrentTotal
	}{
		{
			"one",
			[]capabilityprofile.Environment{local, environment("aws", small, "aws", "gcp")},
			managedcloudplatform.ConcurrentTotal{Runs: 1, Deployments: 1, WorkerClusters: 2, PerCloud: map[string]managedcloudplatform.CloudTotal{
				"aws": {WorkerClusters: 1, VCPUs: 8, PoolCapacity: 2}, "gcp": {WorkerClusters: 1, VCPUs: 8, PoolCapacity: 2},
			}},
		},
		{
			"two",
			[]capabilityprofile.Environment{environment("aws", small, "aws", "gcp"), environment("gcp", large, "gcp")},
			managedcloudplatform.ConcurrentTotal{Runs: 2, Deployments: 2, WorkerClusters: 3, PerCloud: map[string]managedcloudplatform.CloudTotal{
				"aws": {WorkerClusters: 1, VCPUs: 8, PoolCapacity: 2}, "gcp": {WorkerClusters: 2, VCPUs: 40, PoolCapacity: 6},
			}},
		},
		{
			"three",
			[]capabilityprofile.Environment{
				environment("aws", small, "aws"), environment("azure", large, "aws", "azure"), local, environment("gcp", small, "azure", "gcp"),
			},
			managedcloudplatform.ConcurrentTotal{Runs: 3, Deployments: 3, WorkerClusters: 5, PerCloud: map[string]managedcloudplatform.CloudTotal{
				"aws":   {WorkerClusters: 2, VCPUs: 40, PoolCapacity: 6},
				"azure": {WorkerClusters: 2, VCPUs: 40, PoolCapacity: 6},
				"gcp":   {WorkerClusters: 1, VCPUs: 8, PoolCapacity: 2},
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := managedcloudplatform.Concurrent(tc.envs)
			if got.Runs != tc.want.Runs || got.Deployments != tc.want.Deployments || got.WorkerClusters != tc.want.WorkerClusters ||
				!maps.Equal(got.PerCloud, tc.want.PerCloud) {
				t.Errorf("Concurrent = %+v; want %+v", got, tc.want)
			}
		})
	}
}

// wantCommittedTotal is the concurrent total of the committed cloud
// hosting environments.
func wantCommittedTotal() managedcloudplatform.ConcurrentTotal {
	each := managedcloudplatform.CloudTotal{WorkerClusters: 3, VCPUs: 48, PoolCapacity: 12}
	return managedcloudplatform.ConcurrentTotal{
		Runs: 3, Deployments: 3, WorkerClusters: 9,
		PerCloud: map[string]managedcloudplatform.CloudTotal{"aws": each, "azure": each, "gcp": each},
	}
}

func sameTotal(a, b managedcloudplatform.ConcurrentTotal) bool {
	return a.Runs == b.Runs && a.Deployments == b.Deployments && a.WorkerClusters == b.WorkerClusters && maps.Equal(a.PerCloud, b.PerCloud)
}

func TestUnitConcurrentTotalOfTheCommittedHostingEnvironments(t *testing.T) {
	if got := managedcloudplatform.Concurrent(committedEnvironments(t)); !sameTotal(got, wantCommittedTotal()) {
		t.Errorf("Concurrent of the committed environments = %+v; want %+v", got, wantCommittedTotal())
	}
}
