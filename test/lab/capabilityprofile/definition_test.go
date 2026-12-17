package capabilityprofile_test

import (
	"errors"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// root is the catalogue as the checkout holds it.
const root = "test/lab/hosting-environments"

// onDisk is test/lab/hosting-environments as the checkout holds it, without
// the Go files that embed it.
func onDisk(t *testing.T) fstest.MapFS {
	t.Helper()
	files := fstest.MapFS{}
	err := repofiles.Walk(t, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, ".go") {
			return err
		}
		raw, err := repofiles.Read(t, p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(filepath.FromSlash(root), p)
		files[filepath.ToSlash(rel)] = &fstest.MapFile{Data: raw}
		return err
	})
	if err != nil || len(files) == 0 {
		t.Fatalf("read %s: %v", root, err)
	}
	return files
}

func catalog(t *testing.T) *capabilityprofile.Catalog {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// ids are the IDs of definitions, in order.
func ids(definitions []capabilityprofile.Definition) []string {
	out := make([]string, 0, len(definitions))
	for _, d := range definitions {
		out = append(out, d.ID())
	}
	return out
}

// Every file of test/lab/hosting-environments loads, the embedded catalog
// is the checkout's, and each definition's features and roots exist.
func TestUnitEveryCapabilityProfileFileLoads(t *testing.T) {
	disk, err := capabilityprofile.Parse(onDisk(t))
	if err != nil {
		t.Fatal(err)
	}
	embedded := catalog(t)
	if !slices.EqualFunc(disk.Definitions(), embedded.Definitions(), func(a, b capabilityprofile.Definition) bool {
		return a.Digest == b.Digest && a.ID() == b.ID()
	}) {
		t.Errorf("the embedded capability profile files differ from %s", root)
	}
	want := []string{
		"aws/cross-cloud-workers", "aws/deployed-server-journeys", "azure/cross-cloud-workers", "azure/deployed-server-journeys",
		"gcp/cross-cloud-workers", "gcp/deployed-server-journeys",
		"local-machine/deployed-server-journeys", "local-machine/go-acceptance-packages",
		"local-machine/kubernetes-worker-execution", "local-machine/policy-workflows",
		"local-machine/product-feature-acceptance", "local-machine/scim-protocol-compliance",
		"local-machine/vcs-provider-integration",
	}
	if got := ids(embedded.Definitions()); !slices.Equal(got, want) {
		t.Errorf("definitions %v; want %v, ordered by ID", got, want)
	}
	for _, s := range embedded.Definitions() {
		if s.Runs == capabilityprofile.RunsGoPackages {
			continue
		}
		if _, err := fs.Stat(repofiles.FS(t, "."), path.Join("test/acceptance", s.GherkinFeaturePath)); err != nil {
			t.Errorf("%s: features %s: %v", s.ID(), s.GherkinFeaturePath, err)
		}
		want := capabilityprofile.TargetProcess
		if s.Name == "deployed-server-journeys" {
			want = capabilityprofile.TargetDeployed
		}
		if s.Target != want {
			t.Errorf("%s: target %s; want %s: each hosting environment's deployed-server-journeys alone runs a deployed server", s.ID(), s.Target, want)
		}
		for _, r := range s.TerraformRoots {
			if fi, err := fs.Stat(repofiles.FS(t, "."), r); err != nil || !fi.IsDir() {
				t.Errorf("%s: root %s is no directory: %v", s.ID(), r, err)
			}
		}
	}
}

// Every capability profile tag group has a definition placed in it, product
// feature acceptance takes every parallel job partition, and only the vcs provider
// integration names optional version control providers.
func TestUnitEveryPlacementHasADefinition(t *testing.T) {
	c := catalog(t)
	for _, p := range c.Placement().CapabilityProfileTags {
		if !slices.ContainsFunc(c.Definitions(), func(s capabilityprofile.Definition) bool { return s.GherkinPlacement == p.Name }) {
			t.Errorf("no capability profile runs tag group %s", p.Name)
		}
	}
	split, err := c.Definition("local-machine", "product-feature-acceptance")
	if err != nil || split.GherkinPlacement != capabilityprofile.PlacementParallelJobPartitions {
		t.Errorf("product-feature-acceptance = %+v, %v; want it placed in the parallel job partitions", split, err)
	}
	vcs, err := c.Definition("local-machine", "vcs-provider-integration")
	if err != nil || !slices.Equal(vcs.OptionalVersionControlProviders, []string{"bitbucket-data-center"}) {
		t.Errorf("vcs optional providers = %v, %v; want bitbucket-data-center alone", vcs.OptionalVersionControlProviders, err)
	}
	for _, s := range c.Definitions() {
		if s.ID() != vcs.ID() && len(s.OptionalVersionControlProviders) > 0 {
			t.Errorf("%s declares optional providers %v; only %s does", s.ID(), s.OptionalVersionControlProviders, vcs.ID())
		}
	}
	for _, id := range []string{"local-machine/nothing", "nowhere/policy-workflows", "policy-workflows"} {
		if _, err := c.ByID(id); !errors.Is(err, capabilityprofile.ErrUnknownDefinition) {
			t.Errorf("an unknown capability profile %s: %v", id, err)
		}
	}
	if d, err := c.ByID("local-machine/policy-workflows"); err != nil || d.Name != "policy-workflows" || d.HostingEnvironment != "local-machine" {
		t.Errorf("ByID = %+v, %v", d, err)
	}
	if h, n := capabilityprofile.SplitID("local-machine/policy-workflows"); h != "local-machine" || n != "policy-workflows" {
		t.Errorf("SplitID = %q, %q", h, n)
	}
	if h, n := capabilityprofile.SplitID("policies"); h != "" || n != "policies" || (capabilityprofile.Definition{Name: n}).ID() != "policies" {
		t.Errorf("SplitID of a bare name = %q, %q", h, n)
	}
}

// A cloud hosting environment holds its cross-cloud workers file, whose
// provisioned test infrastructure is the managed cloud platform, and local-machine every
// capability profile that runs on the runner.
func TestUnitEveryHostingEnvironmentHasACrossCloudWorkersFileOrIsLocalMachine(t *testing.T) {
	c := catalog(t)
	for _, h := range capabilityprofile.HostingEnvironments {
		in := c.InHostingEnvironment(h)
		if h == capabilityprofile.HostingEnvironmentLocalMachine {
			for _, d := range in {
				if !d.ProvisionedTestInfrastructure.RunnerLocal() && d.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureHostedVCSProviders {
					t.Errorf("%s provisions %s, off the local machine", d.ID(), d.ProvisionedTestInfrastructure)
				}
			}
			continue
		}
		want := []string{h + "/cross-cloud-workers", h + "/deployed-server-journeys"}
		if got := ids(in); !slices.Equal(got, want) || slices.ContainsFunc(in, func(d capabilityprofile.Definition) bool {
			return d.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureManagedCloudPlatform
		}) {
			t.Errorf("hosting environment %s holds %v; want %v, each on the managed cloud platform", h, got, want)
		}
	}
}

// Every hosting environment's deployed-server-journeys selects the same
// gherkin feature scenarios: one tag expression and one feature path, so a
// cloud deployment runs the feature text the local machine runs.
func TestUnitDeployedJourneysSelectTheSameScenariosOnEveryHostingEnvironment(t *testing.T) {
	c := catalog(t)
	local, err := c.Definition(capabilityprofile.HostingEnvironmentLocalMachine, "deployed-server-journeys")
	if err != nil {
		t.Fatal(err)
	}
	if local.GherkinTagExpression == "" || local.GherkinFeaturePath == "" {
		t.Fatalf("local-machine/deployed-server-journeys selects by tags %q and features %q", local.GherkinTagExpression, local.GherkinFeaturePath)
	}
	for _, h := range capabilityprofile.HostingEnvironments {
		d, err := c.Definition(h, "deployed-server-journeys")
		if err != nil {
			t.Errorf("%s: %v", h, err)
			continue
		}
		if d.GherkinTagExpression != local.GherkinTagExpression || d.GherkinFeaturePath != local.GherkinFeaturePath ||
			d.GherkinPlacement != local.GherkinPlacement || d.Target != capabilityprofile.TargetDeployed {
			t.Errorf("%s selects tags %q, features %q and placement %q on target %s; want %s's %q, %q and %q on %s",
				d.ID(), d.GherkinTagExpression, d.GherkinFeaturePath, d.GherkinPlacement, d.Target,
				local.ID(), local.GherkinTagExpression, local.GherkinFeaturePath, local.GherkinPlacement, capabilityprofile.TargetDeployed)
		}
	}
	for _, tag := range []string{"@cross-cloud-workers", "@vcs-provider-integration", "@cloud-credential-federation", "@target:process-only"} {
		if !strings.Contains(local.GherkinTagExpression, "not "+tag) {
			t.Errorf("the deployed journeys' tag expression %q keeps %s", local.GherkinTagExpression, tag)
		}
	}
}

// A pull request may run only the capability profiles whose provisioned test
// infrastructure runs on the runner: the testcontainers', the Docker
// services' and the cluster's.
func TestUnitRunnerLocalSuites(t *testing.T) {
	var local []string
	for _, s := range catalog(t).Definitions() {
		if s.ProvisionedTestInfrastructure.RunnerLocal() {
			local = append(local, s.Name)
		}
	}
	want := []string{
		"deployed-server-journeys", "go-acceptance-packages", "kubernetes-worker-execution", "policy-workflows",
		"product-feature-acceptance", "scim-protocol-compliance",
	}
	if !slices.Equal(local, want) {
		t.Errorf("runner-local capability profiles %v; want %v", local, want)
	}
}

func TestUnitGoAcceptancePackagesRunsGoPackages(t *testing.T) {
	var packages []string
	for _, s := range catalog(t).Definitions() {
		if s.Runs == capabilityprofile.RunsGoPackages {
			packages = append(packages, s.ID())
		}
	}
	if !slices.Equal(packages, []string{"local-machine/go-acceptance-packages"}) {
		t.Errorf("capability profiles that run go-packages %v; want go-acceptance-packages alone", packages)
	}
}

const cloudProfile = `runTriggerCadence: weekly-if-changed
target: process
provisionedTestInfrastructure: managed-cloud-platform
gherkinPlacement: cross-cloud-workers
gherkinFeaturePath: features/workers/cross_cloud_workers.feature
`

const localProfile = "runTriggerCadence: pull-request\ntarget: process\nprovisionedTestInfrastructure: local-testcontainers\ngherkinFeaturePath: features\n"

// A capability profile file that breaks the schema is refused, naming the
// file: an unknown key, infrastructure outside its hosting environment,
// worker pool clouds or bounds, and a malformed target, infrastructure,
// root, runs, placement, feature path or optional provider.
func TestUnitInvalidDefinitionsAreRefused(t *testing.T) {
	disk := onDisk(t)
	valid := func(file, data string) fstest.MapFS {
		fsys := fstest.MapFS{capabilityprofile.PlacementFile: disk[capabilityprofile.PlacementFile]}
		if dir := path.Dir(file); slices.Contains(capabilityprofile.WorkerPoolClouds, dir) {
			fsys[dir+"/"+capabilityprofile.EnvironmentFile] = &fstest.MapFile{Data: []byte(environmentFixture)}
		}
		fsys[file] = &fstest.MapFile{Data: []byte(data)}
		return fsys
	}
	// The cloud fixture is placed in its own tag group, so every refusal of
	// a variant below comes from the variant's change.
	const cloudFile = "aws/cross-cloud-workers.yaml"
	if _, err := capabilityprofile.Parse(valid(cloudFile, cloudProfile)); err != nil {
		t.Fatalf("the valid fixture: %v", err)
	}
	for _, host := range []string{"azure", "gcp"} {
		if _, err := capabilityprofile.Parse(valid(host+"/cross-cloud-workers.yaml", cloudProfile)); err != nil {
			t.Errorf("hosted on %s: %v", host, err)
		}
	}
	for file, data := range map[string]string{
		"local-machine/x.yaml":                        localProfile,
		"local-machine/y.yaml":                        localProfile + "gherkinPlacement: parallel-job-partitions\n",
		"local-machine/vcs-provider-integration.yaml": localProfile + "gherkinPlacement: vcs-provider-integration\n",
	} {
		if _, err := capabilityprofile.Parse(valid(file, data)); err != nil {
			t.Errorf("%s %q: %v", file, data, err)
		}
	}
	for name, data := range map[string]string{
		"unknown-key":     cloudProfile + "region: eu-west-1\n",
		"old-key":         cloudProfile + "clouds: [aws, azure, gcp]\n",
		"multicloud":      strings.Replace(cloudProfile, "provisionedTestInfrastructure: managed-cloud-platform", "provisionedTestInfrastructure: multicloud", 1),
		"runner-on-cloud": localProfile,
	} {
		_, err := capabilityprofile.Parse(valid(cloudFile, data))
		if !errors.Is(err, capabilityprofile.ErrInvalidDefinition) || !strings.Contains(err.Error(), "aws/cross-cloud-workers") ||
			strings.Contains(err.Error(), "own name") {
			t.Errorf("%s as %s: %v; want a refusal naming the file", name, cloudFile, err)
		}
	}
	for name, data := range map[string]string{
		"cloud-on-local":       cloudProfile,
		"bounds-on-local":      "runTriggerCadence: weekly-if-changed\ntarget: process\nprovisionedTestInfrastructure: hosted-vcs-providers\ngherkinFeaturePath: features\nbounds: {parallelism: 1}\n",
		"unknown-target":       "runTriggerCadence: pull-request\ntarget: cloud\nprovisionedTestInfrastructure: local-testcontainers\ngherkinFeaturePath: features\n",
		"no-target":            "runTriggerCadence: pull-request\nprovisionedTestInfrastructure: local-testcontainers\ngherkinFeaturePath: features\n",
		"no-platform":          "runTriggerCadence: pull-request\ntarget: process\ngherkinFeaturePath: features\n",
		"unknown-platform":     "runTriggerCadence: pull-request\ntarget: process\nprovisionedTestInfrastructure: laptop\ngherkinFeaturePath: features\n",
		"old-platform-key":     "runTriggerCadence: pull-request\ntarget: process\nplatform: local-testcontainers\ngherkinFeaturePath: features\n",
		"clouds-on-runner":     localProfile + "workerPoolClouds: [aws, azure, gcp]\n",
		"root-outside":         "runTriggerCadence: pull-request\ntarget: process\nprovisionedTestInfrastructure: local-docker-services\nterraformRoots: [deploy/terraform]\ngherkinFeaturePath: features\n",
		"root-unclean":         "runTriggerCadence: pull-request\ntarget: process\nprovisionedTestInfrastructure: local-docker-services\nterraformRoots: [test/terraform/hosted-vcs-providers/../vcs]\ngherkinFeaturePath: features\n",
		"root-twice":           "runTriggerCadence: pull-request\ntarget: process\nprovisionedTestInfrastructure: local-docker-services\nterraformRoots: [test/terraform/hosted-vcs-providers, test/terraform/hosted-vcs-providers]\ngherkinFeaturePath: features\n",
		"unknown-runs":         "runTriggerCadence: pull-request\nruns: scripts\ntarget: process\nprovisionedTestInfrastructure: local-testcontainers\ngherkinFeaturePath: features\n",
		"old-kind":             "runTriggerCadence: pull-request\nkind: packages\nprovisionedTestInfrastructure: local-testcontainers\n",
		"packages-target":      "runTriggerCadence: pull-request\nruns: go-packages\ntarget: process\nprovisionedTestInfrastructure: local-testcontainers\n",
		"packages-features":    "runTriggerCadence: pull-request\nruns: go-packages\nprovisionedTestInfrastructure: local-testcontainers\ngherkinFeaturePath: features\n",
		"packages-placement":   "runTriggerCadence: pull-request\nruns: go-packages\nprovisionedTestInfrastructure: local-testcontainers\ngherkinPlacement: parallel-job-partitions\n",
		"packages-platform":    "runTriggerCadence: pull-request\nruns: go-packages\nprovisionedTestInfrastructure: local-docker-services\n",
		"unknown-placement":    localProfile + "gherkinPlacement: everything\n",
		"pull-request-placing": localProfile + "gherkinPlacement: core\n",
		"outside-features":     "runTriggerCadence: pull-request\ntarget: process\nprovisionedTestInfrastructure: local-testcontainers\ngherkinFeaturePath: ../features\n",
		"unclean-features":     "runTriggerCadence: pull-request\ntarget: process\nprovisionedTestInfrastructure: local-testcontainers\ngherkinFeaturePath: features/./core\n",
		"optional-twice":       localProfile + "optionalVersionControlProviders: [gitlab, gitlab]\n",
		"optional-shape":       localProfile + "optionalVersionControlProviders: [Bitbucket DC]\n",
		"optional-hyphens":     localProfile + "optionalVersionControlProviders: [bitbucket--dc]\n",
		"two-documents":        localProfile + "---\ntarget: process\n",
		"empty":                "",
		"not-yaml":             "target: [process\n",
	} {
		if _, err := capabilityprofile.Parse(
			valid("local-machine/"+name+".yaml", data),
		); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) ||
			!strings.Contains(err.Error(), name) || strings.Contains(err.Error(), "own name") {
			t.Errorf("local-machine/%s: %v; want a refusal naming the file", name, err)
		}
	}
	for name, fsys := range map[string]fstest.MapFS{
		"misnamed":    valid("local-machine/Core.yaml", localProfile),
		"extension":   valid("local-machine/core.yml", localProfile),
		"directory":   {capabilityprofile.PlacementFile: disk[capabilityprofile.PlacementFile], "local-machine/core.yaml/x": {}},
		"environment": valid("aws/environment.yaml", cloudProfile),
		"root-file":   valid("core.yaml", localProfile),
		"root-yml":    valid("notes.md", "notes"),
	} {
		if _, err := capabilityprofile.Parse(fsys); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) {
			t.Errorf("%s: %v; want a refusal", name, err)
		}
	}
}

