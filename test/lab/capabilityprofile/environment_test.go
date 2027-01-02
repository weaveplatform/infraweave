package capabilityprofile_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// environmentFixture is a valid environment.yaml whose deployment runs
// cross-cloud-workers alone; each root is one line, so a variant edits
// one.
const environmentFixture = `managedCloudPlatform:
  roots:
    - {role: runner-services, path: test/terraform/local-docker-services}
    - {role: hosting-deployment, path: test/terraform/cloud/aws}
    - {role: run-sources, path: test/terraform/hosted-vcs-providers/github-run-sources}
    - {role: worker-cluster, workerPoolCloud: aws, path: test/terraform/cloud/workers/aws/cluster}
    - {role: worker-pool-deployment, workerPoolCloud: aws, path: test/terraform/cloud/workers/aws/deployment}
    - {role: worker-cluster, workerPoolCloud: azure, path: test/terraform/cloud/workers/azure/cluster}
    - {role: worker-pool-deployment, workerPoolCloud: azure, path: test/terraform/cloud/workers/azure/deployment}
    - {role: worker-cluster, workerPoolCloud: gcp, path: test/terraform/cloud/workers/gcp/cluster}
    - {role: worker-pool-deployment, workerPoolCloud: gcp, path: test/terraform/cloud/workers/gcp/deployment}
  workerPoolClouds: [aws, azure, gcp]
  bounds:
    parallelism: 3
    ttlMinutes: 300
    vcpus: 16
    poolCapacity: 4
    provisionSeconds: 3600
    readinessSeconds: 1200
    cleanupSeconds: 1800
  capabilityProfiles: [cross-cloud-workers]
  prerequisites:
    - name: github-app
`

// approvedBounds are what a reviewer approved for each cloud hosting
// environment's billable provisioning.
var approvedBounds = capabilityprofile.Bounds{
	Parallelism: 3, TTLMinutes: 300, VCPUs: 16, PoolCapacity: 4,
	ProvisionSeconds: 3600, ReadinessSeconds: 1200, CleanupSeconds: 3000,
}

// cloudFS is a catalogue whose aws directory holds env as its
// environment.yaml and profiles by name.
func cloudFS(t *testing.T, env string, profiles map[string]string) fstest.MapFS {
	t.Helper()
	fsys := fstest.MapFS{
		capabilityprofile.PlacementFile:            onDisk(t)[capabilityprofile.PlacementFile],
		"aws/" + capabilityprofile.EnvironmentFile: {Data: []byte(env)},
	}
	for name, data := range profiles {
		fsys["aws/"+name+".yaml"] = &fstest.MapFile{Data: []byte(data)}
	}
	return fsys
}

// untagged is a managed cloud platform profile placed in no tag group.
var untagged = strings.Replace(cloudProfile, "gherkinPlacement: cross-cloud-workers\n", "", 1)

