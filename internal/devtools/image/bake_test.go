package image

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func TestUnitBakeSetsTheVariablesBakeCannotCompute(t *testing.T) {
	f := newFixture(t)
	s := settings(TargetServer, TargetWorkerCover)
	s.Registry = "infraweave.test"
	if _, err := Bake(t.Context(), f.t, s); err != nil {
		t.Fatal(err)
	}
	server, err := TargetRecipe(f.root, TargetServer, "dist")
	if err != nil {
		t.Fatal(err)
	}
	workerCover, err := TargetRecipe(f.root, TargetWorkerCover, "dist-cover")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range f.h.ran("docker buildx bake") {
		env := environment(c.env)
		for name, want := range map[string]string{
			"PATH": "/bin", "BAKE_VERSION": "0.0.0-check", "BAKE_TAG": "0.0.0-check", "BAKE_REGISTRY": "infraweave.test",
			"BAKE_REVISION": revision, "BAKE_BINARIES": "dist", "BAKE_COVER_BINARIES": "dist-cover",
			"BAKE_RECIPE_SERVER": server, "BAKE_RECIPE_WORKER_COVER": workerCover,
		} {
			if env[name] != want {
				t.Errorf("%s: %s = %q; want %q", c.line(), name, env[name], want)
			}
		}
		for _, unset := range []string{"BAKE_RECIPE_WORKER", "BAKE_RECIPE_SERVER_COVER"} {
			if _, ok := env[unset]; ok {
				t.Errorf("%s: %s is set for a target not built", c.line(), unset)
			}
		}
	}
	if server == workerCover || !strings.HasPrefix(server, "sha256:") {
		t.Errorf("recipes %s and %s", server, workerCover)
	}

	f = newFixture(t)
	s = settings(TargetWorker)
	s.Tag = "check-amd64"
	if _, err := Bake(t.Context(), f.t, s); err != nil {
		t.Fatal(err)
	}
	env := environment(f.h.build(t).env)
	if _, ok := env["BAKE_REGISTRY"]; ok || env["BAKE_TAG"] != "check-amd64" {
		t.Errorf("no registry and tag check-amd64 set BAKE_REGISTRY %q and BAKE_TAG %q", env["BAKE_REGISTRY"], env["BAKE_TAG"])
	}
}

func TestUnitBakePushesWithProvenanceAndSBOMAndRecordsTheIndexDigest(t *testing.T) {
	f := newFixture(t)
	s := settings(TargetServer, TargetWorker)
	s.Load, s.Push, s.Platform, s.Version = false, true, "", "1.2.3"
	s.ImagesFile = filepath.Join(t.TempDir(), "images.json")
	im, err := Bake(t.Context(), f.t, s)
	if err != nil {
		t.Fatal(err)
	}
	args := f.h.build(t).args
	for _, want := range []string{"--push", "--provenance=mode=max", "--sbom=true"} {
		if !slices.Contains(args, want) {
			t.Errorf("bake %v lacks %s", args, want)
		}
	}
	for _, refused := range []string{"--load", "--set=*.platform="} {
		if slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, refused) }) {
			t.Errorf("a push of every platform passed %s: %v", refused, args)
		}
	}
	digest := "@sha256:" + strings.Repeat("d", 64)
	want := map[string]string{
		TargetServer: "ghcr.io/weaveplatform/infraweave" + digest,
		TargetWorker: "ghcr.io/weaveplatform/infraweave-worker" + digest,
	}
	if im.Schema != ImagesSchema || !maps.Equal(im.Images, want) {
		t.Errorf("images = %+v; want %v", im, want)
	}
	read, err := ReadImages(s.ImagesFile)
	if err != nil || !maps.Equal(read.Images, want) {
		t.Errorf("images.json = %+v, %v", read, err)
	}
	if len(f.h.ran("docker image inspect")) != 0 {
		t.Error("a push inspected the daemon's images")
	}

	f = newFixture(t)
	f.h.digest = "sha256:short"
	if _, err := Bake(t.Context(), f.t, s); err == nil || !strings.Contains(err.Error(), "neither an image ID nor a reference pinned by digest") {
		t.Errorf("a malformed digest: %v", err)
	}
}

