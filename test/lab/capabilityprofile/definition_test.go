package capabilityprofile_test

import (
	"errors"
	"io/fs"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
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
		"aws/cloud-credential-federation",
		"aws/cross-cloud-workers",
		"aws/deployed-server-journeys",
		"aws/key-encryption-keys",
		"aws/object-storage-drivers",
		"aws/vcs-provider-integration",
		"azure/cloud-credential-federation",
		"azure/cross-cloud-workers",
		"azure/deployed-server-journeys",
		"azure/key-encryption-keys",
		"azure/object-storage-drivers",
		"azure/vcs-provider-integration",
		"gcp/cloud-credential-federation",
		"gcp/cross-cloud-workers",
		"gcp/deployed-server-journeys",
		"gcp/key-encryption-keys",
		"gcp/object-storage-drivers",
		"gcp/vcs-provider-integration",
		"local-machine/chat-service-integration",
		"local-machine/deployed-server-journeys",
		"local-machine/go-acceptance-packages",
		"local-machine/kubernetes-worker-execution",
		"local-machine/policy-workflows",
		"local-machine/product-feature-acceptance",
		"local-machine/scim-protocol-compliance",
		"local-machine/vcs-provider-integration",
	}
	if got := ids(embedded.Definitions()); !slices.Equal(got, want) {
		t.Errorf("definitions %v; want %v, ordered by ID", got, want)
	}
	for _, s := range embedded.Definitions() {
		for _, p := range s.Packages {
			if fi, err := fs.Stat(repofiles.FS(t, "."), strings.TrimPrefix(p.Path, "./")); err != nil || !fi.IsDir() {
				t.Errorf("%s: package %s is no directory: %v", s.ID(), p.Path, err)
			}
		}
		if s.Runs == capabilityprofile.RunsGoPackages {
			for _, r := range s.TerraformRoots {
				if fi, err := fs.Stat(repofiles.FS(t, "."), r); err != nil || !fi.IsDir() {
					t.Errorf("%s: root %s is no directory: %v", s.ID(), r, err)
				}
			}
			continue
		}
		if _, err := fs.Stat(repofiles.FS(t, "."), path.Join("test/acceptance", s.GherkinFeaturePath)); err != nil {
			t.Errorf("%s: features %s: %v", s.ID(), s.GherkinFeaturePath, err)
		}
		want := capabilityprofile.TargetProcess
		if s.Name == "deployed-server-journeys" || s.Name == "cross-cloud-workers" || s.Name == "cloud-credential-federation" ||
			s.Name == "vcs-provider-integration" && s.HostingEnvironment != capabilityprofile.HostingEnvironmentLocalMachine {
			want = capabilityprofile.TargetDeployed
		}
		if s.Target != want {
			t.Errorf(
				"%s: target %s; want %s: each hosting environment's deployed-server-journeys, cross-cloud-workers and cloud-credential-federation, and each cloud's vcs-provider-integration, alone run a deployed server",
				s.ID(),
				s.Target,
				want,
			)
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

// A cloud hosting environment holds its cross-cloud workers and deployed
// journeys files, whose provisioned test infrastructure is the managed
// cloud platform, and its object storage drivers file on its bootstrapped
// cloud resources, and local-machine every capability profile that runs on
// the runner or against a hosted service from it.
func TestUnitEveryHostingEnvironmentHasACrossCloudWorkersFileOrIsLocalMachine(t *testing.T) {
	c := catalog(t)
	for _, h := range capabilityprofile.HostingEnvironments {
		in := c.InHostingEnvironment(h)
		if h == capabilityprofile.HostingEnvironmentLocalMachine {
			for _, d := range in {
				if !d.ProvisionedTestInfrastructure.RunnerLocal() && d.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureHostedVCSProviders &&
					d.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureHostedChatServices {
					t.Errorf("%s provisions %s, off the local machine", d.ID(), d.ProvisionedTestInfrastructure)
				}
			}
			continue
		}
		want := []string{
			h + "/cloud-credential-federation",
			h + "/cross-cloud-workers",
			h + "/deployed-server-journeys",
			h + "/key-encryption-keys",
			h + "/object-storage-drivers",
			h + "/vcs-provider-integration",
		}
		if got := ids(in); !slices.Equal(got, want) || slices.ContainsFunc(in, func(d capabilityprofile.Definition) bool {
			infrastructure := capabilityprofile.InfrastructureManagedCloudPlatform
			if d.Name == "object-storage-drivers" || d.Name == "key-encryption-keys" {
				infrastructure = capabilityprofile.InfrastructureBootstrappedCloudResources
			}
			return d.ProvisionedTestInfrastructure != infrastructure
		}) {
			t.Errorf(
				"hosting environment %s holds %v; want %v, object-storage-drivers and key-encryption-keys on its bootstrapped cloud resources and the rest on the managed cloud platform",
				h,
				got,
				want,
			)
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
	want := []string{
		"aws/key-encryption-keys", "aws/object-storage-drivers", "azure/key-encryption-keys", "azure/object-storage-drivers",
		"gcp/key-encryption-keys", "gcp/object-storage-drivers", "local-machine/go-acceptance-packages",
	}
	if !slices.Equal(packages, want) {
		t.Errorf("capability profiles that run go-packages %v; want %v", packages, want)
	}
}

// The next-PostgreSQL run is declared by the capability profile files it
// covers: product-feature-acceptance's core and identity parallel job
// partitions, which reach the stores, and go-acceptance-packages whole.
func TestUnitPostgresNextIsDeclaredByTheFilesItCovers(t *testing.T) {
	var got []string
	for _, d := range catalog(t).Definitions() {
		if d.PostgresNext != nil {
			got = append(got, d.ID()+" "+strings.Join(d.PostgresNext.ParallelJobPartitions, ","))
		}
	}
	want := []string{"local-machine/go-acceptance-packages ", "local-machine/product-feature-acceptance core,identity"}
	if !slices.Equal(got, want) {
		t.Errorf("postgresNext is declared by %q; want %q", got, want)
	}
}

// postgresNext names known parallel job partitions of a profile placed in
// them, each once, names none for a profile that runs whole, and is
// refused off the local machine's testcontainers.
func TestUnitPostgresNextRefusesWhatTheRunCannotRun(t *testing.T) {
	disk := onDisk(t)
	parse := func(file, data string) error {
		fsys := fstest.MapFS{capabilityprofile.PlacementFile: disk[capabilityprofile.PlacementFile]}
		if dir := path.Dir(file); slices.Contains(capabilityprofile.WorkerPoolClouds, dir) {
			fsys[dir+"/"+capabilityprofile.EnvironmentFile] = &fstest.MapFile{Data: []byte(environmentFixture)}
		}
		fsys[file] = &fstest.MapFile{Data: []byte(data)}
		_, err := capabilityprofile.Parse(fsys)
		return err
	}
	placed := localProfile + "gherkinPlacement: parallel-job-partitions\n"
	packages := "runTriggerCadence: pull-request\nruns: go-packages\nprovisionedTestInfrastructure: local-testcontainers\n"
	for name, data := range map[string]string{
		"partitions": placed + "postgresNext:\n  parallelJobPartitions: [core, identity]\n",
		"packages":   packages + "postgresNext: {}\n",
	} {
		if err := parse("local-machine/"+name+".yaml", data); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, data := range map[string]string{
		"unknown-partition":   placed + "postgresNext:\n  parallelJobPartitions: [core, nightly]\n",
		"partition-twice":     placed + "postgresNext:\n  parallelJobPartitions: [core, core]\n",
		"no-partition":        placed + "postgresNext: {}\n",
		"partitions-of-whole": packages + "postgresNext:\n  parallelJobPartitions: [core]\n",
		"unplaced-partitions": localProfile + "postgresNext:\n  parallelJobPartitions: [core]\n",
		"on-docker-services":  "runTriggerCadence: pull-request\ntarget: process\nprovisionedTestInfrastructure: local-docker-services\ngherkinFeaturePath: features\npostgresNext: {}\n",
		"unknown-key":         placed + "postgresNext:\n  parallelJobPartitions: [core]\n  major: 19\n",
	} {
		if err := parse("local-machine/"+name+".yaml", data); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) || !strings.Contains(err.Error(), name) {
			t.Errorf("local-machine/%s: %v; want a refusal naming the file", name, err)
		}
	}
	if err := parse("aws/cross-cloud-workers.yaml", cloudProfile+"postgresNext: {}\n"); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) ||
		!strings.Contains(err.Error(), "postgresNext") {
		t.Errorf("a cloud hosting environment's profile: %v; want a refusal naming postgresNext", err)
	}
}

// bootstrappedProfile is a valid aws bootstrapped-cloud-resources file.
const bootstrappedProfile = `runTriggerCadence: weekly-if-changed
runs: go-packages
provisionedTestInfrastructure: bootstrapped-cloud-resources
terraformRoots: [test/terraform/cloud/objectstore/aws]
packages:
  - {path: ./internal/platform/objectstore/s3, run: ^TestE2ES3Cloud$}
inputs:
  - {from: OBJECTSTORE_AWS_BUCKET, to: INFRAWEAVE_TEST_S3_BUCKET}
identities:
  - name: writer
    aws: {role: WRITER_ROLE, region: REGION}
  - name: deleter
    aws: {role: DELETER_ROLE, region: REGION}
`

// A bootstrapped-cloud-resources file runs go-packages with its packages,
// inputs and identities, each identity of its own hosting environment's
// cloud and naming variables, never identifiers; no other infrastructure
// takes those keys.
func TestUnitBootstrappedProfileRequiresPackagesInputsAndIdentities(t *testing.T) {
	disk := onDisk(t)
	parse := func(file, data string) (*capabilityprofile.Catalog, error) {
		return capabilityprofile.Parse(fstest.MapFS{
			capabilityprofile.PlacementFile: disk[capabilityprofile.PlacementFile],
			file:                            {Data: []byte(data)},
		})
	}
	c, err := parse("aws/drivers.yaml", bootstrappedProfile)
	if err != nil {
		t.Fatalf("the valid fixture: %v", err)
	}
	d, err := c.Definition("aws", "drivers")
	if err != nil || len(d.Identities) != 2 || d.Identities[0].Cloud() != "aws" ||
		!slices.Equal(d.Identities[1].Variables(), []string{"DELETER_ROLE", "REGION"}) {
		t.Fatalf("the valid fixture decodes as %+v, %v", d, err)
	}
	azure := strings.NewReplacer(
		"aws: {role: WRITER_ROLE, region: REGION}", "azure: {clientId: WRITER, tenantId: TENANT, subscriptionId: SUBSCRIPTION}",
		"aws: {role: DELETER_ROLE, region: REGION}", "azure: {clientId: DELETER, tenantId: TENANT, subscriptionId: SUBSCRIPTION}",
	).Replace(bootstrappedProfile)
	gcp := strings.NewReplacer(
		"aws: {role: WRITER_ROLE, region: REGION}", "gcp: {workloadIdentityProvider: PROVIDER, serviceAccount: WRITER}",
		"aws: {role: DELETER_ROLE, region: REGION}", "gcp: {workloadIdentityProvider: PROVIDER, serviceAccount: DELETER}",
	).Replace(bootstrappedProfile)
	for file, data := range map[string]string{"azure/drivers.yaml": azure, "gcp/drivers.yaml": gcp} {
		c, err := parse(file, data)
		if err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		h, n := capabilityprofile.SplitID(strings.TrimSuffix(file, ".yaml"))
		if d, err := c.Definition(h, n); err != nil || d.Identities[0].Cloud() != h || len(d.Identities[0].Variables()) == 0 {
			t.Errorf("%s decodes as %+v, %v", file, d, err)
		}
	}
	replace := func(old, new string) string {
		if !strings.Contains(bootstrappedProfile, old) {
			t.Fatalf("the fixture lacks %q", old)
		}
		return strings.Replace(bootstrappedProfile, old, new, 1)
	}
	section := func(key string) string {
		start := strings.Index(bootstrappedProfile, key+":\n")
		end := start + len(key) + 2
		for end < len(bootstrappedProfile) && strings.HasPrefix(bootstrappedProfile[end:], "  ") {
			end += strings.Index(bootstrappedProfile[end:], "\n") + 1
		}
		return bootstrappedProfile[:start] + bootstrappedProfile[end:]
	}
	for name, tt := range map[string]struct{ file, data, want string }{
		"no packages":            {"aws/drivers.yaml", section("packages"), "packages: a bootstrapped-cloud-resources profile lists at least one"},
		"no inputs":              {"aws/drivers.yaml", section("inputs"), "inputs: a bootstrapped-cloud-resources profile lists at least one"},
		"no identities":          {"aws/drivers.yaml", section("identities"), "identities: a bootstrapped-cloud-resources profile signs in as 1 to 2 identities, not 0"},
		"an identity of another": {"azure/drivers.yaml", bootstrappedProfile, "identities[0]: writer names one cloud block, azure"},
		"two cloud blocks":       {"aws/drivers.yaml", replace("region: REGION}\n  - name: deleter", "region: REGION}\n    gcp: {workloadIdentityProvider: P, serviceAccount: S}\n  - name: deleter"), "identities[0]: writer names one cloud block, aws"},
		"no cloud block":         {"aws/drivers.yaml", replace("    aws: {role: WRITER_ROLE, region: REGION}\n", ""), "identities[0]: writer names one cloud block"},
		"an identifier":          {"aws/drivers.yaml", replace("role: WRITER_ROLE", "role: arn:aws:iam::role/writer"), `identities[0].aws: "arn:aws:iam::role/writer" is not the name of a variable`},
		"an empty variable":      {"aws/drivers.yaml", replace("region: REGION}\n  - name: deleter", "region: ''}\n  - name: deleter"), `identities[0].aws: "" is not the name`},
		"an unknown identity":    {"aws/drivers.yaml", replace("name: writer", "name: admin"), `identities[0].name: "admin" is none of [writer deleter ci]`},
		"an identity twice":      {"aws/drivers.yaml", replace("name: deleter", "name: writer"), "identities[1].name: writer is listed twice"},
		"three identities":       {"aws/drivers.yaml", bootstrappedProfile + "  - name: ci\n    aws: {role: R, region: G}\n", "signs in as 1 to 2 identities, not 3"},
		"an unknown cloud key":   {"aws/drivers.yaml", replace("region: REGION}\n  - name: deleter", "region: REGION, account: A}\n  - name: deleter"), "field account not found"},
		"a lab package":          {"aws/drivers.yaml", replace("./internal/platform/objectstore/s3", "./tools/infraweave-lab"), `packages[0].path: "./tools/infraweave-lab" is not a clean package path under ./internal/`},
		"an unclean package":     {"aws/drivers.yaml", replace("./internal/platform/objectstore/s3", "./internal/../tools"), "packages[0].path"},
		"a bare package":         {"aws/drivers.yaml", replace("./internal/platform/objectstore/s3", "internal/platform/objectstore/s3"), "packages[0].path"},
		"an unanchored run":      {"aws/drivers.yaml", replace("^TestE2ES3Cloud$", "TestE2ES3Cloud"), `packages[0].run: "TestE2ES3Cloud" is not an anchored pattern`},
		"a TestAcc run":          {"aws/drivers.yaml", replace("^TestE2ES3Cloud$", "^TestAccS3$"), "packages[0].run"},
		"a lowercase from":       {"aws/drivers.yaml", replace("from: OBJECTSTORE_AWS_BUCKET", "from: bucket"), `inputs[0].from: "bucket" is not a variable name`},
		"a lowercase to":         {"aws/drivers.yaml", replace("to: INFRAWEAVE_TEST_S3_BUCKET", "to: s3_bucket"), `inputs[0].to: "s3_bucket" is not a variable name`},
		"a to twice":             {"aws/drivers.yaml", replace("to: INFRAWEAVE_TEST_S3_BUCKET}\n", "to: INFRAWEAVE_TEST_S3_BUCKET}\n  - {from: OTHER, to: INFRAWEAVE_TEST_S3_BUCKET}\n"), "inputs[1].to: INFRAWEAVE_TEST_S3_BUCKET is set twice"},
		"gherkin features":       {"aws/drivers.yaml", replace("runs: go-packages\n", "runs: go-packages\ngherkinFeaturePath: features\n"), "runs go-packages, with no target"},
		"gherkin runs":           {"aws/drivers.yaml", replace("runs: go-packages\n", ""), "runs go-packages, with no target"},
		"on the local machine":   {"local-machine/drivers.yaml", bootstrappedProfile, "runs in a cloud hosting environment, one of [aws azure gcp], not \"local-machine\""},
		"a root outside":         {"aws/drivers.yaml", replace("test/terraform/cloud/objectstore/aws", "deploy/terraform"), `root "deploy/terraform" is not a distinct, clean directory`},
		"on a pull request":      {"aws/drivers.yaml", replace("weekly-if-changed", "pull-request"), "needs a runner-local provisioned test infrastructure"},
		"keys on another":        {"local-machine/drivers.yaml", localProfile + "inputs:\n  - {from: A, to: B}\n", "packages, inputs and identities belong to a definition that runs go-packages on provisionedTestInfrastructure bootstrapped-cloud-resources"},
		"identities on another":  {"aws/cross-cloud-workers.yaml", cloudProfile + "identities:\n  - name: ci\n    aws: {role: R, region: G}\n", "packages, inputs and identities belong to"},
		"packages on go-packages": {
			"local-machine/go-acceptance-packages.yaml",
			"runTriggerCadence: pull-request\nruns: go-packages\nprovisionedTestInfrastructure: local-testcontainers\npackages:\n  - {path: ./internal/x, run: ^TestE2EX$}\n",
			"packages, inputs and identities belong to",
		},
	} {
		fsys := fstest.MapFS{capabilityprofile.PlacementFile: disk[capabilityprofile.PlacementFile], tt.file: {Data: []byte(tt.data)}}
		if dir := path.Dir(tt.file); tt.file == "aws/cross-cloud-workers.yaml" {
			fsys[dir+"/"+capabilityprofile.EnvironmentFile] = &fstest.MapFile{Data: []byte(environmentFixture)}
		}
		_, err := capabilityprofile.Parse(fsys)
		if !errors.Is(err, capabilityprofile.ErrInvalidDefinition) || !strings.Contains(err.Error(), tt.want) ||
			!strings.Contains(err.Error(), strings.TrimSuffix(tt.file, ".yaml")) {
			t.Errorf("%s: %v; want a refusal of %s that says %q", name, err, tt.file, tt.want)
		}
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
	if placed != 10 {
		t.Errorf("%d capability profiles are placed in a tag group; want 10: four local-machine ones and cross-cloud-workers and vcs-provider-integration on each cloud", placed)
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

// A dimensions key belongs to a managed cloud platform profile alone: on
// every other provisioned test infrastructure it is refused, naming the
// file, and on the managed cloud platform an unknown dimension, an empty
// one or a repeated or malformed value is refused too.
func TestUnitDimensionsAreRefusedOffTheManagedCloudPlatform(t *testing.T) {
	disk := onDisk(t)
	parse := func(file, data string) error {
		fsys := fstest.MapFS{capabilityprofile.PlacementFile: disk[capabilityprofile.PlacementFile]}
		if dir := path.Dir(file); slices.Contains(capabilityprofile.WorkerPoolClouds, dir) {
			fsys[dir+"/"+capabilityprofile.EnvironmentFile] = &fstest.MapFile{Data: []byte(environmentFixture)}
		}
		fsys[file] = &fstest.MapFile{Data: []byte(data)}
		_, err := capabilityprofile.Parse(fsys)
		return err
	}
	const dimensions = "dimensions:\n  worker-pool-cloud: [aws, azure, gcp]\n"
	if err := parse("aws/cross-cloud-workers.yaml", cloudProfile+dimensions); err != nil {
		t.Fatalf("dimensions on the managed cloud platform: %v", err)
	}
	for name, data := range map[string]string{
		"local-testcontainers":  localProfile + dimensions,
		"local-docker-services": strings.Replace(localProfile, "local-testcontainers", "local-docker-services", 1) + dimensions,
		"hosted-vcs-providers":  "runTriggerCadence: weekly-if-changed\ntarget: process\nprovisionedTestInfrastructure: hosted-vcs-providers\ngherkinFeaturePath: features\n" + dimensions,
		"go-packages":           "runTriggerCadence: pull-request\nruns: go-packages\nprovisionedTestInfrastructure: local-testcontainers\n" + dimensions,
	} {
		err := parse("local-machine/"+name+".yaml", data)
		if !errors.Is(err, capabilityprofile.ErrInvalidDefinition) || !strings.Contains(err.Error(), "local-machine/"+name) ||
			!strings.Contains(err.Error(), "dimensions belong to") {
			t.Errorf("%s: %v; want dimensions refused off the managed cloud platform", name, err)
		}
	}
	bootstrapped := "runTriggerCadence: weekly-if-changed\nprovisionedTestInfrastructure: bootstrapped-cloud-resources\n" +
		"packages: [{path: ./internal/x}]\nidentities: [{name: ci}]\n" + dimensions
	if err := parse("aws/object-storage-drivers.yaml", bootstrapped); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) ||
		!strings.Contains(err.Error(), "dimensions belong to") {
		t.Errorf("bootstrapped-cloud-resources: %v; want dimensions refused", err)
	}
	for name, extra := range map[string]string{
		"unknown dimension": "dimensions:\n  region: [eu]\n",
		"no values":         "dimensions:\n  worker-pool-cloud: []\n",
		"repeated value":    "dimensions:\n  worker-pool-cloud: [aws, aws]\n",
		"malformed value":   "dimensions:\n  worker-pool-cloud: [AWS]\n",
		"an exclusion list": dimensions + "exclusions: [{worker-pool-cloud: aws}]\n",
	} {
		if err := parse("aws/cross-cloud-workers.yaml", cloudProfile+extra); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) ||
			!strings.Contains(err.Error(), "aws/cross-cloud-workers") {
			t.Errorf("%s: %v; want a refusal naming the file", name, err)
		}
	}
}

// Each cloud hosting environment's cloud-credential-federation file
// declares the three dimensions with all three values each, so all 27
// combinations are in scope, and a narrowing keeps only the combinations
// of the values it names.
func TestUnitTheFederationProfileDeclaresAllTwentySevenCombinations(t *testing.T) {
	want := map[string][]string{
		capabilityprofile.DimensionCredentialIssuingPath: capabilityprofile.CredentialIssuingPaths,
		capabilityprofile.DimensionWorkerPoolCloud:       capabilityprofile.WorkerPoolClouds,
		capabilityprofile.DimensionRunDeploysIntoCloud:   capabilityprofile.WorkerPoolClouds,
	}
	for _, cloud := range capabilityprofile.WorkerPoolClouds {
		d, err := catalog(t).ByID(cloud + "/cloud-credential-federation")
		if err != nil {
			t.Fatal(err)
		}
		if len(d.Dimensions) != len(want) {
			t.Errorf("%s: dimensions %v; want %v", d.ID(), d.Dimensions, want)
		}
		for name, values := range want {
			if !slices.Equal(d.Dimensions[name], values) {
				t.Errorf("%s: dimension %s = %v; want %v", d.ID(), name, d.Dimensions[name], values)
			}
		}
		if d.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureManagedCloudPlatform || d.GherkinPlacement != "" ||
			d.GherkinTagExpression != "@cloud-credential-federation and @target:deployed" ||
			d.GherkinFeaturePath != "features/cloud/cloud_credential_federation.feature" {
			t.Errorf("%s: %+v; want the federation feature file on the managed cloud platform", d.ID(), d)
		}
		all := d.Combinations(nil)
		seen := map[string]bool{}
		for _, c := range all {
			seen[c.String()] = true
		}
		if len(all) != 27 || len(seen) != 27 {
			t.Errorf("%s: %d combinations, %d distinct; want 27", d.ID(), len(all), len(seen))
		}
		if first := all[0].String(); first != "credential-issuing-path=infraweave-issued-oidc-token,worker-pool-cloud=aws,run-deploys-into-cloud=aws" {
			t.Errorf("%s: first combination %s; want the file's first values", d.ID(), first)
		}
		narrowed := d.Combinations(map[string][]string{
			capabilityprofile.DimensionCredentialIssuingPath: {capabilityprofile.CredentialIssuingPathWorkerAssumed},
			capabilityprofile.DimensionRunDeploysIntoCloud:   {"azure", "gcp"},
		})
		if len(narrowed) != 6 {
			t.Errorf("%s: narrowed to %d combinations; want 6", d.ID(), len(narrowed))
		}
		for _, c := range narrowed {
			if c[capabilityprofile.DimensionCredentialIssuingPath] != capabilityprofile.CredentialIssuingPathWorkerAssumed ||
				c[capabilityprofile.DimensionRunDeploysIntoCloud] == "aws" {
				t.Errorf("%s: narrowed combination %s outside the narrowing", d.ID(), c)
			}
		}
	}
	if got := (capabilityprofile.Definition{}).Combinations(nil); got != nil {
		t.Errorf("a definition without dimensions has combinations %v", got)
	}
}

// The live chat runs are declared by one file: each night something they
// cover changed, against a server the runner starts, for the scenarios
// tagged with the profile's own name and no others.
func TestUnitChatServiceIntegrationRunsNightlyOnTheHostedChatServices(t *testing.T) {
	c := catalog(t)
	d, err := c.Definition(capabilityprofile.HostingEnvironmentLocalMachine, "chat-service-integration")
	if err != nil {
		t.Fatal(err)
	}
	if d.RunTriggerCadence != capabilityprofile.CadenceNightlyIfChanged || d.Target != capabilityprofile.TargetProcess ||
		d.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureHostedChatServices || d.GherkinPlacement != d.Name ||
		d.ProvisionedTestInfrastructure.RunnerLocal() {
		t.Errorf("chat-service-integration = %+v", d)
	}
	for tags, want := range map[string]string{
		"@chat-service-integration @chat-service:slack": "chat-service-integration",
		"@postgres @chat-service:slack":                 "core",
	} {
		if got, err := c.Placement().Place(strings.Fields(tags)); err != nil || got != want {
			t.Errorf("Place(%s) = %q, %v; want %q", tags, got, err, want)
		}
	}
	if slices.Contains(ids(c.Definitions()), "aws/chat-service-integration") {
		t.Error("a cloud hosting environment runs the chat services")
	}
}

// The weekly stress run and the nightly release index run are declared by
// the capability profile files they cover, and the next-PostgreSQL run's
// change check has the store packages and the next major's image to read.
func TestUnitScheduledRunsAreDeclaredByTheFilesTheyCover(t *testing.T) {
	c := catalog(t)
	features, err := c.Definition("local-machine", "product-feature-acceptance")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{
		"terraform-plans",
		"terraform-vcs",
		"terraform",
		"run-credentials",
		"runs",
	}; features.Stress == nil ||
		!slices.Equal(features.Stress.ParallelJobPartitions, want) {
		t.Errorf("stress is %+v; want the parallel job partitions %q", features.Stress, want)
	}
	packages, err := c.Definition("local-machine", "go-acceptance-packages")
	if err != nil {
		t.Fatal(err)
	}
	if want := (capabilityprofile.VendorsUpstream{Package: "./internal/vendors/adapters/index", Test: "TestAccVendorsUpstream"}); packages.VendorsUpstream == nil ||
		*packages.VendorsUpstream != want {
		t.Errorf("vendorsUpstream is %+v; want %+v", packages.VendorsUpstream, want)
	}
	next := packages.PostgresNext
	if next == nil || !slices.Equal(next.Packages, []string{"./internal/.../postgres", "./internal/platform/sql/...", "./internal/platform/queue/..."}) ||
		!slices.Equal(next.Paths, []string{"test/deps/images.go"}) {
		t.Errorf("postgresNext is %+v; want the store packages and the next major's image", next)
	}
}

// A scheduled run's key is refused on a capability profile the run cannot
// run, and for a partition, package, path or test it could not find.
func TestUnitScheduledRunsRefuseWhatTheyCannotRun(t *testing.T) {
	disk := onDisk(t)
	parse := func(file, data string) error {
		fsys := fstest.MapFS{capabilityprofile.PlacementFile: disk[capabilityprofile.PlacementFile], file: {Data: []byte(data)}}
		_, err := capabilityprofile.Parse(fsys)
		return err
	}
	placed := localProfile + "gherkinPlacement: parallel-job-partitions\n"
	packages := "runTriggerCadence: pull-request\nruns: go-packages\nprovisionedTestInfrastructure: local-testcontainers\n"
	docker := "runTriggerCadence: pull-request\ntarget: process\nprovisionedTestInfrastructure: local-docker-services\ngherkinFeaturePath: features\n"
	upstream := "vendorsUpstream:\n  package: ./internal/vendors\n  test: TestAccVendors\n"
	for name, data := range map[string]string{
		"stress":           placed + "stress:\n  parallelJobPartitions: [core, runs]\n",
		"vendors-upstream": packages + upstream,
		"next-inputs":      packages + "postgresNext:\n  packages: [./internal/.../postgres]\n  paths: [test/deps/images.go, test/deps/]\n",
	} {
		if err := parse("local-machine/"+name+".yaml", data); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, c := range map[string]struct{ data, key string }{
		"stress-unknown-partition": {placed + "stress:\n  parallelJobPartitions: [core, nightly]\n", "stress.parallelJobPartitions"},
		"stress-partition-twice":   {placed + "stress:\n  parallelJobPartitions: [core, core]\n", "stress.parallelJobPartitions"},
		"stress-no-partition":      {placed + "stress: {}\n", "stress.parallelJobPartitions"},
		"stress-of-packages":       {packages + "stress:\n  parallelJobPartitions: [core]\n", "stress.parallelJobPartitions"},
		"stress-on-docker":         {docker + "stress:\n  parallelJobPartitions: [core]\n", "stress"},
		"vendors-of-features":      {placed + upstream, "vendorsUpstream"},
		"vendors-no-package":       {packages + "vendorsUpstream:\n  test: TestAccVendors\n", "vendorsUpstream.package"},
		"vendors-pattern":          {packages + "vendorsUpstream:\n  package: ./internal/...\n  test: TestAccVendors\n", "vendorsUpstream.package"},
		"vendors-no-test":          {packages + "vendorsUpstream:\n  package: ./internal/vendors\n", "vendorsUpstream.test"},
		"vendors-unit-test":        {packages + "vendorsUpstream:\n  package: ./internal/vendors\n  test: TestUnitVendors\n", "vendorsUpstream.test"},
		"next-package-absolute":    {packages + "postgresNext:\n  packages: [example.org/pg]\n", "postgresNext.packages"},
		"next-package-escapes":     {packages + "postgresNext:\n  packages: [./../pg]\n", "postgresNext.packages"},
		"next-path-absolute":       {packages + "postgresNext:\n  paths: [/etc/images.go]\n", "postgresNext.paths"},
		"next-path-malformed":      {packages + "postgresNext:\n  paths: ['test/[']\n", "postgresNext.paths"},
	} {
		if err := parse("local-machine/"+name+".yaml", c.data); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) || !strings.Contains(err.Error(), c.key) {
			t.Errorf("%s: %v; want a refusal naming %s", name, err, c.key)
		}
	}
}

// A scheduled run covers what the files that declare it name, and those
// files themselves, so a declaration that grows reruns it.
func TestUnitScheduledRunCoversWhatItsFilesDeclare(t *testing.T) {
	const files = "test/lab/hosting-environments/local-machine/product-feature-acceptance.yaml"
	const packages = "test/lab/hosting-environments/local-machine/go-acceptance-packages.yaml"
	for name, want := range map[string]capabilityprofile.ScheduledRun{
		"stress": {
			Paths:                 []string{files},
			ParallelJobPartitions: []string{"terraform-plans", "terraform-vcs", "terraform", "run-credentials", "runs"},
		},
		"vendors-upstream": {Packages: []string{"./internal/vendors/adapters/index"}, Paths: []string{packages}},
		"postgres-next": {
			Packages: []string{"./internal/.../postgres", "./internal/platform/sql/...", "./internal/platform/queue/..."},
			Paths:    []string{"test/deps/images.go", packages, files},
		},
	} {
		if got, err := catalog(t).ScheduledRun(name); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %+v, %v; want %+v", name, got, err, want)
		}
	}
	if _, err := catalog(t).ScheduledRun("soak"); !errors.Is(err, capabilityprofile.ErrUnknownScheduledRun) || !strings.Contains(err.Error(), "stress") {
		t.Errorf("an unknown run: %v; want a refusal that names the known ones", err)
	}
}