// The three committed environments load, the embedded ones are the
// checkout's, each root lies where its role belongs and is a Terraform
// root with its lock file, and only cloud hosting environments have one.
func TestUnitEnvironmentsDescribeTheManagedCloudPlatform(t *testing.T) {
	disk, err := capabilityprofile.Parse(onDisk(t))
	if err != nil {
		t.Fatal(err)
	}
	tree := repofiles.FS(t, ".")
	for _, cloud := range capabilityprofile.WorkerPoolClouds {
		e, err := catalog(t).Environment(cloud)
		if err != nil || e.ManagedCloudPlatform == nil {
			t.Fatalf("Environment(%s) = %+v, %v; want its managed cloud platform", cloud, e, err)
		}
		if d, err := disk.Environment(cloud); err != nil || d.Digest != e.Digest || e.Name != cloud {
			t.Errorf("the embedded %s/%s differs from %s: %+v, %v", cloud, capabilityprofile.EnvironmentFile, root, d, err)
		}
		m := e.ManagedCloudPlatform
		if hosting, ok := m.Root(capabilityprofile.RootHostingDeployment, ""); !ok || hosting.Path != "test/terraform/cloud/"+cloud {
			t.Errorf("%s: hosting-deployment root %+v, %v; want test/terraform/cloud/%s", cloud, hosting, ok, cloud)
		}
		if services, ok := m.Root(capabilityprofile.RootRunnerServices, ""); !ok || services.Path != "test/terraform/local-docker-services" {
			t.Errorf("%s: runner-services root %+v, %v", cloud, services, ok)
		}
		if sources, ok := m.Root(capabilityprofile.RootRunSources, ""); !ok || sources.Path != "test/terraform/hosted-vcs-providers/github-run-sources" {
			t.Errorf("%s: run-sources root %+v, %v", cloud, sources, ok)
		}
		for _, pool := range capabilityprofile.WorkerPoolClouds {
			for role, dir := range map[capabilityprofile.RootRole]string{
				capabilityprofile.RootWorkerCluster: "cluster", capabilityprofile.RootWorkerPoolDeployment: "deployment",
			} {
				want := path.Join("test/terraform/cloud/workers", pool, dir)
				if r, ok := m.Root(role, pool); !ok || r.Path != want {
					t.Errorf("%s: %s root of %s = %+v, %v; want %s", cloud, role, pool, r, ok, want)
				}
			}
		}
		for _, into := range capabilityprofile.WorkerPoolClouds {
			want := "test/terraform/cloud/credential-federation/" + into
			if r, ok := m.Root(capabilityprofile.RootCredentialFederation, into); !ok || r.Path != want || r.Cloud() != into {
				t.Errorf("%s: credential-federation root of %s = %+v, %v; want %s", cloud, into, r, ok, want)
			}
		}
		for _, vcs := range []string{"github", "gitlab", "bitbucket-cloud", "azure-devops"} {
			want := "test/terraform/hosted-vcs-providers/" + vcs
			if r, ok := m.Root(capabilityprofile.RootVersionControlProvider, vcs); !ok || r.Path != want || r.Cloud() != vcs {
				t.Errorf("%s: version-control-provider root of %s = %+v, %v; want %s", cloud, vcs, r, ok, want)
			}
		}
		if _, ok := m.Root(capabilityprofile.RootWorkerCluster, "other"); ok {
			t.Errorf("%s: a worker-cluster root of an unlisted cloud", cloud)
		}
		for _, r := range m.Roots {
			for _, file := range []string{"versions.tf", ".terraform.lock.hcl"} {
				raw, err := fs.ReadFile(tree, path.Join(r.Path, file))
				if err != nil {
					t.Errorf("%s: root %s: %v", cloud, r.Path, err)
					continue
				}
				if file == "versions.tf" && !strings.Contains(string(raw), "terraform {") {
					t.Errorf("%s: root %s: %s declares no terraform block", cloud, r.Path, file)
				}
			}
		}
	}
	if _, err := catalog(t).Environment(capabilityprofile.HostingEnvironmentLocalMachine); !errors.Is(err, capabilityprofile.ErrUnknownEnvironment) {
		t.Errorf("Environment(local-machine): %v; want ErrUnknownEnvironment", err)
	}
}

// Each committed environment's bounds and worker pool clouds are exactly
// what a reviewer approved, so changing them is an edit of the file and
// of this test together.
func TestUnitCloudHostingEnvironmentsKeepTheApprovedBounds(t *testing.T) {
	for _, cloud := range capabilityprofile.WorkerPoolClouds {
		e, err := catalog(t).Environment(cloud)
		if err != nil || e.ManagedCloudPlatform == nil {
			t.Fatalf("Environment(%s) = %+v, %v", cloud, e, err)
		}
		if got := e.ManagedCloudPlatform.Bounds; got != approvedBounds {
			t.Errorf("%s: bounds %+v; want the approved %+v", cloud, got, approvedBounds)
		}
		if got := e.ManagedCloudPlatform.WorkerPoolClouds; !slices.Equal(got, []string{"aws", "azure", "gcp"}) {
			t.Errorf("%s: worker pool clouds %v; want aws, azure, gcp", cloud, got)
		}
		all := []string{
			capabilityprofile.PrerequisiteGitHubApp, capabilityprofile.PrerequisiteServerCloudTrust, capabilityprofile.PrerequisiteLauncherCloudIdentity,
			capabilityprofile.PrerequisiteGitLabToken,
		}
		if got := e.ManagedCloudPlatform.Required(nil); !slices.Equal(got, all) {
			t.Errorf("%s: prerequisites %v; want %v", cloud, got, all)
		}
		for _, selected := range []string{"cross-cloud-workers", "deployed-server-journeys"} {
			if got := e.ManagedCloudPlatform.Required([]string{selected}); !slices.Equal(got, all[:1]) {
				t.Errorf("%s: %s requires %v; want github-app alone", cloud, selected, got)
			}
		}
		if got := e.ManagedCloudPlatform.Required([]string{"cloud-credential-federation"}); !slices.Equal(got, all[:3]) {
			t.Errorf("%s: cloud-credential-federation requires %v; want %v", cloud, got, all[:3])
		}
	}
}

