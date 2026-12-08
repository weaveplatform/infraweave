package suite_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// onDisk is test/lab/suites as the checkout holds it, without the Go files
// that embed it.
func onDisk(t *testing.T) fstest.MapFS {
	t.Helper()
	dir := "test/lab/suites"
	entries, err := fs.ReadDir(repofiles.FS(t, "."), dir)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		raw, err := repofiles.Read(t, filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = &fstest.MapFile{Data: raw}
	}
	return files
}

func catalog(t *testing.T) *suite.Catalog {
	t.Helper()
	c, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Every file of test/lab/suites loads, and the embedded catalog is the
// checkout's.
func TestUnitEverySuiteFileLoads(t *testing.T) {
	disk, err := suite.Parse(onDisk(t))
	if err != nil {
		t.Fatal(err)
	}
	embedded := catalog(t)
	if !slices.EqualFunc(disk.Suites(), embedded.Suites(), func(a, b suite.Suite) bool { return a.Digest == b.Digest && a.Name == b.Name }) {
		t.Error("the embedded suite files differ from test/lab/suites")
	}
	for _, s := range embedded.Suites() {
		if s.Kind == suite.KindPackages {
			continue
		}
		if _, err := fs.Stat(repofiles.FS(t, "."), path.Join("test/acceptance", s.Features)); err != nil {
			t.Errorf("%s: features %s: %v", s.Name, s.Features, err)
		}
		want := suite.TargetProcess
		if s.Name == "deployed" {
			want = suite.TargetDeployed
		}
		if s.Target != want {
			t.Errorf("%s: target %s; want %s: the deployed suite alone runs a deployed server", s.Name, s.Target, want)
		}
		for _, r := range s.Roots {
			if fi, err := fs.Stat(repofiles.FS(t, "."), r); err != nil || !fi.IsDir() {
				t.Errorf("%s: root %s is no directory: %v", s.Name, r, err)
			}
		}
	}
}

// pythonCloud is the name the Python coordinator gives a cloud: its batches
// name the cloud by its Terraform provider.
// pythonCloud is the cloud the Python coordinator names for the cloud ID: its
// batches name the cloud by its Terraform provider.
func pythonCloud(id string) string {
	if id == "gcp" {
		return "google"
	}
	return id
}

// pythonClouds applies pythonCloud to each cloud ID.
func pythonClouds(ids []string) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = pythonCloud(id)
	}
	return out
}

// batch is a test/terraform/lab/batches file, which cloudlab.py reads.
type batch struct {
	Partition string          `json:"partition"`
	Tags      string          `json:"tags"`
	Features  string          `json:"features"`
	Clouds    []string        `json:"clouds"`
	Platform  string          `json:"platform"`
	Bounds    *map[string]int `json:"bounds"`
}

// Each managed cloud batch of test/terraform/lab/batches has a suite of the
// same cloud selecting the same scenarios with the same clouds and bounds,
// and every partition has a suite that runs it.
func TestUnitSuitesCoverEveryBatchAndPartition(t *testing.T) {
	c := catalog(t)
	paths, err := fs.Glob(repofiles.FS(t, "."), "test/terraform/lab/batches/*.json")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no batches: %v", err)
	}
	keys := map[string]string{
		"parallelism": "Parallelism", "ttl_minutes": "TTLMinutes", "vcpus": "VCPUs", "pool_capacity": "PoolCapacity",
		"provision_seconds": "ProvisionSeconds", "readiness_seconds": "ReadinessSeconds", "cleanup_seconds": "CleanupSeconds",
	}
	for _, p := range paths {
		name := strings.TrimSuffix(filepath.Base(p), ".json")
		raw, err := repofiles.Read(t, p)
		if err != nil {
			t.Fatal(err)
		}
		var b batch
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		i := slices.IndexFunc(c.Suites(), func(s suite.Suite) bool {
			return s.PlatformCloud() != "" && name == "workers-"+pythonCloud(s.PlatformCloud())
		})
		if i < 0 {
			t.Errorf("batch %s has no suite", name)
			continue
		}
		s := c.Suites()[i]
		if s.Partition != b.Partition || s.Tags != b.Tags || s.Features != b.Features ||
			!slices.Equal(pythonClouds(s.Clouds), b.Clouds) || pythonCloud(s.PlatformCloud()) != b.Platform || (s.Bounds == nil) != (b.Bounds == nil) {
			t.Errorf("suite %s = %+v; batch %+v", name, s, b)
		}
		if b.Bounds != nil {
			got := map[string]int{
				"Parallelism": s.Bounds.Parallelism, "TTLMinutes": s.Bounds.TTLMinutes, "VCPUs": s.Bounds.VCPUs,
				"PoolCapacity": s.Bounds.PoolCapacity, "ProvisionSeconds": s.Bounds.ProvisionSeconds,
				"ReadinessSeconds": s.Bounds.ReadinessSeconds, "CleanupSeconds": s.Bounds.CleanupSeconds,
			}
			for k, v := range *b.Bounds {
				if got[keys[k]] != v {
					t.Errorf("suite %s bound %s = %d; batch %d", name, k, got[keys[k]], v)
				}
			}
		}
	}
	for _, p := range c.Partitions().Placing() {
		if !slices.ContainsFunc(c.Suites(), func(s suite.Suite) bool { return s.Partition == p.Name }) {
			t.Errorf("no suite runs partition %s", p.Name)
		}
	}
	vcs, err := c.Suite("vcs")
	if err != nil || !slices.Equal(vcs.Optional, []string{"bitbucket-dc"}) {
		t.Errorf("vcs optional providers = %v, %v; want bitbucket-dc alone", vcs.Optional, err)
	}
	for _, s := range c.Suites() {
		if s.Name != "vcs" && len(s.Optional) > 0 {
			t.Errorf("%s declares optional providers %v; only vcs does", s.Name, s.Optional)
		}
	}
	if _, err := c.Suite("nothing"); !errors.Is(err, suite.ErrUnknownSuite) {
		t.Errorf("an unknown suite: %v", err)
	}
	if got := c.Suites()[0].Name; got != "core" {
		t.Errorf("first suite %s; suites are ordered by name", got)
	}
}

