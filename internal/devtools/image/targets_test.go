package image_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/image/runnerimage"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// The repository's bake file lists the server and worker images, each
// with its -cover twin, and one runner image per kind, each with the
// Dockerfile and context the bake file gives it, and each Dockerfile is in
// the tree.
func TestUnitTargetsListTheBakeFilesTargets(t *testing.T) {
	t.Parallel()
	if _, err := repofiles.Read(t, image.BakeFile); err != nil {
		t.Fatal(err)
	}
	got, err := image.Targets(repofiles.Root(t))
	if err != nil {
		t.Fatal(err)
	}
	want := make([]image.Target, 0, 4+len(runnerimage.Kinds))
	want = append(want,
		image.Target{Name: image.TargetServer, Dockerfile: image.ServerDockerfile, Context: "dist"},
		image.Target{Name: image.TargetServerCover, Dockerfile: image.ServerDockerfile, Context: "dist-cover"},
		image.Target{Name: image.TargetWorker, Dockerfile: image.WorkerDockerfile, Context: "dist"},
		image.Target{Name: image.TargetWorkerCover, Dockerfile: image.WorkerDockerfile, Context: "dist-cover"},
	)
	for _, kind := range runnerimage.Kinds {
		dir := runnerimage.Directory + "/" + image.RunnerPrefix + kind
		want = append(want, image.Target{Name: image.RunnerPrefix + kind, Dockerfile: dir + "/Dockerfile", Context: dir})
	}
	if !slices.Equal(got, want) {
		t.Errorf("Targets =\n%+v\nwant\n%+v", got, want)
	}
	for _, target := range got {
		if _, err := repofiles.Read(t, target.Dockerfile); err != nil {
			t.Errorf("%s: %v", target.Name, err)
		}
	}
}

// A bake file Targets cannot evaluate fails naming the block and the
// attribute rather than listing fewer images; inherits and cwd:// resolve
// as bake resolves them.
func TestUnitTargetsRefuseWhatTheyCannotEvaluate(t *testing.T) {
	t.Parallel()
	fixture := func(name string) string { return filepath.Join("testdata", "targets", name) }
	for name, want := range map[string]string{
		"two-key-matrix":     `target "runner": matrix`,
		"non-literal-matrix": `target "runner": matrix`,
		"function-call":      `target "server": dockerfile`,
	} {
		if got, err := image.Targets(fixture(name)); !errors.Is(err, image.ErrImage) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: Targets = %+v, %v; want an error naming %s", name, got, err, want)
		}
	}
	got, err := image.Targets(fixture("inherits"))
	if err != nil {
		t.Fatal(err)
	}
	want := []image.Target{
		{Name: "app", Dockerfile: "deploy/app.Dockerfile", Context: "dist"},
		{Name: "app-debug", Dockerfile: "deploy/app.Dockerfile", Context: "dist-debug"},
		{Name: "plain", Dockerfile: "deploy/plain/build/Dockerfile", Context: "deploy/plain"},
		{Name: "runner-one", Dockerfile: "deploy/runner-one/Dockerfile", Context: "deploy/runner-one"},
		{Name: "runner-two", Dockerfile: "deploy/runner-two/Dockerfile", Context: "deploy/runner-two"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Targets =\n%+v\nwant\n%+v", got, want)
	}
}

// Every other bake file Targets cannot evaluate fails too, naming what it
// could not read, and a target that sets no context builds from the root.
func TestUnitTargetsRefuseAnyBlockTheyCannotResolve(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ src, want string }{
		"unparsable":          {`target "x" {`, "docker-bake.hcl"},
		"variable default":    {`variable "V" { default = upper("x") }`, `variable "V": default`},
		"matrix without name": {`target "r" { matrix = { k = ["a"] } }`, `target "r" has a matrix and no name`},
		"matrix not object":   {`target "r" { matrix = ["a"] }`, `target "r": matrix: not an object of one key`},
		"matrix value":        {`target "r" { matrix = { k = "a" } }`, `target "r": matrix: k is not a list`},
		"matrix number":       {`target "r" { matrix = { k = [1] } }`, `target "r": matrix: k holds a value that is not a string literal`},
		"name not string":     {"target \"r\" {\n  name = [\"x\"]\n  matrix = { k = [\"a\"] }\n}", `target "r": name: not a string`},
		"unknown parent":      {`target "a" { inherits = ["b"] }`, `target "a": inherits: no target "b"`},
		"parent not a name":   {`target "a" { inherits = [1] }`, `target "a": inherits: not a list of target names`},
		"inherits not list":   {`target "a" { inherits = "b" }`, `target "a": inherits: not a list of target names`},
		"cycle":               {"target \"a\" { inherits = [\"b\"] }\ntarget \"b\" { inherits = [\"a\"] }", `inherits: a cycle`},
		"undefined variable":  {`target "a" { context = NOPE }`, `target "a": context`},
	} {
		root := t.TempDir()
		write(t, root, c.src)
		if got, err := image.Targets(root); !errors.Is(err, image.ErrImage) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: Targets = %+v, %v; want an error naming %s", name, got, err, c.want)
		}
	}
	if _, err := image.Targets(t.TempDir()); !errors.Is(err, image.ErrImage) {
		t.Errorf("a missing bake file: %v", err)
	}
	root := t.TempDir()
	write(t, root, `target "bare" {}`)
	if got, err := image.Targets(root); err != nil || !slices.Equal(got, []image.Target{{Name: "bare", Dockerfile: "Dockerfile", Context: "."}}) {
		t.Errorf("a bare target: %+v, %v", got, err)
	}
}

// write writes src as the bake file below root.
func write(t *testing.T, root, src string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(image.BakeFile))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
}