// A directory other than a hosting environment is refused, naming it, so
// a misspelt one never goes unread.
func TestUnitParseRefusesAnUnknownHostingEnvironment(t *testing.T) {
	disk := onDisk(t)
	for _, dir := range []string{"amazon", "local", "Local-Machine"} {
		fsys := fstest.MapFS{capabilityprofile.PlacementFile: disk[capabilityprofile.PlacementFile]}
		fsys[dir+"/x.yaml"] = &fstest.MapFile{Data: []byte(localProfile)}
		if _, err := capabilityprofile.Parse(fsys); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) || !strings.Contains(err.Error(), dir) {
			t.Errorf("%s: %v; want a refusal naming it", dir, err)
		}
	}
}

// A directory inside a hosting environment is refused: a capability
// profile is one level deep.
func TestUnitParseRefusesANestedDirectory(t *testing.T) {
	disk := onDisk(t)
	fsys := fstest.MapFS{capabilityprofile.PlacementFile: disk[capabilityprofile.PlacementFile]}
	fsys["local-machine/nested/x.yaml"] = &fstest.MapFile{Data: []byte(localProfile)}
	if _, err := capabilityprofile.Parse(fsys); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) || !strings.Contains(err.Error(), "local-machine/nested") {
		t.Errorf("a nested directory: %v; want a refusal naming it", err)
	}
}