// A pull request may run only the suites whose platform runs on the
// runner: the partitions', the Docker services' and the cluster's.
func TestUnitRunnerLocalSuites(t *testing.T) {
	var local []string
	for _, s := range catalog(t).Suites() {
		if s.Platform.RunnerLocal() {
			local = append(local, s.Name)
		}
	}
	want := []string{
		"core", "deployed", "identity", "integrations", "kubernetes", "native", "policies", "run-credentials", "runs",
		"scim-compliance", "terraform-plans", "terraform-vcs", "terraform",
	}
	if !slices.Equal(local, want) {
		t.Errorf("runner-local suites %v; want %v", local, want)
	}
}

func TestUnitNativeIsTheSuiteOfPackages(t *testing.T) {
	var packages []string
	for _, s := range catalog(t).Suites() {
		if s.Kind == suite.KindPackages {
			packages = append(packages, s.Name)
		}
	}
	if !slices.Equal(packages, []string{"native"}) {
		t.Errorf("suites of kind packages %v; want native alone", packages)
	}
}

func TestUnitPlatformCloud(t *testing.T) {
	c := catalog(t)
	for name, want := range map[string]string{"workers-aws": "aws", "workers-azure": "azure", "workers-gcp": "gcp", "core": ""} {
		s, err := c.Suite(name)
		if err != nil || s.PlatformCloud() != want {
			t.Errorf("%s platform cloud = %q, %v; want %q", name, s.PlatformCloud(), err, want)
		}
	}
}

const cloudSuite = `target: process
platform: aws
partition: managed-cloud-workers
features: features/workers/managed_cloud_workers.feature
clouds: [aws, azure, gcp]
bounds:
  parallelism: 3
  ttlMinutes: 300
  vcpus: 16
  poolCapacity: 4
  provisionSeconds: 3600
  readinessSeconds: 900
  cleanupSeconds: 3600
`

