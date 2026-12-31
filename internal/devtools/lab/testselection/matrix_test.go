package testselection

import (
	"errors"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// The matrix names its shards' capability profiles as the catalogue
// defines them: one that runs the Go acceptance packages and one placed in
// the parallel job partitions.
func TestUnitMatrixNamesCatalogueCapabilityProfiles(t *testing.T) {
	t.Parallel()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	goPackages, err := c.Definition(capabilityprofile.HostingEnvironmentLocalMachine, GoAcceptancePackages)
	if err != nil || goPackages.Runs != capabilityprofile.RunsGoPackages {
		t.Errorf("%s = %+v, %v; want the profile that runs Go packages", GoAcceptancePackages, goPackages, err)
	}
	features, err := c.Definition(capabilityprofile.HostingEnvironmentLocalMachine, ProductFeatureAcceptance)
	if err != nil || features.GherkinPlacement != capabilityprofile.PlacementParallelJobPartitions {
		t.Errorf("%s = %+v, %v; want the profile placed in the parallel job partitions", ProductFeatureAcceptance, features, err)
	}
}

// cadenceCatalog holds one capability profile of each cadence on
// local-machine and one of each cadence a cloud may take on aws.
func cadenceCatalog(t *testing.T) *capabilityprofile.Catalog {
	t.Helper()
	const local = "target: process\ngherkinTagExpression: \"@x\"\ngherkinFeaturePath: features\n"
	const cloud = "target: process\nprovisionedTestInfrastructure: managed-cloud-platform\ngherkinFeaturePath: features\n"
	const environment = "managedCloudPlatform:\n  roots:\n" +
		"    - {role: runner-services, path: test/terraform/local-docker-services}\n" +
		"    - {role: hosting-deployment, path: test/terraform/cloud/aws}\n" +
		"    - {role: run-sources, path: test/terraform/hosted-vcs-providers/github-run-sources}\n" +
		"    - {role: worker-cluster, workerPoolCloud: aws, path: test/terraform/cloud/workers/aws/cluster}\n" +
		"    - {role: worker-pool-deployment, workerPoolCloud: aws, path: test/terraform/cloud/workers/aws/deployment}\n" +
		"    - {role: worker-cluster, workerPoolCloud: azure, path: test/terraform/cloud/workers/azure/cluster}\n" +
		"    - {role: worker-pool-deployment, workerPoolCloud: azure, path: test/terraform/cloud/workers/azure/deployment}\n" +
		"    - {role: worker-cluster, workerPoolCloud: gcp, path: test/terraform/cloud/workers/gcp/cluster}\n" +
		"    - {role: worker-pool-deployment, workerPoolCloud: gcp, path: test/terraform/cloud/workers/gcp/deployment}\n" +
		"  workerPoolClouds: [aws, azure, gcp]\n" +
		"  bounds: {parallelism: 1, ttlMinutes: 120, vcpus: 2, poolCapacity: 1, provisionSeconds: 60, readinessSeconds: 930, cleanupSeconds: 90}\n" +
		"  capabilityProfiles: [nightly-cloud, weekly-cloud]\n  prerequisites: [{name: github-app}]\n"
	c, err := capabilityprofile.Parse(fstest.MapFS{
		capabilityprofile.PlacementFile: {Data: []byte("capabilityProfileTags: []\nparallelJobPartitions:\n" +
			"  - name: core\n    tags: [\"@x\"]\nfallbackParallelJobPartition: core\nnonPlacingTags: {prefixes: [], tags: []}\n")},
		"local-machine/on-pull-requests.yaml": {Data: []byte("runTriggerCadence: pull-request\nprovisionedTestInfrastructure: local-docker-services\n" + local)},
		"local-machine/nightly.yaml":          {Data: []byte("runTriggerCadence: nightly-if-changed\nprovisionedTestInfrastructure: hosted-vcs-providers\n" + local)},
		"local-machine/weekly.yaml":           {Data: []byte("runTriggerCadence: weekly-if-changed\nprovisionedTestInfrastructure: local-k3s-cluster\n" + local)},
		"aws/environment.yaml":                {Data: []byte(environment)},
		"aws/nightly-cloud.yaml":              {Data: []byte("runTriggerCadence: nightly-if-changed\n" + cloud)},
		"aws/weekly-cloud.yaml":               {Data: []byte("runTriggerCadence: weekly-if-changed\n" + cloud)},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func jobIDs(m map[string][]CapabilityProfileJob) []string {
	out := make([]string, 0, len(m["include"]))
	for _, j := range m["include"] {
		out = append(out, j.HostingEnvironment+"/"+j.CapabilityProfile)
	}
	return out
}

// The capability-profiles matrix lists one cadence's capability profiles,
// pull-request by default, optionally of one hosting environment; a test selection
// narrows pull-request runs alone, and is refused beside another cadence.
func TestUnitCapabilityProfileMatrixFiltersByCadenceAndHostingEnvironment(t *testing.T) {
	t.Parallel()
	c := cadenceCatalog(t)
	for _, tc := range []struct {
		filter CapabilityProfileFilter
		want   []string
	}{
		{CapabilityProfileFilter{}, []string{"local-machine/on-pull-requests"}},
		{CapabilityProfileFilter{Cadence: capabilityprofile.CadenceNightlyIfChanged}, []string{"aws/nightly-cloud", "local-machine/nightly"}},
		{CapabilityProfileFilter{Cadence: capabilityprofile.CadenceWeeklyIfChanged}, []string{"aws/weekly-cloud", "local-machine/weekly"}},
		{CapabilityProfileFilter{Cadence: capabilityprofile.CadenceWeeklyIfChanged, HostingEnvironment: "aws"}, []string{"aws/weekly-cloud"}},
		{CapabilityProfileFilter{Cadence: capabilityprofile.CadenceNightlyIfChanged, HostingEnvironment: "local-machine"}, []string{"local-machine/nightly"}},
		{CapabilityProfileFilter{HostingEnvironment: "gcp"}, []string{}},
	} {
		m, err := CapabilityProfileMatrix(c, tc.filter, nil)
		if got := jobIDs(m); err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%+v = %v, %v; want %v", tc.filter, got, err, tc.want)
		}
	}
	m, _ := CapabilityProfileMatrix(c, CapabilityProfileFilter{Cadence: capabilityprofile.CadenceWeeklyIfChanged, HostingEnvironment: "aws"}, nil)
	if j := m["include"][0]; j.Timeout != 122 || j.ProvisionedTestInfrastructure != "managed-cloud-platform" {
		t.Errorf("a bounded capability profile's job is %+v; want its ttlMinutes and its cleanupSeconds rounded up to a minute, 122, as the timeout", j)
	}
	sel := nothingSelection()
	if m, err := CapabilityProfileMatrix(c, CapabilityProfileFilter{}, sel); err != nil || len(m["include"]) != 0 {
		t.Errorf("a test selection selecting nothing = %v, %v", m, err)
	}
	sel.CapabilityProfiles.Entries = selects("local-machine/on-pull-requests", "local-machine/nightly")
	if m, err := CapabilityProfileMatrix(c, CapabilityProfileFilter{}, sel); err != nil || !slices.Equal(jobIDs(m), []string{"local-machine/on-pull-requests"}) {
		t.Errorf("a sel = %v, %v", jobIDs(m), err)
	}
	for _, f := range []CapabilityProfileFilter{{Cadence: capabilityprofile.CadenceWeeklyIfChanged}, {Cadence: "hourly"}, {HostingEnvironment: "google"}} {
		if _, err := CapabilityProfileMatrix(c, f, sel); !errors.Is(err, ErrMatrix) {
			t.Errorf("%+v with a sel: %v; want a refusal", f, err)
		}
	}
}

// The gate's matrix holds the pull-request capability profiles no other
// gate job runs: today kubernetes-worker-execution, policy-workflows and
// scim-protocol-compliance.
func TestUnitTheGateMatrixLeavesOutWhatRunsElsewhere(t *testing.T) {
	t.Parallel()
	m, err := CapabilityProfileMatrix(embedded(t), CapabilityProfileFilter{}, nil)
	if want := []string{
		"local-machine/kubernetes-worker-execution", "local-machine/policy-workflows", "local-machine/scim-protocol-compliance",
	}; err != nil || !slices.Equal(jobIDs(m), want) {
		t.Errorf("the gate's matrix = %v, %v; want %v", jobIDs(m), err, want)
	}
}

// The next-PostgreSQL matrix lists, in catalogue order, each capability
// profile whose file declares postgresNext: one job per parallel job
// partition it names, or one job for a profile that runs whole.
func TestUnitPostgresNextMatrixListsWhatTheFilesDeclare(t *testing.T) {
	t.Parallel()
	m := PostgresNextMatrix(embedded(t))
	want := []PostgresNextJob{
		{CapabilityProfile: GoAcceptancePackages},
		{CapabilityProfile: ProductFeatureAcceptance, ParallelJobPartition: "core"},
		{CapabilityProfile: ProductFeatureAcceptance, ParallelJobPartition: "identity"},
	}
	if !slices.Equal(m["include"], want) {
		t.Errorf("the next-PostgreSQL matrix = %v; want %v", m["include"], want)
	}
	if got := PostgresNextMatrix(cadenceCatalog(t))["include"]; got == nil || len(got) != 0 {
		t.Errorf("a catalogue that declares no postgresNext gives %#v; want an empty include", got)
	}
}

// The chat-services matrix lists every service in the order given, for a
// hosted-chat-services profile alone.
func TestUnitChatServiceMatrixListsEveryService(t *testing.T) {
	d := capabilityprofile.Definition{HostingEnvironment: "local-machine", Name: "chat", ProvisionedTestInfrastructure: capabilityprofile.InfrastructureHostedChatServices}
	if m, err := ChatServiceMatrix(d, []string{"a", "b"}); err != nil || !slices.Equal(m["include"], []ChatServiceJob{{"a"}, {"b"}}) {
		t.Errorf("ChatServiceMatrix = %v, %v", m, err)
	}
	d.ProvisionedTestInfrastructure = capabilityprofile.InfrastructureLocalDockerServices
	if _, err := ChatServiceMatrix(d, []string{"a"}); !errors.Is(err, ErrMatrix) {
		t.Errorf("a profile on other infrastructure: %v", err)
	}
}

// The version-control-providers matrix lists every provider in the order
// given, optional as the file says, for a hosted-vcs-providers profile
// alone.
func TestUnitVersionControlProviderMatrixMarksTheOptionalProviders(t *testing.T) {
	t.Parallel()
	d := capabilityprofile.Definition{
		HostingEnvironment: "local-machine", Name: "vcs", ProvisionedTestInfrastructure: capabilityprofile.InfrastructureHostedVCSProviders,
		OptionalVersionControlProviders: []string{"b"},
	}
	m, err := VersionControlProviderMatrix(d, []string{"a", "b"})
	if want := []VersionControlProviderJob{{"a", false}, {"b", true}}; err != nil || !slices.Equal(m["include"], want) {
		t.Errorf("matrix = %v, %v; want %v", m, err, want)
	}
	if _, err := VersionControlProviderMatrix(d, []string{"a"}); !errors.Is(err, ErrMatrix) {
		t.Errorf("an optional provider outside the registry: %v", err)
	}
	d.ProvisionedTestInfrastructure = capabilityprofile.InfrastructureLocalDockerServices
	if _, err := VersionControlProviderMatrix(d, []string{"a", "b"}); !errors.Is(err, ErrMatrix) {
		t.Errorf("a profile off the hosted providers: %v", err)
	}
}

// The stress matrix lists each parallel job partition a file's stress key
// names, and the release index matrix the one test vendorsUpstream names.
func TestUnitScheduledRunMatricesListWhatTheFilesDeclare(t *testing.T) {
	t.Parallel()
	want := []StressJob{
		{CapabilityProfile: ProductFeatureAcceptance, ParallelJobPartition: "terraform-plans"},
		{CapabilityProfile: ProductFeatureAcceptance, ParallelJobPartition: "terraform-vcs"},
		{CapabilityProfile: ProductFeatureAcceptance, ParallelJobPartition: "terraform"},
		{CapabilityProfile: ProductFeatureAcceptance, ParallelJobPartition: "run-credentials"},
		{CapabilityProfile: ProductFeatureAcceptance, ParallelJobPartition: "runs"},
	}
	if got := StressMatrix(embedded(t))["include"]; !slices.Equal(got, want) {
		t.Errorf("the stress matrix = %v; want %v", got, want)
	}
	upstream := []VendorsUpstreamJob{{CapabilityProfile: GoAcceptancePackages, Package: "./internal/vendors/internal/index", Test: "TestAccVendorsUpstream"}}
	if got := VendorsUpstreamMatrix(embedded(t))["include"]; !slices.Equal(got, upstream) {
		t.Errorf("the release index matrix = %v; want %v", got, upstream)
	}
	if got := StressMatrix(cadenceCatalog(t))["include"]; got == nil || len(got) != 0 {
		t.Errorf("a catalogue that declares no stress gives %#v; want an empty include", got)
	}
	if got := VendorsUpstreamMatrix(cadenceCatalog(t))["include"]; got == nil || len(got) != 0 {
		t.Errorf("a catalogue that declares no vendorsUpstream gives %#v; want an empty include", got)
	}
}