// gherkinPlacement: parallel-job-partitions is refused while a placement
// group carries that name.
func TestUnitParallelJobPartitionsIsRefusedWhenAPlacementGroupTakesItsName(t *testing.T) {
	good := string(onDisk(t)[capabilityprofile.PlacementFile].Data)
	clash := strings.Replace(good, "name: vcs-provider-integration", "name: "+capabilityprofile.PlacementParallelJobPartitions, 1)
	fsys := fstest.MapFS{
		capabilityprofile.PlacementFile: {Data: []byte(clash)},
		"local-machine/x.yaml":          {Data: []byte(localProfile + "gherkinPlacement: parallel-job-partitions\n")},
	}
	if _, err := capabilityprofile.Parse(fsys); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) {
		t.Errorf("an ambiguous placement: %v; want a refusal", err)
	}
}

// A capability profile placed in a tag group carries the group's name, so
// a profile's placement tag is its own name: a group is refused for any
// other profile, in whichever hosting environment, and every profile on
// disk placed in a group is named after it.
func TestUnitAPlacementTagGroupIsNamedAfterItsCapabilityProfile(t *testing.T) {
	disk := onDisk(t)
	for _, file := range []string{"local-machine/x.yaml", "local-machine/kubernetes-worker-execution.yaml"} {
		fsys := fstest.MapFS{
			capabilityprofile.PlacementFile: disk[capabilityprofile.PlacementFile],
			file:                            {Data: []byte(localProfile + "gherkinPlacement: vcs-provider-integration\n")},
		}
		_, err := capabilityprofile.Parse(fsys)
		if !errors.Is(err, capabilityprofile.ErrInvalidDefinition) || !strings.Contains(err.Error(), "own name") {
			t.Errorf("%s placed in vcs-provider-integration: %v; want a refusal for its name", file, err)
		}
	}
	fsys := fstest.MapFS{
		capabilityprofile.PlacementFile: disk[capabilityprofile.PlacementFile],
		"gcp/workers.yaml":              {Data: []byte(cloudProfile)},
	}
	if _, err := capabilityprofile.Parse(fsys); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) || !strings.Contains(err.Error(), "own name") {
		t.Errorf("gcp/workers placed in cross-cloud-workers: %v; want a refusal for its name", err)
	}
	placed := 0
	for _, d := range catalog(t).Definitions() {
		if d.GherkinPlacement == "" || d.GherkinPlacement == capabilityprofile.PlacementParallelJobPartitions {
			continue
		}
		placed++
		if d.GherkinPlacement != d.Name {
			t.Errorf("%s is placed in %s", d.ID(), d.GherkinPlacement)
		}
	}
	if placed != 6 {
		t.Errorf("%d capability profiles are placed in a tag group; want 6: three local-machine ones and cross-cloud-workers on each cloud", placed)
	}
}