// A suite file that breaks the schema is refused, naming the file; the
// cases follow test_cloudlab.py's test_definitions_are_immutable_and_bounded.
func TestUnitInvalidSuitesAreRefused(t *testing.T) {
	disk := onDisk(t)
	valid := func(name, data string) fstest.MapFS {
		fsys := fstest.MapFS{suite.PartitionsFile: disk[suite.PartitionsFile]}
		fsys[name] = &fstest.MapFile{Data: []byte(data)}
		return fsys
	}
	if _, err := suite.Parse(valid("workers-x.yaml", cloudSuite)); err != nil {
		t.Fatalf("the valid fixture: %v", err)
	}
	for _, host := range []string{"azure", "gcp"} {
		if _, err := suite.Parse(valid("workers-x.yaml", strings.Replace(cloudSuite, "platform: aws", "platform: "+host, 1))); err != nil {
			t.Errorf("hosted on %s: %v", host, err)
		}
	}
	for name, data := range map[string]string{
		"unknown-key":        cloudSuite + "region: eu-west-1\n",
		"unknown-bound":      strings.Replace(cloudSuite, "  vcpus: 16", "  vcpus: 16\n  gpus: 1", 1),
		"unbounded":          strings.Replace(cloudSuite, "vcpus: 16", "vcpus: 1000", 1),
		"missing-bound":      strings.Replace(cloudSuite, "  ttlMinutes: 300\n", "", 1),
		"no-bounds":          strings.SplitN(cloudSuite, "bounds:", 2)[0],
		"unknown-cloud":      strings.Replace(cloudSuite, "gcp]", "other]", 1),
		"duplicate-cloud":    strings.Replace(cloudSuite, "gcp]", "aws]", 1),
		"own-cloud-only":     strings.Replace(cloudSuite, "[aws, azure, gcp]", "[aws]", 1),
		"missing-cloud":      strings.Replace(cloudSuite, "[aws, azure, gcp]", "[aws, azure]", 1),
		"reordered-clouds":   strings.Replace(cloudSuite, "[aws, azure, gcp]", "[azure, aws, gcp]", 1),
		"parallelism":        strings.Replace(cloudSuite, "parallelism: 3", "parallelism: 4", 1),
		"boolean-bound":      strings.Replace(cloudSuite, "parallelism: 3", "parallelism: true", 1),
		"host-key":           cloudSuite + "hostCloud: gcp\n",
		"multicloud":         strings.Replace(cloudSuite, "platform: aws", "platform: multicloud", 1),
		"bounds-no-clouds":   strings.Replace(strings.Replace(cloudSuite, "clouds: [aws, azure, gcp]\n", "", 1), "platform: aws", "platform: vcs", 1),
		"unknown-target":     "target: cloud\nplatform: containers\nfeatures: features\n",
		"no-target":          "platform: containers\nfeatures: features\n",
		"no-platform":        "target: process\nfeatures: features\n",
		"unknown-platform":   "target: process\nplatform: laptop\nfeatures: features\n",
		"clouds-on-runner":   strings.Replace(cloudSuite, "platform: aws", "platform: dockerservices", 1),
		"root-outside":       "target: process\nplatform: dockerservices\nroots: [deploy/terraform]\nfeatures: features\n",
		"root-unclean":       "target: process\nplatform: dockerservices\nroots: [test/terraform/lab/../lab]\nfeatures: features\n",
		"root-twice":         "target: process\nplatform: dockerservices\nroots: [test/terraform/lab, test/terraform/lab]\nfeatures: features\n",
		"unknown-kind":       "kind: scripts\ntarget: process\nplatform: containers\nfeatures: features\n",
		"packages-target":    "kind: packages\ntarget: process\nplatform: containers\n",
		"packages-features":  "kind: packages\nplatform: containers\nfeatures: features\n",
		"packages-partition": "kind: packages\nplatform: containers\npartition: core\n",
		"packages-platform":  "kind: packages\nplatform: dockerservices\n",
		"unknown-partition":  "target: process\nplatform: containers\npartition: everything\nfeatures: features\n",
		"outside-features":   "target: process\nplatform: containers\nfeatures: ../features\n",
		"unclean-features":   "target: process\nplatform: containers\nfeatures: features/./core\n",
		"optional-twice":     "target: process\nplatform: containers\nfeatures: features\noptional: [gitlab, gitlab]\n",
		"optional-shape":     "target: process\nplatform: containers\nfeatures: features\noptional: [Bitbucket DC]\n",
		"optional-hyphens":   "target: process\nplatform: containers\nfeatures: features\noptional: [bitbucket--dc]\n",
		"two-documents":      "target: process\nplatform: containers\nfeatures: features\n---\ntarget: process\n",
		"empty":              "",
		"not-yaml":           "target: [process\n",
	} {
		if _, err := suite.Parse(valid(name+".yaml", data)); !errors.Is(err, suite.ErrInvalidSuite) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v; want a refusal naming the file", name, err)
		}
	}
	for name, fsys := range map[string]fstest.MapFS{
		"misnamed":  valid("Core.yaml", "target: process\nplatform: containers\nfeatures: features\n"),
		"extension": valid("core.yml", "target: process\nplatform: containers\nfeatures: features\n"),
		"directory": {suite.PartitionsFile: disk[suite.PartitionsFile], "core.yaml/x": {}},
	} {
		if _, err := suite.Parse(fsys); !errors.Is(err, suite.ErrInvalidSuite) {
			t.Errorf("%s: %v; want a refusal", name, err)
		}
	}
}

func TestUnitInvalidPartitionsAreRefused(t *testing.T) {
	good := string(onDisk(t)[suite.PartitionsFile].Data)
	for name, data := range map[string]string{
		"unknown-key":       good + "extra: true\n",
		"repeated-name":     strings.Replace(good, "name: identity", "name: core", 1),
		"repeated-tag":      strings.Replace(good, `tags: ["@identity"]`, `tags: ["@postgres"]`, 1),
		"untagged":          strings.Replace(good, `tags: ["@identity"]`, `tags: []`, 1),
		"exempt-tag":        strings.Replace(good, `tags: ["@identity"]`, `tags: ["@quarantine"]`, 1),
		"no-at":             strings.Replace(good, `tags: ["@identity"]`, `tags: ["identity"]`, 1),
		"lab-fallback":      strings.Replace(good, "fallback: core", "fallback: vcs-lab", 1),
		"no-pull-request":   strings.SplitN(good, "pullRequest:", 2)[0] + "fallback: core\n",
		"missing-partition": "",
	} {
		fsys := fstest.MapFS{}
		if data != "" {
			fsys[suite.PartitionsFile] = &fstest.MapFile{Data: []byte(data)}
		}
		if _, err := suite.Parse(fsys); !errors.Is(err, suite.ErrInvalidSuite) {
			t.Errorf("%s: %v; want a refusal", name, err)
		}
	}
	if _, err := suite.Parse(failingFS{}); err == nil {
		t.Error("an unreadable directory parsed")
	}
}

type failingFS struct{}

func (failingFS) Open(string) (fs.File, error) { return nil, fs.ErrPermission }