// Each cloud hosting environment checks the gitlab.com group and its token
// before a run that selects vcs-provider-integration provisions anything,
// and a run that does not select it needs neither.
func TestUnitEveryCloudEnvironmentRequiresTheGitLabTokenOnlyForVersionControlProviderIntegration(t *testing.T) {
	for _, cloud := range capabilityprofile.WorkerPoolClouds {
		e, err := catalog(t).Environment(cloud)
		if err != nil || e.ManagedCloudPlatform == nil {
			t.Fatalf("Environment(%s) = %+v, %v", cloud, e, err)
		}
		m := e.ManagedCloudPlatform
		for _, selected := range m.CapabilityProfiles {
			want := selected == "vcs-provider-integration"
			if got := slices.Contains(m.Required([]string{selected}), capabilityprofile.PrerequisiteGitLabToken); got != want {
				t.Errorf("%s: %s requires gitlab-token = %t; want %t", cloud, selected, got, want)
			}
		}
		if !slices.Contains(m.Required(nil), capabilityprofile.PrerequisiteGitLabToken) {
			t.Errorf("%s: a whole run does not require gitlab-token", cloud)
		}
		if r, ok := m.Root(capabilityprofile.RootVersionControlProvider, "gitlab"); !ok || r.Path != "test/terraform/hosted-vcs-providers/gitlab" {
			t.Errorf("%s: the gitlab root %+v, %t", cloud, r, ok)
		}
		d, err := catalog(t).ByID(cloud + "/vcs-provider-integration")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := d.Dimensions[capabilityprofile.DimensionVersionControlProvider], []string{"github", "gitlab", "bitbucket-cloud", "azure-devops"}; !slices.Equal(got, want) {
			t.Errorf("%s: version control providers %v; want %v", d.ID(), got, want)
		}
	}
}

