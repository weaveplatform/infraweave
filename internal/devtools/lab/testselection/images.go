package testselection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/image/runnerimage"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/graph"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/repo"
)

// The gate jobs that each build one kind of image.
const (
	serverImageJob     = "server-image"
	workerArtifactsJob = "worker-artifacts"
	runnerImagesJob    = "images"
)

// helmDir holds the worker chart, which the worker job packages with the
// image it builds.
const helmDir = "deploy/helm"

// imageToolDir is the main package of infraweave-image, which builds every
// image of the bake file: its sources and those of every package it links
// are an input of each.
const imageToolDir = "tools/infraweave-image"

// The runner images' inputs beyond each one's build context: the contract
// each image is held to, the programs the contract runs, and the tool
// versions, which one tool can ship in several images.
var (
	runnerContract = path.Join(runnerimage.Directory, "contract.sh")
	runnerTests    = path.Join(runnerimage.Directory, "tests")
	runnerVersions = path.Join(runnerimage.Directory, "versions.json")
)

// runnerImagesIgnored record or describe the runner images and build
// none, so none of them is a runner image's input; the lock is the worker
// image's, through its own row.
var runnerImagesIgnored = []string{
	image.RunnerLock, path.Join(runnerimage.Directory, "upstream.json"),
	path.Join(runnerimage.Directory, "README.md"), path.Join(runnerimage.Directory, "IMPLEMENTATION.md"),
}

// imageRow is one image a gate job builds on its own, named by its bake
// target, and what decides its content beyond the bake file and the
// image tool, which decide every image's.
type imageRow struct {
	target, job string
	// dockerfile makes the target's Dockerfile an input, and context every
	// path below its build context.
	dockerfile, context bool
	// binary is the main package the image copies: its sources and those
	// of every package it links are inputs.
	binary string
	// dirs and files are its other inputs.
	dirs, files []string
	// runner gives it the inputs every runner image shares: the contract,
	// its tests, versions.json beyond or without advancing its revision
	// and every other path the recipe hashes.
	runner bool
}

// imageRows are the images the gate jobs build, one row per target. The
// -cover targets have none: no gate job builds one alone, and the
// capability profiles that run them are selected through deployedCauses
// and their provisioned test infrastructure's package.
func imageRows() []imageRow {
	rows := make([]imageRow, 0, 2+len(runnerimage.Kinds))
	rows = append(rows,
		imageRow{target: image.TargetServer, job: serverImageJob, dockerfile: true, binary: serverBinaryDir},
		imageRow{
			target: image.TargetWorker, job: workerArtifactsJob, dockerfile: true, binary: serverBinaryDir,
			dirs: []string{helmDir}, files: []string{image.RunnerLock},
		},
	)
	for _, kind := range runnerimage.Kinds {
		rows = append(rows, imageRow{target: image.RunnerPrefix + kind, job: runnerImagesJob, context: true, runner: true})
	}
	return rows
}

// inputs are the files and directories of r whose change selects it, with
// t the target as the bake file declares it, or nil when the bake file no
// longer declares it.
func (r imageRow) inputs(t *image.Target) (files, dirs []string) {
	files = append(slices.Clone(r.files), image.BakeFile)
	dirs = slices.Clone(r.dirs)
	if t != nil && r.dockerfile {
		files = append(files, t.Dockerfile)
	}
	if t != nil && r.context {
		dirs = append(dirs, t.Context)
	}
	if r.runner {
		files = append(files, runnerContract)
		dirs = append(dirs, runnerTests)
	}
	return files, dirs
}

// images selects each image whose inputs changed: a path among its files
// or under its directories, a changed source of the main package it copies
// or of a package that links into it, the image tool, and for a runner
// image versions.json beyond or without advancing its revision and any
// other path the runner image recipe hashes. A selected runner image puts
// its candidates in the test selection's runner image matrix.
func (s *selected) images() error {
	targets := map[string]*image.Target{}
	for i := range s.in.targets {
		targets[s.in.targets[i].Name] = &s.in.targets[i]
	}
	tool := s.toolCauses([]string{imageToolDir})
	recipe, err := s.recipeCauses(targets)
	if err != nil {
		return err
	}
	binaries := map[string][]cause{}
	for _, row := range imageRows() {
		files, dirs := row.inputs(targets[row.target])
		var cs []cause
		for _, f := range s.in.changed {
			if row.runner && slices.Contains(runnerImagesIgnored, f) {
				continue
			}
			if listed(f, dirs, files) {
				cs = append(cs, cause{text: "changed " + f, files: []string{f}})
			}
		}
		if row.binary != "" {
			if _, ok := binaries[row.binary]; !ok {
				binaries[row.binary] = s.binaryCauses(row.binary)
			}
			cs = append(cs, binaries[row.binary]...)
		}
		if row.runner {
			cs = append(cs, s.in.versions...)
			cs = append(cs, recipe...)
		}
		cs = append(cs, tool...)
		if len(cs) > 0 {
			s.entry(&s.sel.Images, "image:", row.target, cs)
		}
	}
	return s.runnerMatrix()
}