func TestUnitInvalidPlacementsAreRefused(t *testing.T) {
	good := string(onDisk(t)[capabilityprofile.PlacementFile].Data)
	for name, data := range map[string]string{
		"unknown-key":           good + "extra: true\n",
		"old-key":               strings.Replace(good, "capabilityProfileTags:", "labs:", 1),
		"repeated-name":         strings.Replace(good, "name: identity", "name: core", 1),
		"repeated-tag":          strings.Replace(good, `tags: ["@identity"]`, `tags: ["@postgres"]`, 1),
		"untagged":              strings.Replace(good, `tags: ["@identity"]`, `tags: []`, 1),
		"non-placing-tag":       strings.Replace(good, `tags: ["@identity"]`, `tags: ["@quarantine"]`, 1),
		"no-at":                 strings.Replace(good, `tags: ["@identity"]`, `tags: ["identity"]`, 1),
		"profile-tag-fallback":  strings.Replace(good, "fallbackParallelJobPartition: core", "fallbackParallelJobPartition: vcs-provider-integration", 1),
		"no-parallel-partition": strings.SplitN(good, "parallelJobPartitions:", 2)[0] + "fallbackParallelJobPartition: core\n",
		"missing-placement":     "",
	} {
		fsys := fstest.MapFS{}
		if data != "" {
			fsys[capabilityprofile.PlacementFile] = &fstest.MapFile{Data: []byte(data)}
		}
		if _, err := capabilityprofile.Parse(fsys); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) {
			t.Errorf("%s: %v; want a refusal", name, err)
		}
	}
	if _, err := capabilityprofile.Parse(failingFS{}); err == nil {
		t.Error("an unreadable directory parsed")
	}
}

