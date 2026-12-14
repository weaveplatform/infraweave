package image

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// GoCoverDir is the GOCOVERDIR of a -cover image: the cover stage of
// both Dockerfiles sets it, and what copies a stopped container's
// counters out reads it.
const GoCoverDir = "/tmp"

// ErrImage is returned for an image that cannot be built or recorded, and
// for settings that name none.
var ErrImage = errors.New("image")

// BakeFile declares every image, relative to the repository root.
const BakeFile = "deploy/docker-bake.hcl"

// The bake file's targets: each image, and each image built from the
// -cover binaries.
const (
	TargetServer      = "server"
	TargetServerCover = "server-cover"
	TargetWorker      = "worker"
	TargetWorkerCover = "worker-cover"
)

// recipeVariables are the bake variables that carry each target's recipe.
var recipeVariables = map[string]string{
	TargetServer: "BAKE_RECIPE_SERVER", TargetServerCover: "BAKE_RECIPE_SERVER_COVER",
	TargetWorker: "BAKE_RECIPE_WORKER", TargetWorkerCover: "BAKE_RECIPE_WORKER_COVER",
}

// coverTargets are the targets built from the -cover binaries.
var coverTargets = []string{TargetServerCover, TargetWorkerCover}

// RunnerPrefix starts the name of each runner image's target, runner-<kind>,
// which the bake file's runner matrix generates; runner alone is the group
// of them all.
const RunnerPrefix = "runner-"

// runnerRecipeVariable carries the runner images' recipe, which every
// runner target shares.
const runnerRecipeVariable = "BAKE_RECIPE_RUNNER"

// Platforms are the platforms every image is built for; a load names one.
var Platforms = []string{"linux/amd64", "linux/arm64"}

// queryBound bounds the commands that only read: git rev-parse, bake
// --print and docker image inspect.
const queryBound = time.Minute

// BakeSettings are what bake builds and where it puts it. The keys are
// the bake command's flags; the targets are its arguments.
type BakeSettings struct {
	// Targets are the bake targets or groups to build.
	Targets []string `mapstructure:"-"`
	// Version is the images' org.opencontainers.image.version label, and
	// Tag their tag, the version when empty.
	Version string `mapstructure:"version"`
	Tag     string `mapstructure:"tag"`
	// Registry replaces the bake file's registry, ghcr.io/weaveplatform,
	// when set.
	Registry string `mapstructure:"registry"`
	// Binaries and CoverBinaries are the directories of the release and
	// -cover binaries and their SHA256SUMS, relative to the repository
	// root or absolute.
	Binaries      string `mapstructure:"binaries"`
	CoverBinaries string `mapstructure:"cover-binaries"`
	// Platform is the one platform to build, linux/amd64 or linux/arm64;
	// empty is every platform a target names.
	Platform string `mapstructure:"platform"`
	// Load loads the images into the Docker daemon, and Push pushes them
	// with provenance and an SBOM. Exactly one is set.
	Load bool `mapstructure:"load"`
	Push bool `mapstructure:"push"`
	// Labels are added to every target's labels.
	Labels map[string]string `mapstructure:"label"`
	// ImagesFile, when set, is where images.json is written.
	ImagesFile string `mapstructure:"images-file"`
	// Bound is how long the build may run; zero is unbounded.
	Bound time.Duration `mapstructure:"bound"`
	// RunnerRecipe is the runner images' recipe, their io.infraweave.recipe
	// label, which a runner target needs.
	RunnerRecipe string `mapstructure:"-"`
	// Contexts replace the build context of the targets they name with an
	// absolute directory, such as a runner image rendered for another tool
	// version.
	Contexts map[string]string `mapstructure:"-"`
}

// BakeTarget is one target as bake resolves it.
type BakeTarget struct {
	Context    string            `json:"context"`
	Dockerfile string            `json:"dockerfile"`
	Stage      string            `json:"target"`
	Tags       []string          `json:"tags"`
	Platforms  []string          `json:"platforms"`
	Labels     map[string]string `json:"labels"`
	Args       map[string]string `json:"args"`
}

// Definition is what docker buildx bake --print prints: every target the
// names it was given resolve to, groups expanded.
type Definition struct {
	Target map[string]BakeTarget `json:"target"`
}