// An environment.yaml that breaks its schema is refused, naming the file
// and the key.
func TestUnitEnvironmentRefusesInvalidFiles(t *testing.T) {
	profiles := map[string]string{"cross-cloud-workers": cloudProfile}
	if _, err := capabilityprofile.Parse(cloudFS(t, environmentFixture, profiles)); err != nil {
		t.Fatalf("the valid fixture: %v", err)
	}
	line := func(pool, role string) string {
		return "    - {role: " + role + ", workerPoolCloud: " + pool + ", path: test/terraform/cloud/workers/" + pool + "/" +
			map[string]string{"worker-cluster": "cluster", "worker-pool-deployment": "deployment"}[role] + "}\n"
	}
	awsCluster, awsDeployment := line("aws", "worker-cluster"), line("aws", "worker-pool-deployment")
	gcpDeployment := line("gcp", "worker-pool-deployment")
	const services = "    - {role: runner-services, path: test/terraform/local-docker-services}\n"
	const hosting = "    - {role: hosting-deployment, path: test/terraform/cloud/aws}\n"
	const sources = "    - {role: run-sources, path: test/terraform/hosted-vcs-providers/github-run-sources}\n"
	federation := func(cloud string) string {
		return "    - {role: credential-federation, runDeploysIntoCloud: " + cloud + ", path: test/terraform/cloud/credential-federation/" + cloud + "}\n"
	}
	provider := func(name, dir string) string {
		return "    - {role: version-control-provider, versionControlProvider: " + name + ", path: test/terraform/hosted-vcs-providers/" + dir + "}\n"
	}
	edit := func(old, replacement string) string {
		if !strings.Contains(environmentFixture, old) {
			t.Fatalf("the fixture lacks %q", old)
		}
		return strings.Replace(environmentFixture, old, replacement, 1)
	}
	type invalid struct {
		data     string
		profiles map[string]string
		key      string
	}
	for name, tc := range map[string]invalid{
		"unknown-key":               {data: edit("  workerPoolClouds:", "  region: eu-west-1\n  workerPoolClouds:"), key: "region"},
		"host-key":                  {data: environmentFixture + "hostCloud: gcp\n", key: "hostCloud"},
		"old-key":                   {data: edit("workerPoolClouds:", "clouds:"), key: "clouds"},
		"unknown-bound":             {data: edit("    vcpus: 16\n", "    vcpus: 16\n    gpus: 1\n"), key: "gpus"},
		"missing-bound":             {data: edit("    ttlMinutes: 300\n", ""), key: "managedCloudPlatform.bounds.ttlMinutes"},
		"bound-out-of-range":        {data: edit("vcpus: 16", "vcpus: 1000"), key: "managedCloudPlatform.bounds.vcpus"},
		"parallelism":               {data: edit("parallelism: 3", "parallelism: 4"), key: "managedCloudPlatform.bounds.parallelism"},
		"boolean-bound":             {data: edit("parallelism: 3", "parallelism: true"), key: "!!bool"},
		"missing-root-role":         {data: edit(services, "    - {path: test/terraform/local-docker-services}\n"), key: "managedCloudPlatform.roots[0].role"},
		"unknown-root-role":         {data: edit(services, "    - {role: services, path: test/terraform/local-docker-services}\n"), key: "managedCloudPlatform.roots[0].role"},
		"missing-root":              {data: edit(hosting, ""), key: "managedCloudPlatform.roots[1]"},
		"missing-last-root":         {data: edit(gcpDeployment, ""), key: "managedCloudPlatform.roots: "},
		"repeated-root":             {data: edit(gcpDeployment, gcpDeployment+"    - {role: worker-cluster, workerPoolCloud: aws, path: test/terraform/other}\n"), key: "managedCloudPlatform.roots[9]"},
		"repeated-path":             {data: edit(hosting, hosting+"    - {role: hosting-deployment, path: test/terraform/cloud/aws}\n"), key: "managedCloudPlatform.roots[2].path"},
		"cluster-after-deployment":  {data: edit(awsCluster+awsDeployment, awsDeployment+awsCluster), key: "managedCloudPlatform.roots[3]"},
		"hosting-before-services":   {data: edit(services+hosting, hosting+services), key: "managedCloudPlatform.roots[0]"},
		"deployment-unlisted-cloud": {data: edit(gcpDeployment, strings.Replace(gcpDeployment, "workerPoolCloud: gcp", "workerPoolCloud: other", 1)), key: "managedCloudPlatform.roots[8].workerPoolCloud"},
		"cluster-without-cloud":     {data: edit(awsCluster, "    - {role: worker-cluster, path: test/terraform/cloud/workers/aws/cluster}\n"), key: "managedCloudPlatform.roots[3].workerPoolCloud"},
		"credential-federation root without a cloud":         {data: edit(gcpDeployment, gcpDeployment+"    - {role: credential-federation, path: test/terraform/cloud/credential-federation/aws}\n"), key: "managedCloudPlatform.roots[9].runDeploysIntoCloud"},
		"credential-federation root of an unknown cloud":     {data: edit(gcpDeployment, gcpDeployment+federation("other")), key: "managedCloudPlatform.roots[9].runDeploysIntoCloud"},
		"two for one cloud":                                  {data: edit(gcpDeployment, gcpDeployment+federation("aws")+"    - {role: credential-federation, runDeploysIntoCloud: aws, path: test/terraform/other}\n"), key: "managedCloudPlatform.roots[10]: "},
		"runDeploysIntoCloud on a hosting root":              {data: edit(hosting, "    - {role: hosting-deployment, runDeploysIntoCloud: aws, path: test/terraform/cloud/aws}\n"), key: "managedCloudPlatform.roots[1].runDeploysIntoCloud"},
		"version-control-provider root without a provider":   {data: edit(gcpDeployment, gcpDeployment+"    - {role: version-control-provider, path: test/terraform/hosted-vcs-providers/github}\n"), key: "managedCloudPlatform.roots[9].versionControlProvider"},
		"version-control-provider root of no tag suffix":     {data: edit(gcpDeployment, gcpDeployment+provider("GitHub", "github")), key: "managedCloudPlatform.roots[9].versionControlProvider"},
		"a provider named twice":                             {data: edit(gcpDeployment, gcpDeployment+provider("github", "github")+provider("github", "other")), key: "managedCloudPlatform.roots[10]: "},
		"versionControlProvider on a hosting root":           {data: edit(hosting, "    - {role: hosting-deployment, versionControlProvider: github, path: test/terraform/cloud/aws}\n"), key: "managedCloudPlatform.roots[1].versionControlProvider"},
		"versionControlProvider on a federation root":        {data: edit(gcpDeployment, gcpDeployment+"    - {role: credential-federation, runDeploysIntoCloud: aws, versionControlProvider: github, path: test/terraform/cloud/credential-federation/aws}\n"), key: "managedCloudPlatform.roots[9].versionControlProvider"},
		"version-control-provider root before worker roots":  {data: edit(awsCluster, provider("github", "github")+awsCluster), key: "managedCloudPlatform.roots[3]: "},
		"credential-federation root before the worker roots": {data: edit(awsCluster, federation("aws")+awsCluster), key: "managedCloudPlatform.roots[3]: "},
		"worker root after a credential-federation root":     {data: edit(gcpDeployment, federation("aws")+gcpDeployment), key: "managedCloudPlatform.roots[8]: "},
		"two-run-sources-roots":                              {data: edit(sources, sources+"    - {role: run-sources, path: test/terraform/other}\n"), key: "managedCloudPlatform.roots[3]"},
		"run-sources-before-hosting":                         {data: edit(hosting+sources, sources+hosting), key: "managedCloudPlatform.roots[1]"},
		"missing-run-sources":                                {data: edit(sources, ""), key: "managedCloudPlatform.roots[2]"},
		"run-sources-with-cloud":                             {data: edit(sources, "    - {role: run-sources, workerPoolCloud: aws, path: test/terraform/hosted-vcs-providers/github-run-sources}\n"), key: "managedCloudPlatform.roots[2].workerPoolCloud"},
		"hosting-with-cloud":                                 {data: edit(hosting, "    - {role: hosting-deployment, workerPoolCloud: aws, path: test/terraform/cloud/aws}\n"), key: "managedCloudPlatform.roots[1].workerPoolCloud"},
		"reordered-clouds":                                   {data: edit("[aws, azure, gcp]", "[azure, aws, gcp]"), key: "managedCloudPlatform.workerPoolClouds"},
		"missing-cloud":                                      {data: edit("[aws, azure, gcp]", "[aws, azure]"), key: "managedCloudPlatform.workerPoolClouds"},
		"own-cloud-only":                                     {data: edit("[aws, azure, gcp]", "[aws]"), key: "managedCloudPlatform.workerPoolClouds"},
		"path-leaves-repository":                             {data: edit("path: test/terraform/cloud/aws}", "path: ../infraweave/test/terraform/cloud/aws}"), key: "managedCloudPlatform.roots[1].path"},
		"path-unclean":                                       {data: edit("path: test/terraform/cloud/aws}", "path: test/terraform/cloud/../cloud/aws}"), key: "managedCloudPlatform.roots[1].path"},
		"path-absolute":                                      {data: edit("path: test/terraform/cloud/aws}", "path: /test/terraform/cloud/aws}"), key: "managedCloudPlatform.roots[1].path"},
		"path-backslash":                                     {data: edit("path: test/terraform/cloud/aws}", `path: test\terraform\cloud\aws}`), key: "managedCloudPlatform.roots[1].path"},
		"unlisted-profile-file":                              {data: environmentFixture, profiles: map[string]string{"other": untagged}, key: "managedCloudPlatform.capabilityProfiles: "},
		"listed-profile-no-file":                             {data: edit("[cross-cloud-workers]", "[cross-cloud-workers, other]"), key: "managedCloudPlatform.capabilityProfiles[1]"},
		"listed-profile-not-managed":                         {data: edit("[cross-cloud-workers]", "[cross-cloud-workers, other]"), profiles: map[string]string{"other": localProfile}, key: "aws/other"},
		"repeated-profile":                                   {data: edit("[cross-cloud-workers]", "[cross-cloud-workers, cross-cloud-workers]"), key: "managedCloudPlatform.capabilityProfiles[1]"},
		"no-profiles":                                        {data: edit("[cross-cloud-workers]", "[]"), key: "managedCloudPlatform.capabilityProfiles"},
		"unknown-prerequisite":                               {data: environmentFixture + "    - name: slack-token\n", key: "managedCloudPlatform.prerequisites[1].name"},
		"repeated-prerequisite":                              {data: environmentFixture + "    - name: github-app\n", key: "managedCloudPlatform.prerequisites[1].name"},
		"repeated-server-trust":                              {data: environmentFixture + "    - name: server-cloud-trust\n    - name: server-cloud-trust\n", key: "managedCloudPlatform.prerequisites[2].name"},
		"repeated-launcher-identity":                         {data: environmentFixture + "    - name: launcher-cloud-identity\n    - name: launcher-cloud-identity\n", key: "managedCloudPlatform.prerequisites[2].name"},
		"missing-github-app":                                 {data: edit("name: github-app", "name: gitlab-token"), key: "managedCloudPlatform.prerequisites: "},
		"github-app-limited":                                 {data: environmentFixture + "      capabilityProfiles: [cross-cloud-workers]\n", key: "managedCloudPlatform.prerequisites[0].capabilityProfiles"},
		"prerequisite-unlisted":                              {data: environmentFixture + "    - name: gitlab-token\n      capabilityProfiles: [other]\n", key: "managedCloudPlatform.prerequisites[1].capabilityProfiles[0]"},
		"prerequisite-profile-twice":                         {data: environmentFixture + "    - name: gitlab-token\n      capabilityProfiles: [cross-cloud-workers, cross-cloud-workers]\n", key: "managedCloudPlatform.prerequisites[1].capabilityProfiles[1]"},
		"no-managed-cloud-platform":                          {data: "{}\n", key: "aws/cross-cloud-workers"},
		"two-documents":                                      {data: environmentFixture + "---\nmanagedCloudPlatform: {}\n", key: "more than one document"},
		"empty":                                              {data: "", key: "empty"},
	} {
		if tc.profiles == nil {
			tc.profiles = map[string]string{}
		}
		tc.profiles["cross-cloud-workers"] = cloudProfile
		_, err := capabilityprofile.Parse(cloudFS(t, tc.data, tc.profiles))
		if !errors.Is(err, capabilityprofile.ErrInvalidDefinition) || !strings.Contains(err.Error(), "aws/") ||
			!strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: %v; want a refusal naming the file and %q", name, err, tc.key)
		}
	}
	trailing := edit(gcpDeployment, gcpDeployment+federation("aws")+provider("github", "github")+federation("gcp")+provider("azure-devops", "azure-devops"))
	if _, err := capabilityprofile.Parse(cloudFS(t, trailing, map[string]string{"cross-cloud-workers": cloudProfile})); err != nil {
		t.Errorf("credential-federation and version-control-provider roots after the worker roots: %v; want them admitted", err)
	}
	for _, name := range []string{capabilityprofile.PrerequisiteServerCloudTrust, capabilityprofile.PrerequisiteLauncherCloudIdentity} {
		admitted := environmentFixture + "    - name: " + name + "\n      capabilityProfiles: [cross-cloud-workers]\n"
		if _, err := capabilityprofile.Parse(cloudFS(t, admitted, map[string]string{"cross-cloud-workers": cloudProfile})); err != nil {
			t.Errorf("%s: %v; want it admitted", name, err)
		}
	}
	for name, fsys := range map[string]fstest.MapFS{
		"local-machine": {
			capabilityprofile.PlacementFile:                      onDisk(t)[capabilityprofile.PlacementFile],
			"local-machine/" + capabilityprofile.EnvironmentFile: {Data: []byte(environmentFixture)},
		},
		"no-environment": {
			capabilityprofile.PlacementFile: onDisk(t)[capabilityprofile.PlacementFile],
			"aws/cross-cloud-workers.yaml":  {Data: []byte(cloudProfile)},
		},
	} {
		if _, err := capabilityprofile.Parse(fsys); !errors.Is(err, capabilityprofile.ErrInvalidDefinition) ||
			!strings.Contains(err.Error(), capabilityprofile.EnvironmentFile) {
			t.Errorf("%s: %v; want a refusal naming %s", name, err, capabilityprofile.EnvironmentFile)
		}
	}
}

