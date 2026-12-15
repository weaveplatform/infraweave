package plan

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

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/image/runnerimage"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/repo"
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
	// its tests and versions.json beyond its revision.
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
// image versions.json beyond its revision. A selected runner image puts
// its candidates in the plan's runner image matrix.
func (s *selected) images() error {
	targets := map[string]*image.Target{}
	for i := range s.in.targets {
		targets[s.in.targets[i].Name] = &s.in.targets[i]
	}
	tool := s.toolCauses([]string{imageToolDir})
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
		}
		cs = append(cs, tool...)
		if len(cs) > 0 {
			s.entry(&s.plan.Images, "image:", row.target, cs)
		}
	}
	return s.runnerMatrix()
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

// runnerMatrix sets the plan's runner image matrix from versions.json at
// the head. A selected runner image whose versions.json does not read
// fails the plan: an empty matrix would build nothing.
func (s *selected) runnerMatrix() error {
	s.plan.RunnerImages = []runnerimage.Candidate{}
	if !slices.ContainsFunc(s.plan.Images.Entries, func(e Entry) bool { return isRunnerTarget(e.Name) }) {
		return nil
	}
	in, err := runnerimage.ReadInputs(s.in.root)
	if err != nil {
		return fmt.Errorf("the runner image matrix: %w", err)
	}
	s.plan.RunnerImages = runnerImageMatrix(in, s.plan.Images.Entries)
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

// versionsCauses is a cause when the change makes versions.json differ
// from the base's in more than its revision, which every change to a
// runner image's recipe advances: on the revision alone, each such change
// would build every runner image. A file the base or the head lacks, or
// that does not decode, counts as changed, so that no input is missed.
func versionsCauses(ctx context.Context, r *repo.Repo, in *input) []cause {
	if !slices.Contains(in.changed, runnerVersions) {
		return nil
	}
	changed := []cause{{text: "changed " + runnerVersions + " beyond its revision", files: []string{runnerVersions}}}
	head, err := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(runnerVersions)))
	if err != nil {
		return changed
	}
	base, err := r.Show(ctx, in.base, runnerVersions)
	if err != nil {
		return changed
	}
	differs, err := runnerInputsChanged(base, head)
	if err != nil {
		return []cause{{text: "changed " + runnerVersions + ", which does not decode: " + err.Error(), files: []string{runnerVersions}}}
	}
	if !differs {
		return nil
	}
	return changed
}

// errVersions is returned for a versions.json that is no JSON object.
var errVersions = errors.New("versions.json")

// runnerInputsChanged reports whether the versions.json documents base and
// head differ in any key but revision.
func runnerInputsChanged(base, head []byte) (bool, error) {
	decode := func(raw []byte) (map[string]any, error) {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("%w: %w", errVersions, err)
		}
		delete(m, "revision")
		return m, nil
	}
	b, err := decode(base)
	if err != nil {
		return false, err
	}
	h, err := decode(head)
	if err != nil {
		return false, err
	}
	return !reflect.DeepEqual(b, h), nil
}