// Print resolves targets in the bake file with env as the environment
// bake reads its variables from. A name the file does not declare fails
// with bake's own error.
func Print(ctx context.Context, t Tools, env []string, targets ...string) (Definition, error) {
	out, err := t.output(ctx, queryBound, t.Docker, env,
		append([]string{"buildx", "bake", "--file", BakeFile, "--print"}, targets...)...)
	if err != nil {
		return Definition{}, err
	}
	var def Definition
	if err := json.Unmarshal(out, &def); err != nil {
		return Definition{}, fmt.Errorf("%w: docker buildx bake --print: %w", ErrImage, err)
	}
	if len(def.Target) == 0 {
		return Definition{}, fmt.Errorf("%w: docker buildx bake --print resolved no target", ErrImage)
	}
	return def, nil
}

// Bake builds s.Targets from the bake file and returns, and writes to
// s.ImagesFile when set, what it built.
func Bake(ctx context.Context, t Tools, s BakeSettings) (Images, error) {
	if err := s.check(); err != nil {
		return Images{}, err
	}
	out, err := t.output(ctx, queryBound, t.Git, nil, "rev-parse", "HEAD")
	if err != nil {
		return Images{}, err
	}
	revision := strings.TrimSpace(string(out))
	recipes := map[string]string{}
	if err := s.recipes(t.Root, recipes, s.Targets); err != nil {
		return Images{}, err
	}
	def, err := Print(ctx, t, s.environment(t, revision, recipes), s.Targets...)
	if err != nil {
		return Images{}, err
	}
	names := slices.Sorted(maps.Keys(def.Target))
	if s.RunnerRecipe == "" {
		if i := slices.IndexFunc(names, func(n string) bool { return strings.HasPrefix(n, RunnerPrefix) }); i >= 0 {
			return Images{}, fmt.Errorf("%w: target %s needs the runner images' recipe", ErrImage, names[i])
		}
	}
	// A group, such as cover, names targets the arguments did not.
	if err := s.recipes(t.Root, recipes, names); err != nil {
		return Images{}, err
	}
	metadata, err := os.CreateTemp("", "infraweave-bake-*.json")
	if err != nil {
		return Images{}, fmt.Errorf("%w: metadata file: %w", ErrImage, err)
	}
	_ = metadata.Close()
	defer func() { _ = os.Remove(metadata.Name()) }()
	if err := s.build(ctx, t, s.environment(t, revision, recipes), def, names, metadata.Name()); err != nil {
		return Images{}, err
	}
	im, err := s.record(ctx, t, def, names, metadata.Name())
	if err != nil {
		return Images{}, err
	}
	if s.ImagesFile != "" {
		if err := im.Write(s.ImagesFile); err != nil {
			return Images{}, err
		}
	}
	return im, nil
}

// check refuses settings that name no build: no target, both or neither
// of load and push, a load of every platform, or a platform no image is
// built for.
func (s BakeSettings) check() error {
	switch {
	case len(s.Targets) == 0:
		return fmt.Errorf("%w: name at least one target of %s", ErrImage, BakeFile)
	case s.Load == s.Push:
		return fmt.Errorf("%w: name exactly one of --load and --push", ErrImage)
	case s.Load && s.Platform == "":
		return fmt.Errorf("%w: load one platform into the daemon at a time: name --platform", ErrImage)
	case s.Platform != "" && !slices.Contains(Platforms, s.Platform):
		return fmt.Errorf("%w: --platform %s is none of %s", ErrImage, s.Platform, strings.Join(Platforms, ", "))
	case s.Version == "" || s.Binaries == "" || s.CoverBinaries == "":
		return fmt.Errorf("%w: --version, --binaries and --cover-binaries need a value", ErrImage)
	}
	return nil
}

// recipes adds to recipes the recipe of each of names that is a server
// or worker target and has none yet.
func (s BakeSettings) recipes(root string, recipes map[string]string, names []string) error {
	for _, name := range names {
		if _, ok := recipeVariables[name]; !ok || recipes[name] != "" {
			continue
		}
		binaries := s.Binaries
		if slices.Contains(coverTargets, name) {
			binaries = s.CoverBinaries
		}
		r, err := TargetRecipe(root, name, binaries)
		if err != nil {
			return err
		}
		recipes[name] = r
	}
	return nil
}

// environment is t's environment followed by the bake variables bake
// cannot compute, which therefore win.
func (s BakeSettings) environment(t Tools, revision string, recipes map[string]string) []string {
	tag := s.Tag
	if tag == "" {
		tag = s.Version
	}
	env := append(t.environ(), "BAKE_VERSION="+s.Version, "BAKE_TAG="+tag)
	if s.Registry != "" {
		env = append(env, "BAKE_REGISTRY="+s.Registry)
	}
	env = append(env, "BAKE_REVISION="+revision, "BAKE_BINARIES="+s.Binaries, "BAKE_COVER_BINARIES="+s.CoverBinaries)
	if s.RunnerRecipe != "" {
		env = append(env, runnerRecipeVariable+"="+s.RunnerRecipe)
	}
	for _, name := range slices.Sorted(maps.Keys(recipes)) {
		env = append(env, recipeVariables[name]+"="+recipes[name])
	}
	return env
}