// A run needs each prerequisite that applies to every run or to one of the
// capability profiles it selects; a run that selects none runs every
// listed profile and needs them all.
func TestUnitRequiredPrerequisitesFollowTheSelection(t *testing.T) {
	m := capabilityprofile.ManagedCloudPlatform{
		CapabilityProfiles: []string{"cross-cloud-workers", "vcs-provider-integration"},
		Prerequisites: []capabilityprofile.Prerequisite{
			{Name: capabilityprofile.PrerequisiteGitHubApp},
			{Name: capabilityprofile.PrerequisiteGitLabToken, CapabilityProfiles: []string{"vcs-provider-integration"}},
		},
	}
	both := []string{capabilityprofile.PrerequisiteGitHubApp, capabilityprofile.PrerequisiteGitLabToken}
	for _, tc := range []struct {
		selected []string
		want     []string
	}{
		{nil, both},
		{[]string{"cross-cloud-workers"}, []string{capabilityprofile.PrerequisiteGitHubApp}},
		{[]string{"vcs-provider-integration"}, both},
		{[]string{"cross-cloud-workers", "vcs-provider-integration"}, both},
	} {
		if got := m.Required(tc.selected); !slices.Equal(got, tc.want) {
			t.Errorf("Required(%v) = %v; want %v", tc.selected, got, tc.want)
		}
	}
	if got := (capabilityprofile.ManagedCloudPlatform{}).Required(nil); len(got) != 0 {
		t.Errorf("no prerequisites: Required = %v", got)
	}
}

