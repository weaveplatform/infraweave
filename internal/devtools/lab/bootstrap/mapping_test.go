package bootstrap_test

import (
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// oneTimeRoots are the roots bootstrap applies on every cloud. state/aws,
// on AWS alone, is a root too: the runbook applies it first by hand and
// bootstrap applies it again once the run-state role exists.
var oneTimeRoots = []string{"landing-zone", "dns", "workers-identity", "objectstore", "kek"}

func repositoryMapping(t *testing.T) *bootstrap.Mapping {
	t.Helper()
	raw, err := repofiles.Read(t, bootstrap.MappingFile)
	if err != nil {
		t.Fatal(err)
	}
	m, err := bootstrap.DecodeMapping(raw)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// backend returns the literal attributes of the s3 backend block of the
// root at dir.
func backend(t *testing.T, dir string) map[string]string {
	t.Helper()
	raw, err := repofiles.Read(t, path.Join(dir, "versions.tf"))
	if err != nil {
		t.Fatal(err)
	}
	file, diags := hclsyntax.ParseConfig(raw, dir+"/versions.tf", hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	for _, tf := range file.Body.(*hclsyntax.Body).Blocks {
		for _, b := range tf.Body.Blocks {
			if tf.Type != "terraform" || b.Type != "backend" || len(b.Labels) != 1 || b.Labels[0] != "s3" {
				continue
			}
			attrs := map[string]string{}
			for name, a := range b.Body.Attributes {
				v, d := a.Expr.Value(nil)
				if d.HasErrors() {
					t.Fatalf("%s: backend %s is not a literal", dir, name)
				}
				if v.Type().FriendlyName() == "string" {
					attrs[name] = v.AsString()
				} else {
					attrs[name] = v.GoString()
				}
			}
			return attrs
		}
	}
	t.Fatalf("%s has no s3 backend", dir)
	return nil
}

func TestUnitEveryOneTimeRootIsMappedWithTheKeyItsBackendNames(t *testing.T) {
	m := repositoryMapping(t)
	names := make([]string, 0, len(m.Roots))
	for _, r := range m.Roots {
		names = append(names, r.Name)
	}
	for _, root := range oneTimeRoots {
		for _, cloud := range []string{"aws", "azure", "gcp"} {
			if !slices.Contains(names, root+"/"+cloud) {
				t.Errorf("%s/%s is not in %s", root, cloud, bootstrap.MappingFile)
			}
		}
	}
	want := map[string]string{
		"region": m.State.Region, "profile": m.State.Profile,
		"encrypt": "cty.True", "use_lockfile": "cty.True",
	}
	if !slices.Contains(names, "state/aws") {
		t.Errorf("state/aws is not in %s", bootstrap.MappingFile)
	}
	for _, r := range m.Roots {
		got := backend(t, path.Join(bootstrap.RootsDirectory, r.Name))
		want["key"] = r.Key
		// A literal bucket names one fork's state: a hand-run init that leaves
		// out -backend-config would reach it from any other fork's checkout.
		if b, ok := got["bucket"]; ok {
			t.Errorf("%s backend names bucket %s; init names it, from bootstrap's state bucket", r.Name, b)
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s backend %s = %q, want %q", r.Name, k, got[k], v)
			}
		}
		if r.Key != r.Name+"/terraform.tfstate" {
			t.Errorf("%s's key %s is not <root>/<cloud>/terraform.tfstate", r.Name, r.Key)
		}
	}
	main, err := repofiles.Read(t, path.Join(bootstrap.RootsDirectory, "state/aws/main.tf"))
	if err != nil {
		t.Fatal(err)
	}
	defaultBucket := `bucket = coalesce(var.bucket, yamldecode(file("${path.module}/../../bootstrap.yaml")).state.bucket)`
	if !strings.Contains(string(main), defaultBucket) ||
		!strings.Contains(string(main), ":user/"+m.State.Operator+`"`) {
		t.Errorf("state/aws does not create %s's state.bucket, %s, by default for the operator %s",
			bootstrap.MappingFile, m.State.Bucket, m.State.Operator)
	}
	// The run-state role's grant must name the bucket state/aws creates,
	// or the role reaches a bucket no run writes to.
	workers, err := repofiles.Read(t, path.Join(bootstrap.RootsDirectory, "workers-identity/aws/main.tf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(workers), `state_bucket = coalesce(var.state_bucket, yamldecode(file("${path.module}/../../bootstrap.yaml")).state.bucket)`) {
		t.Errorf("workers-identity/aws's run-state role does not reach %s's state.bucket by default", bootstrap.MappingFile)
	}
}

func TestUnitEveryMappedSecretComesFromAnOutputTheRootDeclares(t *testing.T) {
	declared := regexp.MustCompile(`(?m)^output "([a-z0-9_]+)"`)
	for _, r := range repositoryMapping(t).Roots {
		raw, err := repofiles.Read(t, path.Join(bootstrap.RootsDirectory, r.Name, "outputs.tf"))
		if err != nil {
			t.Fatal(err)
		}
		var outputs []string
		for _, m := range declared.FindAllStringSubmatch(string(raw), -1) {
			outputs = append(outputs, m[1])
		}
		for name, output := range r.Secrets {
			top, _, _ := strings.Cut(output, ".")
			if !slices.Contains(outputs, top) {
				t.Errorf("%s: %s's output %s is not declared in outputs.tf", r.Name, name, top)
			}
		}
	}
}

// workflowSecret is a secret a workflow reads.
var workflowSecret = regexp.MustCompile(`secrets\.([A-Z][A-Z0-9_]*)`)

// Each job of a cloud workflow reads only the repository secrets and the
// secrets the mapping gives the environment it waits on, a job of no
// environment reads repository secrets alone, every environment a job
// waits on is listed, and every environment listed has a job. The
// reaper's one job, listed under no environment, waits on none.
func TestUnitTheMappingCoversEverySecretTheCloudWorkflowsRead(t *testing.T) {
	m := repositoryMapping(t)
	_, roots := m.Environments()
	for workflow, envs := range map[string][]string{
		".github/workflows/cloud-hosting-environments.yml": {"managed-cloud-platform", "object-storage-drivers", "key-encryption-keys"},
		".github/workflows/cloud-resource-reaper.yml":      {""},
	} {
		raw, err := repofiles.Read(t, workflow)
		if err != nil {
			t.Fatal(err)
		}
		var parsed struct {
			Jobs map[string]yaml.Node `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(raw, &parsed); err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for id, node := range parsed.Jobs {
			var job struct {
				Environment string `yaml:"environment"`
			}
			if err := node.Decode(&job); err != nil {
				t.Fatal(err)
			}
			text, err := yaml.Marshal(&node)
			if err != nil {
				t.Fatal(err)
			}
			seen[job.Environment] = true
			if job.Environment != "" && !slices.Contains(envs, job.Environment) {
				t.Errorf("%s: %s waits on the environment %q, which is not listed for it", workflow, id, job.Environment)
			}
			expected := m.RepositorySecrets()
			for _, r := range roots[job.Environment] {
				expected = append(expected, r.Expected()...)
			}
			for _, read := range workflowSecret.FindAllStringSubmatch(string(text), -1) {
				if read[1] != "GITHUB_TOKEN" && !slices.Contains(expected, read[1]) {
					t.Errorf("%s: %s reads %s, which the mapping gives neither the repository nor a root of its environment %q", workflow, id, read[1], job.Environment)
				}
			}
		}
		for _, env := range envs {
			if !seen[env] {
				t.Errorf("%s has no job that waits on the environment %q", workflow, env)
			}
		}
	}
}

func TestUnitDecodeMappingRefusesAMappingThatDoesNotHoldTogether(t *testing.T) {
	const state = "state:\n  bucket: bkt\n  region: r\n  profile: p\n  operator: o\n"
	for want, body := range map[string]string{
		"field unknown not found": state + "unknown: 1\n",
		"state.operator is empty": "state:\n  bucket: bkt\n  region: r\n  profile: p\n",
		"no roots":                state,
		`state.bucket "Lab_State" is not an S3 bucket name`:            "state:\n  bucket: Lab_State\n  region: r\n  profile: p\n  operator: o\n",
		`"kek" is not <root>/<aws|azure|gcp>`:                          state + "roots:\n  - {name: kek, key: k}\n",
		"kek/aws is listed twice":                                      state + "roots:\n  - {name: kek/aws, key: k}\n  - {name: kek/aws, key: k}\n",
		"kek/aws has no key":                                           state + "roots:\n  - {name: kek/aws}\n",
		"requires dns/aws, which no root before it is":                 state + "roots:\n  - {name: kek/aws, key: k, requires: [dns/aws]}\n",
		"kek/aws has an environment or the repository without secrets": state + "roots:\n  - {name: kek/aws, key: k, environment: e}\n",
		"kek/gcp has an environment or the repository without secrets": state + "roots:\n  - {name: kek/gcp, key: k, repository: true}\n",
		"kek/aws has secrets without an environment or the repository": state + "roots:\n  - {name: kek/aws, key: k, secrets: {A: a}}\n",
		"kek/aws names both an environment and the repository": state +
			"roots:\n  - {name: kek/aws, key: k, environment: e, repository: true, secrets: {A: a}}\n",
		"repository/A is repository.manual's too": state + "repository: {manual: [A]}\n" +
			"roots:\n  - {name: kek/aws, key: k, repository: true, secrets: {A: a}}\n",
		"repository/A is kek/aws's too": state + "roots:\n  - {name: kek/aws, key: k, repository: true, secrets: {A: a}}\n" +
			"  - {name: kek/gcp, key: k2, repository: true, manual: [A]}\n",
		"root kek/aws: A is a repository secret, which an environment copy would shadow": state +
			"roots:\n  - {name: kek/aws, key: k, environment: e, secrets: {A: a}}\n" +
			"  - {name: kek/gcp, key: k2, repository: true, secrets: {A: a}}\n",
		`"lower" is not a secret name`: state + "roots:\n  - {name: kek/aws, key: k, environment: e, manual: [lower]}\n",
		"e/A is kek/aws's too": state + "roots:\n  - {name: kek/aws, key: k, environment: e, secrets: {A: a}}\n" +
			"  - {name: kek/azure, key: k2, environment: e, manual: [A]}\n",
		`A's output "Bad.path" is not output[.key...]`: state + "roots:\n  - {name: kek/aws, key: k, environment: e, secrets: {A: Bad.path}}\n",
		`repository: "lower" is not a secret name`:     state + "repository: {manual: [lower]}\nroots:\n  - {name: kek/aws, key: k}\n",
		"repository: A is listed twice":                state + "repository: {manual: [A, A]}\nroots:\n  - {name: kek/aws, key: k}\n",
		"A is a repository secret, which an environment copy would shadow": state + "repository: {manual: [A]}\n" +
			"roots:\n  - {name: kek/aws, key: k, environment: e, manual: [A]}\n",
		"did not find expected": "state: [\n",
	} {
		if _, err := bootstrap.DecodeMapping([]byte(body)); !errors.Is(err, bootstrap.ErrMapping) || !strings.Contains(err.Error(), want) {
			t.Errorf("DecodeMapping(%q) = %v, want %q", body, err, want)
		}
	}
	if _, err := bootstrap.ReadMapping("testdata/none.yaml"); !errors.Is(err, bootstrap.ErrMapping) {
		t.Errorf("ReadMapping of no file = %v", err)
	}
}

// A root whose directory was renamed but whose backend key was not reads
// an empty state under the old key and plans to create everything again.
func TestUnitEveryRootsBackendKeyIsItsMappingKey(t *testing.T) {
	for _, r := range repositoryMapping(t).Roots {
		if got := backend(t, path.Join(bootstrap.RootsDirectory, r.Name))["key"]; got != r.Key {
			t.Errorf("%s: versions.tf key = %q, %s key = %q", r.Name, got, bootstrap.MappingFile, r.Key)
		}
	}
}

// The reaper reads its own credentials alone, each a repository secret
// under the LAB_REAPER_ prefix, so no credential of the cloud runs is a
// second name of one of the reaper's.
func TestUnitTheReaperReadsOnlyItsOwnRepositorySecrets(t *testing.T) {
	m := repositoryMapping(t)
	raw, err := repofiles.Read(t, ".github/workflows/cloud-resource-reaper.yml")
	if err != nil {
		t.Fatal(err)
	}
	read := 0
	for _, s := range workflowSecret.FindAllStringSubmatch(string(raw), -1) {
		if s[1] == "GITHUB_TOKEN" {
			continue
		}
		read++
		if !strings.HasPrefix(s[1], "LAB_REAPER_") || !slices.Contains(m.RepositorySecrets(), s[1]) {
			t.Errorf("the reaper reads %s, which is not a LAB_REAPER_ repository secret", s[1])
		}
	}
	if read == 0 {
		t.Error("the reaper reads no secret")
	}
	for _, name := range m.RepositorySecrets() {
		if strings.HasPrefix(name, "LAB_REAPER_") && !strings.Contains(string(raw), "secrets."+name+" ") {
			t.Errorf("%s lists %s, which the reaper never reads", bootstrap.MappingFile, name)
		}
	}
	for _, r := range m.Roots {
		for _, name := range r.Expected() {
			if strings.HasPrefix(name, "LAB_REAPER_") != (r.Repository && strings.HasPrefix(r.Name, "reaper-identity/")) {
				t.Errorf("%s lists %s", r.Name, name)
			}
		}
	}
}

// Each cloud hosting environment's workers identity lists the four
// secrets of its own test GitHub App for bootstrap --check, the test
// organization's login and admin token are listed once, and no root
// lists a secret of the hosted version control providers' App.
func TestUnitEachCloudHostingEnvironmentHasItsOwnGitHubAppSecrets(t *testing.T) {
	m := repositoryMapping(t)
	shared := []string{"LAB_GITHUB_ORGANIZATION", "LAB_GITHUB_ADMIN_TOKEN"}
	listed := map[string]int{}
	for _, name := range m.RepositorySecrets() {
		listed[name]++
	}
	for _, r := range m.Roots {
		for _, name := range r.Expected() {
			if !r.Repository {
				listed[name]++
			}
			if strings.HasPrefix(name, "VCS_GITHUB_") {
				t.Errorf("%s lists %s", r.Name, name)
			}
		}
	}
	for _, name := range shared {
		if listed[name] != 1 {
			t.Errorf("%s is listed %d times", name, listed[name])
		}
	}
	for _, cloud := range []string{"aws", "azure", "gcp"} {
		r, err := m.Lookup("workers-identity/" + cloud)
		if err != nil {
			t.Fatal(err)
		}
		var app []string
		for _, name := range r.Manual {
			if strings.HasPrefix(name, "LAB_GITHUB_") && !slices.Contains(shared, name) {
				app = append(app, name)
			}
		}
		suffix := "_" + strings.ToUpper(cloud)
		want := []string{
			"LAB_GITHUB_APP_ID" + suffix, "LAB_GITHUB_APP_PRIVATE_KEY" + suffix,
			"LAB_GITHUB_HOOK_READY" + suffix, "LAB_GITHUB_HOOK_PARKED_URL" + suffix,
		}
		if !slices.Equal(app, want) {
			t.Errorf("workers-identity/%s lists the App secrets %v; want %v", cloud, app, want)
		}
		if r.Environment != "managed-cloud-platform" {
			t.Errorf("workers-identity/%s writes to %q", cloud, r.Environment)
		}
	}
}

// Every variable a cloud capability profile file reads, each input and
// each identity's, is a secret bootstrap writes into the GitHub
// environment of the same name, so a run on any cloud hosting environment
// fails in preflight only when a secret is unset.
func TestUnitEveryProfileInputIsASecretOfItsEnvironment(t *testing.T) {
	_, roots := repositoryMapping(t).Environments()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"object-storage-drivers", "key-encryption-keys"} {
		var expected []string
		for _, r := range roots[env] {
			expected = append(expected, r.Expected()...)
		}
		checked := 0
		for _, d := range c.Definitions() {
			if d.Name != env {
				continue
			}
			checked++
			var read []string
			for _, in := range d.Inputs {
				read = append(read, in.From)
			}
			for _, id := range d.Identities {
				read = append(read, id.Variables()...)
			}
			if len(read) == 0 {
				t.Errorf("%s reads no variable", d.ID())
			}
			for _, v := range read {
				if !slices.Contains(expected, v) {
					t.Errorf("%s reads %s, which bootstrap.yaml gives %s no root for", d.ID(), v, env)
				}
			}
		}
		if checked != 3 {
			t.Errorf("%d %s capability profile files, want one per cloud hosting environment", checked, env)
		}
	}
}