func TestUnitBakeLoadsOnePlatformAndRecordsTheImageID(t *testing.T) {
	f := newFixture(t)
	s := settings(TargetWorker)
	s.Platform, s.Registry, s.Tag = "linux/arm64", "infraweave.test", "check-arm64"
	im, err := Bake(t.Context(), f.t, s)
	if err != nil {
		t.Fatal(err)
	}
	args := f.h.build(t).args
	for _, want := range []string{"--load", "--set=*.platform=linux/arm64"} {
		if !slices.Contains(args, want) {
			t.Errorf("bake %v lacks %s", args, want)
		}
	}
	if slices.Contains(args, "--push") || slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--provenance") }) {
		t.Errorf("a load pushed or attested: %v", args)
	}
	inspect := f.h.ran("docker image inspect")
	if len(inspect) != 1 || inspect[0].args[len(inspect[0].args)-1] != "infraweave.test/infraweave-worker:check-arm64" {
		t.Errorf("docker image inspect calls %v", inspect)
	}
	if want := "sha256:" + strings.Repeat("c", 64); im.Images[TargetWorker] != want {
		t.Errorf("images = %v; want worker %s", im.Images, want)
	}
	if !strings.Contains(f.stderr.String(), "#1 building") {
		t.Errorf("bake's output did not reach standard error: %q", f.stderr.String())
	}

	f = newFixture(t)
	f.h.id = "not-an-id"
	if _, err := Bake(t.Context(), f.t, s); err == nil {
		t.Error("an image ID that is no digest passed")
	}
	f = newFixture(t)
	f.h.fail = "docker image inspect"
	if _, err := Bake(t.Context(), f.t, s); err == nil || !strings.Contains(err.Error(), "docker image inspect") {
		t.Errorf("a failed inspect: %v", err)
	}
}

func TestUnitBakeRefusesLoadingBothPlatforms(t *testing.T) {
	f := newFixture(t)
	s := settings(TargetServer)
	s.Platform = ""
	if _, err := Bake(t.Context(), f.t, s); err == nil || !strings.Contains(err.Error(), "load one platform into the daemon at a time") {
		t.Errorf("a load of every platform: %v", err)
	}
	for _, platform := range []string{"linux/amd64,linux/arm64", "linux/s390x"} {
		s.Platform = platform
		if _, err := Bake(t.Context(), f.t, s); err == nil || !strings.Contains(err.Error(), "is none of linux/amd64, linux/arm64") {
			t.Errorf("platform %s: %v", platform, err)
		}
	}
	if len(f.h.calls) != 0 {
		t.Errorf("a refused build ran %v", f.h.calls)
	}
}

func TestUnitBakeRefusesBothOrNeitherOfLoadAndPush(t *testing.T) {
	f := newFixture(t)
	for _, both := range []bool{true, false} {
		s := settings(TargetWorker)
		s.Load, s.Push = both, both
		if _, err := Bake(t.Context(), f.t, s); err == nil || !strings.Contains(err.Error(), "name exactly one of --load and --push") {
			t.Errorf("load and push both %v: %v", both, err)
		}
	}
	if _, err := Bake(t.Context(), f.t, settings()); err == nil || !strings.Contains(err.Error(), "name at least one target") {
		t.Errorf("no target: %v", err)
	}
	s := settings(TargetWorker)
	s.Version = ""
	if _, err := Bake(t.Context(), f.t, s); err == nil || !strings.Contains(err.Error(), "need a value") {
		t.Errorf("no version: %v", err)
	}
	if len(f.h.calls) != 0 {
		t.Errorf("a refused build ran %v", f.h.calls)
	}
}

