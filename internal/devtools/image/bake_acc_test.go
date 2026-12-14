package image

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// TestAccBakeFileDeclaresTheServerAndWorkerImages resolves the four
// targets of the bake file with the real docker buildx bake --print, with
// its defaults and with the registry and tag a check build sets.
func TestAccBakeFileDeclaresTheServerAndWorkerImages(t *testing.T) {
	env := bakeEnvironment(t, BakeFile, ServerDockerfile, WorkerDockerfile)
	tools := DefaultTools(repofiles.Root(t))
	targets := []string{TargetServer, TargetServerCover, TargetWorker, TargetWorkerCover}
	type want struct{ dockerfile, stage, context, repository, suffix string }
	wants := map[string]want{
		TargetServer:      {"cwd://" + ServerDockerfile, "release", "dist", "infraweave", ""},
		TargetServerCover: {"cwd://" + ServerDockerfile, "cover", "dist-cover", "infraweave", "-cover"},
		TargetWorker:      {"cwd://" + WorkerDockerfile, "release", "dist", "infraweave-worker", ""},
		TargetWorkerCover: {"cwd://" + WorkerDockerfile, "cover", "dist-cover", "infraweave-worker", "-cover"},
	}
	for _, c := range []struct {
		name          string
		env           []string
		registry, tag string
	}{
		{"defaults", env, "ghcr.io/weaveplatform", "0.0.0-dev"},
		{"check build", append(slices.Clone(env), "BAKE_REGISTRY=infraweave.test", "BAKE_TAG=x"), "infraweave.test", "x"},
	} {
		t.Run(c.name, func(t *testing.T) {
			def, err := Print(t.Context(), tools, c.env, targets...)
			if err != nil {
				t.Fatal(err)
			}
			if len(def.Target) != len(targets) {
				t.Errorf("bake resolved %d targets; want %d", len(def.Target), len(targets))
			}
			for name, w := range wants {
				got := def.Target[name]
				tag := c.registry + "/" + w.repository + ":" + c.tag + w.suffix
				if got.Dockerfile != w.dockerfile || got.Stage != w.stage || got.Context != w.context {
					t.Errorf("%s: dockerfile %s, stage %s, context %s; want %s, %s, %s",
						name, got.Dockerfile, got.Stage, got.Context, w.dockerfile, w.stage, w.context)
				}
				if !slices.Equal(got.Platforms, Platforms) {
					t.Errorf("%s: platforms %v; want %v", name, got.Platforms, Platforms)
				}
				if !slices.Equal(got.Tags, []string{tag}) {
					t.Errorf("%s: tags %v; want %s", name, got.Tags, tag)
				}
				if got.Labels["org.opencontainers.image.title"] != w.repository ||
					got.Labels["org.opencontainers.image.source"] != "https://github.com/weaveplatform/infraweave" {
					t.Errorf("%s: labels %v", name, got.Labels)
				}
			}
		})
	}
}

// TestAccBakeFileDeclaresTheRunnerImages resolves the bake file's runner
// group with the real docker buildx bake --print: the five targets its
// matrix generates, each built from its own directory below deploy/images
// with the pins rendered into its Dockerfile, so no args, and labelled
// with nothing but the recipe and the revision.
func TestAccBakeFileDeclaresTheRunnerImages(t *testing.T) {
	env := bakeEnvironment(t, BakeFile)
	def, err := Print(t.Context(), DefaultTools(repofiles.Root(t)), env, "runner")
	if err != nil {
		t.Fatal(err)
	}
	kinds := []string{"terraform", "opentofu", "pulumi", "ansible", "test-support"}
	want := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		want = append(want, RunnerPrefix+kind)
	}
	if got := slices.Sorted(maps.Keys(def.Target)); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		t.Fatalf("runner resolves %v; want %v", got, want)
	}
	for _, kind := range kinds {
		got := def.Target[RunnerPrefix+kind]
		if got.Context != "deploy/images/runner-"+kind || got.Dockerfile != "Dockerfile" || got.Stage != "" {
			t.Errorf("%s: context %s, dockerfile %s, stage %q", kind, got.Context, got.Dockerfile, got.Stage)
		}
		if !slices.Equal(got.Platforms, Platforms) {
			t.Errorf("%s: platforms %v; want %v", kind, got.Platforms, Platforms)
		}
		if len(got.Args) != 0 {
			t.Errorf("%s: args %v; want none", kind, got.Args)
		}
		if tag := "ghcr.io/weaveplatform/infraweave-runner-" + kind + ":0.0.0-dev"; !slices.Equal(got.Tags, []string{tag}) {
			t.Errorf("%s: tags %v; want %s", kind, got.Tags, tag)
		}
		if labels := map[string]string{"io.infraweave.recipe": "", "org.opencontainers.image.revision": ""}; !maps.Equal(got.Labels, labels) {
			t.Errorf("%s: labels %v; want %v", kind, got.Labels, labels)
		}
	}
}

// bakeEnvironment is the process's environment without its BAKE_*
// variables, so the bake file's defaults apply, after reading files: bake
// reads them in its own process, which Go's test cache does not see, and
// reading them here makes a change to any of them run the test again. It
// skips the test when no Docker daemon answers and the run does not
// require one.
func bakeEnvironment(t *testing.T, files ...string) []string {
	t.Helper()
	if err := deps.DockerReachable(t.Context()); err != nil {
		if os.Getenv(acceptancerun.EnvRequireDocker) == "1" {
			t.Fatalf("%s=1, and no Docker daemon answers: %v", acceptancerun.EnvRequireDocker, err)
		}
		t.Skipf("docker buildx bake needs Docker: %v", err)
	}
	for _, file := range files {
		if _, err := repofiles.Read(t, file); err != nil {
			t.Fatal(err)
		}
	}
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "BAKE_") {
			env = append(env, kv)
		}
	}
	return env
}