// Rebuild is an image whose inputs a change touches: the bake target, the
// reasons the test selection would give for selecting it and the changed
// paths those reasons rest on, sorted.
type Rebuild struct {
	Target  string
	Reasons []string
	Paths   []string
}

// Rebuilt returns each image whose inputs changed from base to the
// checked-out commit, in the test selection's order, by the rule images
// selects them by: what decides an image's content is the same whether a
// gate job is to build it or a build of base is to stand in for one of
// HEAD. It reads no read map and applies no run-everything rule, which
// decide tests rather than images. A base the checkout lacks, an import
// graph that does not load and a bake file that does not list fail it,
// since naming no image would pass a build whose inputs nobody compared.
func (pl Selector) Rebuilt(ctx context.Context, base string) ([]Rebuild, error) {
	r, err := repo.Open(ctx, pl.Git, pl.Dir)
	if err != nil {
		return nil, fmt.Errorf("rebuilt images: %w", err)
	}
	targets, err := image.Targets(r.Root)
	if err != nil {
		return nil, fmt.Errorf("rebuilt images: %w", err)
	}
	g, err := graph.Load(ctx, pl.Go, r.Root)
	if err != nil {
		return nil, fmt.Errorf("rebuilt images: %w", err)
	}
	changed, err := r.Changed(ctx, base, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("rebuilt images: %w", err)
	}
	in := input{base: base, head: "HEAD", changed: changed.Paths, rootChanged: changed.Root, graph: g, root: r.Root, targets: targets}
	in.versions = versionsCauses(ctx, r, &in)
	s := &selected{
		in: in, sel: &Selection{Images: Section{Entries: []Entry{}}, causes: map[string][]cause{}},
		src: map[string][]string{}, own: map[string][]string{}, labPackages: map[string][]cause{},
	}
	s.changes()
	if err := s.images(); err != nil {
		return nil, fmt.Errorf("rebuilt images: %w", err)
	}
	var out []Rebuild
	for _, e := range s.sel.Images.Entries {
		var paths []string
		for _, c := range s.sel.causes["image:"+e.Name] {
			paths = append(paths, c.files...)
		}
		slices.Sort(paths)
		out = append(out, Rebuild{Target: e.Name, Reasons: e.Reasons, Paths: slices.Compact(paths)})
	}
	return out, nil
}

// binaryCauses is a cause for a changed source of the main package in dir
// and for each changed package it links.
func (s *selected) binaryCauses(dir string) []cause {
	bin := s.in.graph.InDir(dir)
	if bin == nil {
		return nil
	}
	var cs []cause
	if files, ok := s.src[bin.ImportPath]; ok {
		cs = append(cs, cause{text: "the image's binary " + bin.ImportPath + " changed", chain: []string{bin.ImportPath}, files: files})
	}
	return append(cs, s.linked(s.in.graph.Links(bin.ImportPath, false, nil), bin.ImportPath, "the image's binary links ")...)
}

// runnerMatrix sets the test selection's runner image matrix from versions.json at
// the head. A selected runner image whose versions.json does not read
// fails the sel: an empty matrix would build nothing.
func (s *selected) runnerMatrix() error {
	s.sel.RunnerImages = []runnerimage.Candidate{}
	if !slices.ContainsFunc(s.sel.Images.Entries, func(e Entry) bool { return isRunnerTarget(e.Name) }) {
		return nil
	}
	in, err := runnerimage.ReadInputs(s.in.root)
	if err != nil {
		return fmt.Errorf("the runner image matrix: %w", err)
	}
	s.sel.RunnerImages = runnerImageMatrix(in, s.sel.Images.Entries)
	return nil
}

// isRunnerTarget reports whether name is the target of a runner image.
func isRunnerTarget(name string) bool {
	return slices.ContainsFunc(runnerimage.Kinds, func(kind string) bool { return name == image.RunnerPrefix+kind })
}

// runnerImageMatrix are the candidates of in whose kind's image entries
// select, in in's matrix order: the kind at its default version and at
// each of its approved other versions.
func runnerImageMatrix(in runnerimage.Inputs, entries []Entry) []runnerimage.Candidate {
	out := []runnerimage.Candidate{}
	for _, c := range in.Matrix() {
		if has(entries, image.RunnerPrefix+c.Kind) {
			out = append(out, c)
		}
	}
	return out
}