// A managed cloud platform profile names no roots, worker pool clouds or
// bounds: they are its environment's.
func TestUnitManagedCloudProfileRefusesRootsCloudsAndBounds(t *testing.T) {
	for key, extra := range map[string]string{
		"terraformRoots":   "terraformRoots: [test/terraform/cloud/aws]\n",
		"workerPoolClouds": "workerPoolClouds: [aws, azure, gcp]\n",
		"bounds":           "bounds: {parallelism: 3, ttlMinutes: 300, vcpus: 16, poolCapacity: 4, provisionSeconds: 3600, readinessSeconds: 1200, cleanupSeconds: 1800}\n",
	} {
		_, err := capabilityprofile.Parse(cloudFS(t, environmentFixture, map[string]string{"cross-cloud-workers": cloudProfile + extra}))
		if !errors.Is(err, capabilityprofile.ErrInvalidDefinition) || !strings.Contains(err.Error(), "aws/cross-cloud-workers") ||
			!strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), capabilityprofile.EnvironmentFile) {
			t.Errorf("%s: %v; want a refusal naming the file, the key and %s", key, err, capabilityprofile.EnvironmentFile)
		}
	}
}

// A profile's digest covers its own file followed by its environment's,
// so a change of the approved bounds changes what a run journals.
func TestUnitProfileDigestChangesWithItsEnvironment(t *testing.T) {
	digest := func(env string) string {
		t.Helper()
		c, err := capabilityprofile.Parse(cloudFS(t, env, map[string]string{"cross-cloud-workers": cloudProfile}))
		if err != nil {
			t.Fatal(err)
		}
		d, err := c.Definition("aws", "cross-cloud-workers")
		if err != nil {
			t.Fatal(err)
		}
		return d.Digest
	}
	sum := sha256.Sum256([]byte(cloudProfile + environmentFixture))
	if got := digest(environmentFixture); got != hex.EncodeToString(sum[:]) {
		t.Errorf("digest %s; want the SHA-256 of the profile's bytes followed by its environment's", got)
	}
	if digest(environmentFixture) == digest(strings.Replace(environmentFixture, "ttlMinutes: 300", "ttlMinutes: 240", 1)) {
		t.Error("a change of the environment's bounds leaves the profile's digest as it was")
	}
}