func TestUnitBakeAllowsAContextOutsideTheRepository(t *testing.T) {
	f := newFixture(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, Sums), []byte("cccc  infraweave-linux-amd64\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := settings(TargetServer, TargetServerCover, TargetWorkerCover)
	s.CoverBinaries = outside
	if _, err := Bake(t.Context(), f.t, s); err != nil {
		t.Fatal(err)
	}
	var allows []string
	for _, a := range f.h.build(t).args {
		if strings.HasPrefix(a, "--allow") {
			allows = append(allows, a)
		}
	}
	if want := []string{"--allow=fs.read=" + filepath.Clean(outside)}; !slices.Equal(allows, want) {
		t.Errorf("allows = %v; want %v", allows, want)
	}
	recipe, err := TargetRecipe(f.root, TargetServerCover, outside)
	if err != nil {
		t.Fatal(err)
	}
	if env := environment(f.h.build(t).env); env["BAKE_RECIPE_SERVER_COVER"] != recipe || env["BAKE_COVER_BINARIES"] != outside {
		t.Errorf("the cover recipe %q from %q; want %q", env["BAKE_RECIPE_SERVER_COVER"], env["BAKE_COVER_BINARIES"], recipe)
	}

	f = newFixture(t)
	if _, err := Bake(t.Context(), f.t, settings(TargetServer)); err != nil {
		t.Fatal(err)
	}
	if args := f.h.build(t).args; slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--allow") }) {
		t.Errorf("a context below the root was allowed: %v", args)
	}
}

func TestUnitBakeLabelsEveryTarget(t *testing.T) {
	f := newFixture(t)
	s := settings("cover")
	s.Labels = map[string]string{"io.infraweave.owner": "run-1", "a": "b=c"}
	im, err := Bake(t.Context(), f.t, s)
	if err != nil {
		t.Fatal(err)
	}
	var sets []string
	args := f.h.build(t).args
	for _, a := range args {
		if strings.HasPrefix(a, "--set=") && !strings.HasPrefix(a, "--set=*.") {
			sets = append(sets, a)
		}
	}
	want := []string{
		"--set=server-cover.labels.a=b=c", "--set=server-cover.labels.io.infraweave.owner=run-1",
		"--set=worker-cover.labels.a=b=c", "--set=worker-cover.labels.io.infraweave.owner=run-1",
	}
	if !slices.Equal(sets, want) {
		t.Errorf("label overrides = %v; want %v", sets, want)
	}
	if got := args[len(args)-2:]; !slices.Equal(got, []string{TargetServerCover, TargetWorkerCover}) {
		t.Errorf("bake built %v; want the group's targets", got)
	}
	env := environment(f.h.build(t).env)
	if env["BAKE_RECIPE_SERVER_COVER"] == "" || env["BAKE_RECIPE_WORKER_COVER"] == "" {
		t.Errorf("a group's targets have no recipes: %v", env)
	}
	if len(im.Images) != 2 {
		t.Errorf("images = %v", im.Images)
	}
}

func TestUnitBakeNamesTheMissingBinaries(t *testing.T) {
	f := newFixture(t)
	missing := filepath.Join(t.TempDir(), "nothing")
	s := settings(TargetWorker)
	s.Binaries = missing
	_, err := Bake(t.Context(), f.t, s)
	if err == nil || !strings.Contains(err.Error(), missing) || !strings.Contains(err.Error(), "run infraweave-image binaries first") {
		t.Errorf("missing binaries: %v", err)
	}
	if len(f.h.ran("docker")) != 0 {
		t.Errorf("bake ran without binaries: %v", f.h.calls)
	}

	f = newFixture(t)
	if err := os.Remove(filepath.Join(f.root, "dist-cover", Sums)); err != nil {
		t.Fatal(err)
	}
	if _, err := Bake(t.Context(), f.t, settings("cover")); err == nil || !strings.Contains(err.Error(), "dist-cover") {
		t.Errorf("a group without its binaries: %v", err)
	}
}