type failingFS struct{}

func (failingFS) Open(string) (fs.File, error) { return nil, fs.ErrPermission }

// Every capability profile file states when it runs: a file without
// runTriggerCadence, with another value, or with pull-request on
// infrastructure outside the runner is refused, and each file on disk
// states one of the three.
func TestUnitDefinitionRequiresARunTriggerCadence(t *testing.T) {
	disk := onDisk(t)
	parse := func(file, data string) error {
		fsys := fstest.MapFS{
			capabilityprofile.PlacementFile: disk[capabilityprofile.PlacementFile],
			file:                            {Data: []byte(data)},
		}
		if strings.HasPrefix(file, "aws/") {
			fsys["aws/"+capabilityprofile.EnvironmentFile] = &fstest.MapFile{Data: []byte(environmentFixture)}
		}
		_, err := capabilityprofile.Parse(fsys)
		return err
	}
	withoutCadence := strings.Replace(localProfile, "runTriggerCadence: pull-request\n", "", 1)
	for name, data := range map[string]string{
		"missing": withoutCadence,
		"other":   "runTriggerCadence: hourly\n" + withoutCadence,
		"vcs-on-pull-requests": "runTriggerCadence: pull-request\ntarget: process\nprovisionedTestInfrastructure: hosted-vcs-providers\n" +
			"gherkinFeaturePath: features\n",
	} {
		if err := parse("local-machine/"+name+".yaml", data); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) ||
			!strings.Contains(err.Error(), "runTriggerCadence") {
			t.Errorf("%s: %v; want a refusal naming runTriggerCadence", name, err)
		}
	}
	for _, cadence := range capabilityprofile.Cadences {
		data := strings.Replace(cloudProfile, "runTriggerCadence: weekly-if-changed", "runTriggerCadence: "+string(cadence), 1)
		err := parse("aws/cross-cloud-workers.yaml", data)
		if (err == nil) != (cadence != capabilityprofile.CadencePullRequest) {
			t.Errorf("a managed cloud profile of cadence %s: %v", cadence, err)
		}
	}
	for _, d := range catalog(t).Definitions() {
		if !slices.Contains(capabilityprofile.Cadences, d.RunTriggerCadence) {
			t.Errorf("%s runs %q", d.ID(), d.RunTriggerCadence)
		}
	}
}

// A job outlives the TTL by the cleanup bound, rounded up to a whole
// minute, so a run that expires is never killed during its cleanup.
func TestUnitJobTimeoutLeavesTheCleanupBoundAfterTheTTL(t *testing.T) {
	for _, tc := range []struct{ ttl, cleanup, want int }{{300, 1800, 330}, {300, 3600, 360}, {120, 60, 121}, {120, 61, 122}, {30, 5400, 120}} {
		b := capabilityprofile.Bounds{TTLMinutes: tc.ttl, CleanupSeconds: tc.cleanup}
		if got := b.JobTimeoutMinutes(); got != tc.want {
			t.Errorf("ttlMinutes %d and cleanupSeconds %d give a job of %d minutes; want %d", tc.ttl, tc.cleanup, got, tc.want)
		}
	}
}