// versionsCauses is a cause when the change to versions.json could change
// a runner image or fail the revision check: when it differs from the
// base's in more than its revision, or does not advance the revision past
// the base's. Every change to a runner image's recipe advances the
// revision, so on the revision alone each such change would build every
// runner image; a change that only advances it builds none, and the
// revision check passes it. A file the base or the head lacks, or that
// does not decode, counts as changed, so that no input is missed.
func versionsCauses(ctx context.Context, r *repo.Repo, in *input) []cause {
	if !slices.Contains(in.changed, runnerVersions) {
		return nil
	}
	beyond := []cause{{text: "changed " + runnerVersions + " beyond its revision", files: []string{runnerVersions}}}
	head, err := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(runnerVersions)))
	if err != nil {
		return beyond
	}
	base, err := r.Show(ctx, in.base, runnerVersions)
	if err != nil {
		return beyond
	}
	differs, advanced, err := versionsChange(base, head)
	switch {
	case err != nil:
		return []cause{{text: "changed " + runnerVersions + ", which does not decode: " + err.Error(), files: []string{runnerVersions}}}
	case differs:
		return beyond
	case !advanced:
		return []cause{{text: "changed " + runnerVersions + " without advancing its revision", files: []string{runnerVersions}}}
	}
	return nil
}

// errVersions is returned for a versions.json that is no JSON object.
var errVersions = errors.New("versions.json")

// versionsChange reports whether the versions.json documents base and
// head differ in any key but revision, and whether head's revision is a
// number greater than base's.
func versionsChange(base, head []byte) (differs, advanced bool, err error) {
	decode := func(raw []byte) (map[string]any, float64, bool, error) {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, 0, false, fmt.Errorf("%w: %w", errVersions, err)
		}
		revision, ok := m["revision"].(float64)
		delete(m, "revision")
		return m, revision, ok, nil
	}
	b, from, okFrom, err := decode(base)
	if err != nil {
		return false, false, err
	}
	h, to, okTo, err := decode(head)
	if err != nil {
		return false, false, err
	}
	return !reflect.DeepEqual(b, h), okFrom && okTo && to > from, nil
}

// recipeCauses is a cause for each changed path below the runner images'
// directory that the runner image recipe hashes and no runner image's
// inputs hold, such as a tests directory inside another directory or a
// runner directory without a target. Each selects every runner image, so
// the revision check, which the runner images' selection gates, runs on
// every change to the recipe. versionsCauses decides versions.json.
func (s *selected) recipeCauses(targets map[string]*image.Target) ([]cause, error) {
	var rest []string
	for _, f := range s.in.changed {
		if !under(f, runnerimage.Directory) || f == runnerVersions {
			continue
		}
		if !slices.ContainsFunc(imageRows(), func(row imageRow) bool {
			files, dirs := row.inputs(targets[row.target])
			return row.runner && listed(f, dirs, files)
		}) {
			rest = append(rest, f)
		}
	}
	hashed, err := recipeHashes(rest)
	if err != nil {
		return nil, fmt.Errorf("the runner image recipe: %w", err)
	}
	cs := make([]cause, 0, len(hashed))
	for _, f := range hashed {
		cs = append(cs, cause{text: "changed " + f + ", which the runner image recipe hashes", files: []string{f}})
	}
	return cs, nil
}

// recipeHashes are the paths, each below the runner images' directory,
// that the runner image recipe hashes. The recipe itself answers: a tree
// that holds one path, empty, has another recipe than a tree that holds
// none exactly when the recipe hashes that path, because the recipe hashes
// each path's name with its content. Asking it, rather than repeating its
// rule, keeps the selection and the revision check on one rule.
func recipeHashes(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	root, err := os.MkdirTemp("", "infraweave-recipe-")
	if err != nil {
		return nil, fmt.Errorf("a tree to probe: %w", err)
	}
	defer func() { _ = os.RemoveAll(root) }()
	dir := filepath.Join(root, filepath.FromSlash(runnerimage.Directory))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("a tree to probe: %w", err)
	}
	none, err := runnerimage.Recipe(root)
	if err != nil {
		return nil, fmt.Errorf("an empty tree: %w", err)
	}
	var out []string
	for _, p := range paths {
		rel := strings.TrimPrefix(p, runnerimage.Directory+"/")
		file := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		one, err := runnerimage.Recipe(root)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		top, _, _ := strings.Cut(rel, "/")
		if err := os.RemoveAll(filepath.Join(dir, top)); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if one != none {
			out = append(out, p)
		}
	}
	return out, nil
}