func TestUnitBakeFailsNamingTheFailedCommand(t *testing.T) {
	for verb, want := range map[string]string{
		"git rev-parse":              "git rev-parse",
		"docker buildx bake --print": "docker buildx bake",
		"docker buildx bake":         "docker buildx bake",
	} {
		t.Run(verb, func(t *testing.T) {
			f := newFixture(t)
			f.h.fail = verb
			_, err := Bake(t.Context(), f.t, settings(TargetWorker))
			if !errors.Is(err, ErrImage) || !errors.Is(err, command.ErrExit) ||
				!strings.Contains(err.Error(), want+": ") || !strings.Contains(err.Error(), verb+": the fake failed") {
				t.Errorf("err = %v", err)
			}
		})
	}
	f := newFixture(t)
	f.h.print = "not JSON"
	if _, err := Bake(t.Context(), f.t, settings(TargetWorker)); err == nil || !strings.Contains(err.Error(), "--print") {
		t.Errorf("unreadable --print: %v", err)
	}
	f.h.print = `{"target":{}}`
	if _, err := Bake(t.Context(), f.t, settings(TargetWorker)); err == nil || !strings.Contains(err.Error(), "resolved no target") {
		t.Errorf("no target resolved: %v", err)
	}
	f.h.print = `{"target":{"worker":{"context":"dist"}}}`
	if _, err := Bake(t.Context(), f.t, settings(TargetWorker)); err == nil || !strings.Contains(err.Error(), "has no tag") {
		t.Errorf("a target without a tag: %v", err)
	}
	f = newFixture(t)
	if err := os.Remove(filepath.Join(f.root, filepath.FromSlash(WorkerDockerfile))); err != nil {
		t.Fatal(err)
	}
	if _, err := Bake(t.Context(), f.t, settings(TargetWorker)); err == nil || !strings.Contains(err.Error(), "worker's recipe") {
		t.Errorf("no Dockerfile: %v", err)
	}
	f = newFixture(t)
	s := settings(TargetWorker)
	s.ImagesFile = filepath.Join(t.TempDir(), "missing", "images.json")
	if _, err := Bake(t.Context(), f.t, s); err == nil {
		t.Error("an unwritable images.json passed")
	}
	f = newFixture(t)
	s.Bound = time.Nanosecond
	f.t.Runner = slow{f.h}
	if _, err := Bake(t.Context(), f.t, s); err == nil {
		t.Error("a command that outlived its bound passed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Bake(ctx, newFixture(t).t, settings(TargetWorker)); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled bake: %v", err)
	}
}

func TestUnitPushedMetadataThatDoesNotDecodeFails(t *testing.T) {
	f := newFixture(t)
	s := settings(TargetWorker)
	s.Load, s.Push, s.Platform = false, true, ""
	f.t.Runner = emptyMetadata{f.h}
	if _, err := Bake(t.Context(), f.t, s); err == nil || !strings.Contains(err.Error(), "bake's metadata") {
		t.Errorf("empty metadata: %v", err)
	}
}

func TestUnitDefaultToolsRunOnPath(t *testing.T) {
	d := DefaultTools("/repo")
	if d.Root != "/repo" || d.Docker != "docker" || d.Go != "go" || d.Git != "git" || d.Helm != "helm" ||
		d.Environ == nil || d.Stdout != os.Stdout || d.Stderr != os.Stderr {
		t.Errorf("DefaultTools = %+v", d)
	}
	if _, ok := d.Runner.(command.Exec); !ok {
		t.Errorf("runner %T", d.Runner)
	}
	var bare Tools
	if len(bare.environ()) == 0 || bare.stderr() == nil {
		t.Error("tools without an environment or standard error")
	}
	if got := repository("localhost:5000/infraweave"); got != "localhost:5000/infraweave" {
		t.Errorf("repository of an untagged reference = %s", got)
	}
	if got := tail(strings.Repeat("x", keep+10)); len(got) != keep+4 || !strings.HasPrefix(got, "\n...") {
		t.Errorf("tail keeps %d bytes", len(got))
	}
}

// slow runs commands on h, but a build never exits until terminated.
type slow struct{ h *host }