// Each committed managed cloud platform profile reads the roots, worker
// pool clouds and bounds of its environment through the fields every
// reader already reads.
func TestUnitManagedCloudProfileTakesRootsCloudsAndBoundsFromItsEnvironment(t *testing.T) {
	c := catalog(t)
	for _, cloud := range capabilityprofile.WorkerPoolClouds {
		e, err := c.Environment(cloud)
		if err != nil {
			t.Fatal(err)
		}
		m := e.ManagedCloudPlatform
		for _, name := range m.CapabilityProfiles {
			d, err := c.Definition(cloud, name)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(d.TerraformRoots, m.Paths()) || len(d.TerraformRoots) != len(m.Roots) {
				t.Errorf("%s: roots %v; want %v", d.ID(), d.TerraformRoots, m.Paths())
			}
			if !slices.Equal(d.WorkerPoolClouds, m.WorkerPoolClouds) {
				t.Errorf("%s: worker pool clouds %v; want %v", d.ID(), d.WorkerPoolClouds, m.WorkerPoolClouds)
			}
			if d.Bounds == nil || *d.Bounds != m.Bounds {
				t.Errorf("%s: bounds %+v; want %+v", d.ID(), d.Bounds, m.Bounds)
			}
		}
	}
	local, err := c.Definition(capabilityprofile.HostingEnvironmentLocalMachine, "policy-workflows")
	if err != nil || local.Bounds != nil || len(local.WorkerPoolClouds) != 0 ||
		!slices.Equal(local.TerraformRoots, []string{"test/terraform/local-docker-services"}) {
		t.Errorf("a local-machine profile = %+v, %v; want its own roots and no clouds or bounds", local, err)
	}
}

