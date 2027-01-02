package image

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// release is the directory of one release's binaries, chart package and
// runner lock: two SHA256SUMS lines, a package holding "chart" and a
// lock pinning the terraform runner.
func release(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		Sums:                           strings.Repeat("b", 64) + "  infraweave-linux-amd64\n" + strings.Repeat("c", 64) + "  infraweave-linux-arm64\n",
		"infraweave-workers-0.1.0.tgz": "chart",
		"images.lock.json": `{"schema": 1, "images": {"terraform": {"reference": "ghcr.io/weaveplatform/infraweave-runner-terraform@` +
			digestOf("a") + `"}}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// golden is the document named name of this package's testdata, which
// the release tooling wrote for release's inputs.
func golden(t *testing.T, name string) string {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join("internal", "devtools", "image", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func bothPlatforms() map[string]string {
	return map[string]string{"linux/amd64": digestOf("a"), "linux/arm64": digestOf("a")}
}

func workerArtifacts(dir string) WorkerArtifacts {
	return WorkerArtifacts{
		Version: "0.1.0", Revision: "abc", Image: "ghcr.io/weaveplatform/infraweave-worker@" + digestOf("a"),
		Platforms: bothPlatforms(), Binaries: dir,
		ChartSource: "oci://ghcr.io/weaveplatform/charts/infraweave-workers", ChartDigest: digestOf("a"),
		ChartPackage: filepath.Join(dir, "infraweave-workers-0.1.0.tgz"), Lock: filepath.Join(dir, "images.lock.json"),
	}
}

func TestUnitDescribeWorkerRecordsEveryPin(t *testing.T) {
	dir := release(t)
	w := workerArtifacts(dir)
	value, err := DescribeWorker(w)
	if err != nil {
		t.Fatal(err)
	}
	if value["controller_image"] != w.Image || value["bootstrap_image"] != w.Image {
		t.Errorf("images %v and %v; want %s", value["controller_image"], value["bootstrap_image"], w.Image)
	}
	if got := value["binaries"]; !maps.Equal(got.(map[string]string), map[string]string{"linux/amd64": digestOf("b"), "linux/arm64": digestOf("c")}) {
		t.Errorf("binaries %v", got)
	}
	if got := value["runner_images"]; !maps.Equal(got.(map[string]string), map[string]string{
		"terraform": "ghcr.io/weaveplatform/infraweave-runner-terraform@" + digestOf("a"),
	}) {
		t.Errorf("runner images %v", got)
	}
	raw, err := encodeJSON(value)
	if err != nil {
		t.Fatal(err)
	}
	if want := golden(t, "worker-artifacts.json"); string(raw) != want {
		t.Errorf("worker-artifacts.json =\n%s\nwant\n%s", raw, want)
	}
	for name, change := range map[string]func(*WorkerArtifacts){
		"a tagged image":         func(w *WorkerArtifacts) { w.Image = "ghcr.io/weaveplatform/infraweave-worker:0.1.0" },
		"a chart without digest": func(w *WorkerArtifacts) { w.ChartDigest = "0.1.0" },
	} {
		w := workerArtifacts(dir)
		change(&w)
		if _, err := DescribeWorker(w); !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "artifacts must be pinned by digest") {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, change := range map[string]func(*WorkerArtifacts){
		"no sums":    func(w *WorkerArtifacts) { w.Binaries = t.TempDir() },
		"no package": func(w *WorkerArtifacts) { w.ChartPackage = filepath.Join(t.TempDir(), "x.tgz") },
		"no lock":    func(w *WorkerArtifacts) { w.Lock = filepath.Join(t.TempDir(), "x.json") },
	} {
		w := workerArtifacts(dir)
		change(&w)
		if _, err := DescribeWorker(w); !errors.Is(err, ErrImage) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitDescribeServerDescribesThePinnedImage(t *testing.T) {
	dir := release(t)
	s := ServerImage{Version: "0.1.0", Revision: "abc", Image: "ghcr.io/weaveplatform/infraweave@" + digestOf("a"), Platforms: bothPlatforms(), Binaries: dir}
	value, err := DescribeServer(s)
	if err != nil {
		t.Fatal(err)
	}
	if value["kind"] != "server-image" || value["image"] != s.Image ||
		!maps.Equal(value["ports"].(map[string]int), map[string]int{"api": 8080, "admin": 9090}) {
		t.Errorf("DescribeServer = %v", value)
	}
	raw, err := encodeJSON(value)
	if err != nil {
		t.Fatal(err)
	}
	if want := golden(t, "server-image.json"); string(raw) != want {
		t.Errorf("server-image.json =\n%s\nwant\n%s", raw, want)
	}
	s.Image = "ghcr.io/weaveplatform/infraweave:0.1.0"
	if _, err := DescribeServer(s); !errors.Is(err, ErrImage) ||
		!strings.Contains(err.Error(), "the server image must be pinned by digest: ghcr.io/weaveplatform/infraweave:0.1.0") {
		t.Errorf("a tagged image: %v", err)
	}
	s.Image, s.Binaries = "r@"+digestOf("a"), t.TempDir()
	if _, err := DescribeServer(s); !errors.Is(err, ErrImage) {
		t.Errorf("no sums: %v", err)
	}
}

func TestUnitBinarySumsRefuseAnotherLine(t *testing.T) {
	for _, sums := range []string{"x\n", "a b c\n", "abc  infraweave\n", "abc  infraweave-linux-amd64\n\n"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, Sums), []byte(sums), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := BinarySums(dir); !errors.Is(err, ErrImage) {
			t.Errorf("BinarySums(%q) = %v; want a refusal", sums, err)
		}
	}
}

func TestUnitRunnerReferencesAreTheRepositorysDigestPins(t *testing.T) {
	if _, err := repofiles.Read(t, RunnerLock); err != nil {
		t.Fatal(err)
	}
	refs, err := RunnerReferences(filepath.Join(repofiles.Root(t), filepath.FromSlash(RunnerLock)))
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) == 0 {
		t.Fatal("the runner lock pins no image")
	}
	for kind, ref := range refs {
		if !regexp.MustCompile(`@sha256:[0-9a-f]{64}$`).MatchString(ref) {
			t.Errorf("%s: %s is not pinned by digest", kind, ref)
		}
	}
	for content, want := range map[string]string{"{": "unexpected end", `{"images":{"x":{}}}`: "x has no reference"} {
		path := filepath.Join(t.TempDir(), "images.lock.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := RunnerReferences(path); !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), want) {
			t.Errorf("RunnerReferences(%s) = %v; want %q", content, err, want)
		}
	}
}

func TestUnitWriteJSONSortsKeysIndentsTwoAndEndsWithANewline(t *testing.T) {
	type nested struct {
		Zeta  string   `json:"zeta"`
		Alpha []string `json:"alpha"`
	}
	path := filepath.Join(t.TempDir(), "out.json")
	value := map[string]any{
		"b": nested{Zeta: "<&>", Alpha: []string{}}, "a": map[string]int{}, "c": 1.5, "d": []any{2, "x"}, "e": nil,
	}
	if err := WriteJSON(path, value); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"a\": {},\n  \"b\": {\n    \"alpha\": [],\n    \"zeta\": \"<&>\"\n  },\n  \"c\": 1.5,\n" +
		"  \"d\": [\n    2,\n    \"x\"\n  ],\n  \"e\": null\n}\n"
	if string(raw) != want {
		t.Errorf("wrote\n%s\nwant\n%s", raw, want)
	}
	for name, v := range map[string]any{
		"a string above 0x7E": map[string]any{"a": []any{"café"}},
		"a key above 0x7E":    map[string]any{"é": 1},
		"no JSON":             make(chan int),
	} {
		if err := WriteJSON(path, v); !errors.Is(err, ErrImage) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := WriteJSON(filepath.Join(t.TempDir(), "missing", "out.json"), value); !errors.Is(err, ErrImage) {
		t.Errorf("a missing directory: %v", err)
	}
}

func TestUnitManifestsRecordTheRegistrysPlatforms(t *testing.T) {
	dir := release(t)
	root := t.TempDir()
	lock, err := repofiles.Read(t, filepath.Join(dir, "images.lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "deploy", "images"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(RunnerLock)), lock, 0o600); err != nil {
		t.Fatal(err)
	}
	d := newDockerFake(t)
	// Both platforms' manifests have the digest of the fixture's, so the
	// documents are the goldens.
	d.index = strings.ReplaceAll(pushedIndex(Platforms...), digestOf("b"), digestOf("a"))
	tools := d.tools(root, nil, nil)
	base := ManifestSettings{Version: "0.1.0", Binaries: dir, Revision: "abc"}
	worker := WorkerManifestSettings{
		ManifestSettings: base, ChartSource: "oci://ghcr.io/weaveplatform/charts/infraweave-workers", ChartDigest: digestOf("a"),
		ChartPackage: filepath.Join(dir, "infraweave-workers-0.1.0.tgz"),
	}
	worker.Image, worker.Out = "ghcr.io/weaveplatform/infraweave-worker@"+digestOf("a"), "worker-artifacts.json"
	if err := ManifestWorker(t.Context(), tools, worker); err != nil {
		t.Fatal(err)
	}
	server := base
	server.Image, server.Out = "ghcr.io/weaveplatform/infraweave@"+digestOf("a"), filepath.Join(root, "server-image.json")
	if err := ManifestServer(t.Context(), tools, server); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"worker-artifacts.json", "server-image.json"} {
		raw, err := repofiles.Read(t, filepath.Join(root, name))
		if err != nil || string(raw) != golden(t, name) {
			t.Errorf("%s =\n%s\n%v; want the golden", name, raw, err)
		}
	}

	if err := ManifestWorker(t.Context(), tools, WorkerManifestSettings{ManifestSettings: server}); !errors.Is(err, ErrImage) ||
		!strings.Contains(err.Error(), "--chart-package and --out need a value") {
		t.Errorf("no chart: %v", err)
	}
	if err := ManifestServer(t.Context(), tools, ManifestSettings{Version: "1"}); !errors.Is(err, ErrImage) {
		t.Errorf("no image: %v", err)
	}
	unpinned := server
	unpinned.Image = "ghcr.io/weaveplatform/infraweave:0.1.0"
	if err := ManifestServer(t.Context(), tools, unpinned); !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "pinned by digest") {
		t.Errorf("a tagged image: %v", err)
	}
	unpinnedWorker := worker
	unpinnedWorker.ChartDigest = "x"
	if err := ManifestWorker(t.Context(), tools, unpinnedWorker); !errors.Is(err, ErrImage) {
		t.Errorf("a chart without digest: %v", err)
	}
	headless := server
	headless.Revision = ""
	d.fail = "git"
	if err := ManifestServer(t.Context(), tools, headless); !errors.Is(err, ErrImage) {
		t.Errorf("no revision: %v", err)
	}
	d.fail = "docker"
	if err := ManifestServer(t.Context(), tools, server); !errors.Is(err, ErrImage) {
		t.Errorf("no index: %v", err)
	}
	if err := ManifestWorker(t.Context(), tools, worker); !errors.Is(err, ErrImage) {
		t.Errorf("no index: %v", err)
	}
}

func TestUnitSignerAtIsTheWorkflowAtTheRunsRef(t *testing.T) {
	for workflow, want := range map[string]string{"server-image.yml": ServerSigner, "worker-artifacts.yml": WorkerSigner} {
		if got, err := SignerAt(workflow, MainRef); err != nil || got != want {
			t.Errorf("SignerAt(%s, %s) = %q, %v; want %q", workflow, MainRef, got, err, want)
		}
	}
	want := "https://github.com/weaveplatform/infraweave/.github/workflows/server-image.yml@refs/heads/cloud-run/fix"
	if got, err := SignerAt("server-image.yml", "refs/heads/cloud-run/fix"); err != nil || got != want {
		t.Errorf("SignerAt on a cloud-run branch = %q, %v; want %q", got, err, want)
	}
}

func TestUnitSignerAtRefusesAnyOtherRef(t *testing.T) {
	for _, ref := range []string{"refs/heads/feature", "refs/tags/v1.0.0", "refs/heads/cloud-run/", "refs/heads/cloud-run//x", ""} {
		if got, err := SignerAt("server-image.yml", ref); !errors.Is(err, ErrImage) ||
			!strings.Contains(err.Error(), "the signing ref must be main or a cloud-run branch: "+ref) || got != "" {
			t.Errorf("SignerAt(%q) = %q, %v", ref, got, err)
		}
	}
}

func TestUnitDescribeRecordsTheRefThePublicationSignedAt(t *testing.T) {
	const ref = "refs/heads/cloud-run/fix"
	dir := release(t)
	w := workerArtifacts(dir)
	w.SignerRef = ref
	s := ServerImage{
		Version: "0.1.0", Revision: "abc", Image: "ghcr.io/weaveplatform/infraweave@" + digestOf("a"),
		Platforms: bothPlatforms(), Binaries: dir, SignerRef: ref,
	}
	worker, err := DescribeWorker(w)
	if err != nil {
		t.Fatal(err)
	}
	server, err := DescribeServer(s)
	if err != nil {
		t.Fatal(err)
	}
	for name, doc := range map[string]map[string]any{"worker-artifacts.yml": worker, "server-image.yml": server} {
		signature, _ := doc["signature"].(map[string]any)
		want := "https://github.com/weaveplatform/infraweave/.github/workflows/" + name + "@" + ref
		if signature["identity"] != want || signature["issuer"] != Issuer {
			t.Errorf("%s signature = %v; want identity %s", name, signature, want)
		}
	}
	w.SignerRef, s.SignerRef = "refs/heads/feature", "refs/heads/feature"
	if _, err := DescribeWorker(w); !errors.Is(err, ErrImage) {
		t.Errorf("DescribeWorker on another ref: %v", err)
	}
	if _, err := DescribeServer(s); !errors.Is(err, ErrImage) {
		t.Errorf("DescribeServer on another ref: %v", err)
	}
}