func (sl slow) Start(s command.Spec) (command.Process, error) {
	if slices.Contains(s.Args, "--metadata-file") {
		return &process{done: make(chan struct{})}, nil
	}
	return sl.h.Start(s)
}

// emptyMetadata runs commands on h but leaves bake's metadata file empty.
type emptyMetadata struct{ h *host }

func (e emptyMetadata) Start(s command.Spec) (command.Process, error) {
	if i := slices.Index(s.Args, "--metadata-file"); i >= 0 {
		return done(nil), nil
	}
	return e.h.Start(s)
}

func TestUnitBakeOverridesARunnerContextAndAllowsIt(t *testing.T) {
	f := newFixture(t)
	s := settings(RunnerPrefix + "terraform")
	s.RunnerRecipe = strings.Repeat("9", 64)
	context := filepath.Join(t.TempDir(), "context")
	s.Contexts = map[string]string{RunnerPrefix + "terraform": context}
	if _, err := Bake(t.Context(), f.t, s); err != nil {
		t.Fatal(err)
	}
	build := f.h.build(t)
	for _, want := range []string{"--set=runner-terraform.context=" + context, "--allow=fs.read=" + context} {
		if !slices.Contains(build.args, want) {
			t.Errorf("bake %v lacks %s", build.args, want)
		}
	}
	if got := environment(build.env)["BAKE_RECIPE_RUNNER"]; got != s.RunnerRecipe {
		t.Errorf("BAKE_RECIPE_RUNNER = %q; want %s", got, s.RunnerRecipe)
	}

	f = newFixture(t)
	s = settings("runner")
	s.Load, s.Push, s.Platform = false, true, ""
	s.RunnerRecipe = strings.Repeat("9", 64)
	im, err := Bake(t.Context(), f.t, s)
	if err != nil {
		t.Fatal(err)
	}
	digest := "@sha256:" + strings.Repeat("d", 64)
	want := map[string]string{
		RunnerPrefix + "terraform":    "ghcr.io/weaveplatform/infraweave-runner-terraform" + digest,
		RunnerPrefix + "test-support": "ghcr.io/weaveplatform/infraweave-runner-test-support" + digest,
	}
	if !maps.Equal(im.Images, want) {
		t.Errorf("images %v; want %v", im.Images, want)
	}
	if args := f.h.build(t).args; slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, ".context=") }) {
		t.Errorf("a build without contexts overrode one: %v", args)
	}
}

func TestUnitBakeRefusesARunnerTargetWithoutItsRecipe(t *testing.T) {
	for _, target := range []string{RunnerPrefix + "pulumi", "runner"} {
		f := newFixture(t)
		_, err := Bake(t.Context(), f.t, settings(target))
		if err == nil || !strings.Contains(err.Error(), "needs the runner images' recipe") {
			t.Errorf("%s without a recipe: %v", target, err)
		}
		if len(f.h.ran("docker buildx bake")) != 1 {
			t.Errorf("%s: bake ran %v; want only --print", target, f.h.calls)
		}
	}
	f := newFixture(t)
	if _, err := Bake(t.Context(), f.t, settings(TargetWorker)); err != nil {
		t.Fatal(err)
	}
	if _, ok := environment(f.h.build(t).env)["BAKE_RECIPE_RUNNER"]; ok {
		t.Error("a worker build set BAKE_RECIPE_RUNNER")
	}
}

func TestUnitTheCoverStagesSetGoCoverDir(t *testing.T) {
	for _, file := range []string{ServerDockerfile, WorkerDockerfile} {
		raw, err := repofiles.Read(t, file)
		if err != nil {
			t.Fatal(err)
		}
		var inCover, set bool
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(line, "FROM "):
				inCover = line == "FROM base AS cover"
			case inCover && line == "ENV GOCOVERDIR="+GoCoverDir:
				set = true
			}
		}
		if !set {
			t.Errorf("%s: the cover stage does not set ENV GOCOVERDIR=%s", file, GoCoverDir)
		}
	}
}