// Readiness must outlast the 900 seconds a resolver may cache the
// deployment's name as absent, so a bound of 929 seconds is refused and
// 930 accepted.
func TestUnitEnvironmentRefusesAReadinessBoundBelowTheNegativeCache(t *testing.T) {
	profiles := map[string]string{"cross-cloud-workers": cloudProfile}
	for seconds, accepted := range map[string]bool{"929": false, "930": true, "1800": true, "1801": false} {
		data := strings.Replace(environmentFixture, "readinessSeconds: 1200", "readinessSeconds: "+seconds, 1)
		_, err := capabilityprofile.Parse(cloudFS(t, data, profiles))
		if accepted && err != nil {
			t.Errorf("readinessSeconds %s refused: %v", seconds, err)
		}
		if !accepted && (!errors.Is(err, capabilityprofile.ErrInvalidDefinition) || !strings.Contains(err.Error(), "managedCloudPlatform.bounds.readinessSeconds")) {
			t.Errorf("readinessSeconds %s: %v; want a refusal naming the bound", seconds, err)
		}
	}
	if capabilityprofile.MinReadinessSeconds != 930 {
		t.Errorf("MinReadinessSeconds %d; readiness must outlast Route 53's 900-second negative cache", capabilityprofile.MinReadinessSeconds)
	}
}

// A version-control-provider root keeps the local backend the
// hosted-vcs-providers run and its gherkin feature scenarios apply it
// with, on every run-state store; every other role's state is the store's.
func TestUnitOnlyAVersionControlProviderRootKeepsItsStateLocal(t *testing.T) {
	for _, role := range capabilityprofile.RootRoles {
		if got := role.LocalBackend(); got != (role == capabilityprofile.RootVersionControlProvider) {
			t.Errorf("%s.LocalBackend() = %v", role, got)
		}
	}
	if !slices.Contains(capabilityprofile.RootRoles, capabilityprofile.RootVersionControlProvider) {
		t.Errorf("RootRoles %v lack %s", capabilityprofile.RootRoles, capabilityprofile.RootVersionControlProvider)
	}
}