// build runs bake for names, writing its metadata to metadata and its
// output to t.Stderr.
func (s BakeSettings) build(ctx context.Context, t Tools, env []string, def Definition, names []string, metadata string) error {
	args := []string{"buildx", "bake", "--file", BakeFile, "--metadata-file", metadata}
	if s.Platform != "" {
		args = append(args, "--set=*.platform="+s.Platform)
	}
	if s.Load {
		args = append(args, "--load")
	} else {
		args = append(args, "--push", "--provenance=mode=max", "--sbom=true")
	}
	for _, name := range names {
		for _, key := range slices.Sorted(maps.Keys(s.Labels)) {
			args = append(args, "--set="+name+".labels."+key+"="+s.Labels[key])
		}
	}
	args = append(args, allowed(t.Root, def, names)...)
	for _, name := range slices.Sorted(maps.Keys(s.Contexts)) {
		args = append(args, "--set="+name+".context="+s.Contexts[name], "--allow=fs.read="+s.Contexts[name])
	}
	args = append(args, names...)
	var log bytes.Buffer
	stderr := io.MultiWriter(t.stderr(), &log)
	err := command.Run(ctx, t.Runner, command.Spec{
		Path: t.Docker, Args: args, Dir: t.Root, Env: env, Stdout: stderr, Stderr: stderr,
		Bound: s.Bound, Label: "docker buildx bake", Progress: t.Progress, Where: t.Where,
	})
	if err != nil {
		return fmt.Errorf("%w: docker buildx bake: %w%s", ErrImage, err, tail(log.String()))
	}
	return nil
}

// allowed are the --allow=fs.read flags of the build contexts outside
// root, which buildx refuses to read without them. A context below root
// needs none, so a buildx older than the flag still builds one.
func allowed(root string, def Definition, names []string) []string {
	var dirs []string
	for _, name := range names {
		dir := filepath.Clean(within(root, def.Target[name].Context))
		if rel, err := filepath.Rel(root, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs)
	flags := make([]string, 0, len(dirs))
	for _, d := range dirs {
		flags = append(flags, "--allow=fs.read="+d)
	}
	return flags
}

// record is what bake built of names: after a push, each repository
// pinned by the index digest bake's metadata records; after a load, the
// image ID the daemon holds under the target's first tag.
func (s BakeSettings) record(ctx context.Context, t Tools, def Definition, names []string, metadata string) (Images, error) {
	var pushed map[string]json.RawMessage
	if s.Push {
		raw, err := os.ReadFile(metadata) //nolint:gosec // the metadata file Bake created
		if err == nil {
			err = json.Unmarshal(raw, &pushed)
		}
		if err != nil {
			return Images{}, fmt.Errorf("%w: bake's metadata: %w", ErrImage, err)
		}
	}
	im := Images{Schema: ImagesSchema, Images: map[string]string{}}
	for _, name := range names {
		target := def.Target[name]
		if len(target.Tags) == 0 {
			return Images{}, fmt.Errorf("%w: target %s has no tag", ErrImage, name)
		}
		var value string
		if s.Push {
			var m struct {
				Digest string `json:"containerimage.digest"` //nolint:tagliatelle // the key bake's metadata file uses
			}
			_ = json.Unmarshal(pushed[name], &m)
			value = repository(target.Tags[0]) + "@" + m.Digest
		} else {
			out, err := t.output(ctx, queryBound, t.Docker, nil, "image", "inspect", "--format", "{{.Id}}", target.Tags[0])
			if err != nil {
				return Images{}, err
			}
			value = strings.TrimSpace(string(out))
		}
		if !validImage(value) {
			return Images{}, fmt.Errorf("%w: target %s built %q, neither an image ID nor a reference pinned by digest", ErrImage, name, value)
		}
		im.Images[name] = value
	}
	return im, nil
}

// repository is ref without its tag.
func repository(ref string) string {
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		return ref[:i]
	}
	return ref
}

func (t Tools) environ() []string {
	if t.Environ == nil {
		return os.Environ()
	}
	return t.Environ()
}

func (t Tools) stderr() io.Writer {
	if t.Stderr == nil {
		return io.Discard
	}
	return t.Stderr
}
