package changed

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
)

// ErrSettings is returned for settings that name no workflow, no job or
// nothing the job covers, or a path pattern that does not parse.
var ErrSettings = errors.New("changed settings")

// Branch is the branch whose runs count as a job's passes.
const Branch = "main"

// Window is how many of the workflow's newest completed runs on Branch
// are searched for the job's last pass.
const Window = 100

// InputsPrefix names the artifact a job's run uploads with the inputs it
// tested: inputs-<job>.
const InputsPrefix = "inputs-"

// Settings are changed's settings, the changed section of
// infraweave-lab's configuration.
type Settings struct {
	// Workflow is the workflow file whose runs hold the job's passes,
	// such as nightly.yml.
	Workflow string `mapstructure:"workflow"`
	// Job is the job's name; a matrix job's legs, named the job's name
	// and a space and more, count as the job.
	Job string `mapstructure:"job"`
	// Packages are go list patterns: a change to a file of a main-module
	// package they or their tests depend on counts.
	Packages []string `mapstructure:"packages"`
	// Paths are slash-separated patterns relative to the repository: a
	// pattern ending in / matches every path below it, and any other is
	// path.Match's.
	Paths []string `mapstructure:"paths"`
	// ParallelJobPartitions are parallel job partitions: a change counts
	// when the plan from the last pass selects one of their features, or
	// everything.
	ParallelJobPartitions []string `mapstructure:"parallel-job-partitions"`
	// Inputs is a file of the job's inputs from outside the repository,
	// such as the release indexes it reads; it counts when it differs from
	// the file the last pass uploaded as inputs-<job>.
	Inputs string `mapstructure:"inputs"`
	// Output is a file the decision is appended to as run=<true|false>
	// and last-pass=<commit>, such as $GITHUB_OUTPUT; empty writes none.
	Output string `mapstructure:"output"`
}

// GH runs gh with args in the repository and returns its standard output.
type GH func(ctx context.Context, args ...string) ([]byte, error)

// Git runs git with args in the repository and returns its standard
// output.
type Git func(ctx context.Context, args ...string) (string, error)

// Go runs go with args in the repository and returns its standard output.
type Go func(ctx context.Context, args ...string) ([]byte, error)

// Plan plans the change from base to the checked-out HEAD.
type Plan func(ctx context.Context, base string) (*plan.Plan, error)

// Tools are what Decide runs.
type Tools struct {
	GH   GH
	Git  Git
	Go   Go
	Plan Plan
	// RunID is the run deciding, GITHUB_RUN_ID, which is never its own
	// last pass; empty outside Actions.
	RunID string
}

// Pass is the run in which the job last passed.
type Pass struct {
	Run    int64  `json:"id"`
	Commit string `json:"head_sha"` //nolint:tagliatelle // GitHub's field
	URL    string `json:"html_url"` //nolint:tagliatelle // GitHub's field
}

// Decision is whether the job has something to run, and why.
type Decision struct {
	Run bool
	// Pass is the job's last pass, or nil when none was found.
	Pass *Pass
	// Reasons say why the job runs; empty when it has nothing to run.
	Reasons []string
}

// check holds s to naming a workflow, a job and something the job covers.
func (s Settings) check() error {
	if s.Workflow == "" || s.Job == "" {
		return fmt.Errorf("%w: --workflow and --job are required", ErrSettings)
	}
	if len(s.Packages) == 0 && len(s.Paths) == 0 && len(s.ParallelJobPartitions) == 0 && s.Inputs == "" {
		return fmt.Errorf("%w: name what %s covers with --packages, --paths, --parallel-job-partitions or --inputs", ErrSettings, s.Job)
	}
	for _, p := range s.Paths {
		if _, err := path.Match(strings.TrimSuffix(p, "/"), ""); err != nil || p == "" || path.IsAbs(p) {
			return fmt.Errorf("%w: --paths %q is no relative, slash-separated pattern", ErrSettings, p)
		}
	}
	return nil
}

// Decide finds the job's last pass and reports whether anything s names
// changed since. Whatever it cannot establish counts as a change, so the
// job runs rather than skips: no pass among the newest Window runs, a gh,
// git or go failure, or a pass whose commit the checkout lacks. Only
// settings that name nothing to compare fail it.
func Decide(ctx context.Context, s Settings, t Tools) (Decision, error) {
	if err := s.check(); err != nil {
		return Decision{}, err
	}
	pass, err := LastPass(ctx, t.GH, s.Workflow, s.Job, t.RunID)
	if err != nil {
		return Decision{Run: true, Reasons: []string{"its last pass could not be found: " + err.Error()}}, nil
	}
	if pass == nil {
		return Decision{Run: true, Reasons: []string{fmt.Sprintf("none of the newest %d completed runs of %s on %s passed it", Window, s.Workflow, Branch)}}, nil
	}
	d := Decision{Pass: pass}
	if _, err := t.Git(ctx, "cat-file", "-e", pass.Commit+"^{commit}"); err != nil {
		d.Reasons = append(d.Reasons, fmt.Sprintf("the checkout lacks its last pass's commit %s: %v", pass.Commit, err))
		d.Run = true
		return d, nil
	}
	changed, err := t.Git(ctx, "diff", "--no-renames", "--name-only", "-z", pass.Commit, "HEAD", "--")
	if err != nil {
		d.Reasons = append(d.Reasons, "the diff from its last pass failed: "+err.Error())
		d.Run = true
		return d, nil
	}
	paths := split(changed)
	d.Reasons = append(d.Reasons, matchPaths(s.Paths, paths)...)
	if len(s.Packages) > 0 {
		d.Reasons = append(d.Reasons, matchPackages(ctx, t.Go, s.Packages, paths)...)
	}
	if len(s.ParallelJobPartitions) > 0 {
		d.Reasons = append(d.Reasons, matchPartitions(ctx, t.Plan, pass.Commit, s.ParallelJobPartitions)...)
	}
	if s.Inputs != "" {
		d.Reasons = append(d.Reasons, matchInputs(ctx, t.GH, pass.Run, s.Job, s.Inputs)...)
	}
	d.Run = len(d.Reasons) > 0
	return d, nil
}

// LastPass returns the newest of the workflow's newest Window completed
// runs on Branch, other than runID, in which every job named job, or a
// matrix leg of it, concluded success, and nil when none did.
func LastPass(ctx context.Context, gh GH, workflow, job, runID string) (*Pass, error) {
	out, err := gh(ctx, "api", "--method", "GET", "repos/{owner}/{repo}/actions/workflows/"+workflow+"/runs",
		"-f", "branch="+Branch, "-f", "status=completed", "-f", "per_page="+strconv.Itoa(Window))
	if err != nil {
		return nil, fmt.Errorf("list the runs of %s: %w", workflow, err)
	}
	var runs struct {
		Runs []Pass `json:"workflow_runs"` //nolint:tagliatelle // GitHub's field
	}
	if err := json.Unmarshal(out, &runs); err != nil {
		return nil, fmt.Errorf("the runs of %s: %w", workflow, err)
	}
	for _, r := range runs.Runs {
		if strconv.FormatInt(r.Run, 10) == runID {
			continue
		}
		out, err := gh(ctx, "api", "--method", "GET", fmt.Sprintf("repos/{owner}/{repo}/actions/runs/%d/jobs", r.Run), "-f", "per_page=100")
		if err != nil {
			return nil, fmt.Errorf("list the jobs of run %d: %w", r.Run, err)
		}
		var jobs struct {
			Jobs []struct {
				Name       string `json:"name"`
				Conclusion string `json:"conclusion"`
			} `json:"jobs"`
		}
		if err := json.Unmarshal(out, &jobs); err != nil {
			return nil, fmt.Errorf("the jobs of run %d: %w", r.Run, err)
		}
		legs, passed := 0, true
		for _, j := range jobs.Jobs {
			if j.Name != job && !strings.HasPrefix(j.Name, job+" ") {
				continue
			}
			legs++
			passed = passed && j.Conclusion == "success"
		}
		if legs > 0 && passed {
			return &r, nil
		}
	}
	return nil, nil //nolint:nilnil // no pass is no error
}

// matchPaths reports the changed paths the patterns match.
func matchPaths(patterns, changed []string) []string {
	var hits []string
	for _, p := range changed {
		if slices.ContainsFunc(patterns, func(pattern string) bool { return matches(pattern, p) }) {
			hits = append(hits, p)
		}
	}
	if len(hits) == 0 {
		return nil
	}
	return []string{"changed " + sample(hits)}
}

func matches(pattern, p string) bool {
	if strings.HasSuffix(pattern, "/") {
		return strings.HasPrefix(p, pattern)
	}
	ok, _ := path.Match(pattern, p)
	return ok
}

// listed is one package go list prints, with the fields matchPackages
// reads.
//
//nolint:tagliatelle // go list's field names
type listed struct {
	ImportPath string `json:"ImportPath"`
	Dir        string `json:"Dir"`
	Module     *struct {
		Main bool   `json:"Main"`
		Dir  string `json:"Dir"`
	} `json:"Module"`
	GoFiles         []string `json:"GoFiles"`
	CgoFiles        []string `json:"CgoFiles"`
	SFiles          []string `json:"SFiles"`
	EmbedFiles      []string `json:"EmbedFiles"`
	TestGoFiles     []string `json:"TestGoFiles"`
	XTestGoFiles    []string `json:"XTestGoFiles"`
	TestEmbedFiles  []string `json:"TestEmbedFiles"`
	XTestEmbedFiles []string `json:"XTestEmbedFiles"`
}

// packageFields are the go list fields listed decodes.
const packageFields = "ImportPath,Dir,Module,GoFiles,CgoFiles,SFiles,EmbedFiles,TestGoFiles,XTestGoFiles,TestEmbedFiles,XTestEmbedFiles"

// matchPackages reports the changed paths that are inputs of the
// main-module packages the patterns and their tests depend on: each
// package's source, test and embedded files, a Go file added to or
// deleted from its directory, its testdata, and go.mod and go.sum, which
// pin every dependency's version.
func matchPackages(ctx context.Context, goList Go, patterns, changed []string) []string {
	out, err := goList(ctx, append([]string{"list", "-deps", "-test", "-json=" + packageFields}, patterns...)...)
	if err != nil {
		return []string{"go list of " + strings.Join(patterns, " ") + " failed: " + err.Error()}
	}
	files := map[string]bool{"go.mod": true, "go.sum": true}
	dirs := map[string]bool{}
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p listed
		err := dec.Decode(&p)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return []string{"go list of " + strings.Join(patterns, " ") + " printed what does not decode: " + err.Error()}
		}
		if p.Module == nil || !p.Module.Main || p.Dir == "" {
			continue
		}
		dir, err := filepath.Rel(p.Module.Dir, p.Dir)
		if err != nil || dir == ".." || strings.HasPrefix(dir, ".."+string(filepath.Separator)) {
			continue
		}
		dir = filepath.ToSlash(dir)
		dirs[dir] = true
		for _, f := range slices.Concat(p.GoFiles, p.CgoFiles, p.SFiles, p.EmbedFiles, p.TestGoFiles, p.XTestGoFiles, p.TestEmbedFiles, p.XTestEmbedFiles) {
			files[path.Join(dir, f)] = true
		}
	}
	var hits []string
	for _, p := range changed {
		dir := path.Dir(p)
		if files[p] || dirs[dir] && strings.HasSuffix(p, ".go") || underTestdata(dirs, p) {
			hits = append(hits, p)
		}
	}
	if len(hits) == 0 {
		return nil
	}
	return []string{"changed " + sample(hits) + ", inputs of " + strings.Join(patterns, " ")}
}

// underTestdata reports whether p lies in the testdata directory of one
// of dirs, which go list names "." for the root.
func underTestdata(dirs map[string]bool, p string) bool {
	for dir := range dirs {
		if strings.HasPrefix(p, path.Join(dir, "testdata")+"/") {
			return true
		}
	}
	return false
}

// matchPartitions reports whether the plan from base selects a feature of
// one of the parallel job partitions, or everything.
func matchPartitions(ctx context.Context, planFrom Plan, base string, partitions []string) []string {
	p, err := planFrom(ctx, base)
	if err != nil {
		return []string{"the plan from its last pass failed: " + err.Error()}
	}
	if p.Everything != nil {
		return []string{fmt.Sprintf("the plan from its last pass selects everything (%s: %s)", p.Everything.Rule, p.Everything.Detail)}
	}
	var reasons []string
	for _, part := range p.Features.ParallelJobPartitions {
		if slices.Contains(partitions, part.Name) && len(part.Entries) > 0 {
			reasons = append(reasons, fmt.Sprintf("the plan from its last pass selects %d features of %s", len(part.Entries), part.Name))
		}
	}
	return reasons
}

// matchInputs reports whether the inputs file differs from the one the
// last pass uploaded as inputs-<job>.
func matchInputs(ctx context.Context, gh GH, run int64, job, file string) []string {
	now, err := os.ReadFile(file) //nolint:gosec // the inputs file the caller names
	if err != nil {
		return []string{"its inputs could not be read: " + err.Error()}
	}
	name := InputsPrefix + job
	out, err := gh(ctx, "api", "--method", "GET", fmt.Sprintf("repos/{owner}/{repo}/actions/runs/%d/artifacts", run), "-f", "name="+name)
	if err != nil {
		return []string{fmt.Sprintf("its last pass's %s could not be listed: %v", name, err)}
	}
	var listing struct {
		Artifacts []artifact `json:"artifacts"`
	}
	if err := json.Unmarshal(out, &listing); err != nil {
		return []string{fmt.Sprintf("its last pass's artifact listing: %v", err)}
	}
	i := slices.IndexFunc(listing.Artifacts, func(a artifact) bool { return !a.Expired })
	if i < 0 {
		return []string{"its last pass kept no " + name}
	}
	archive, err := gh(ctx, "api", fmt.Sprintf("repos/{owner}/{repo}/actions/artifacts/%d/zip", listing.Artifacts[i].ID))
	if err != nil {
		return []string{fmt.Sprintf("its last pass's %s could not be downloaded: %v", name, err)}
	}
	then, err := only(archive)
	if err != nil {
		return []string{fmt.Sprintf("its last pass's %s: %v", name, err)}
	}
	if !bytes.Equal(now, then) {
		return []string{"its inputs differ from its last pass's"}
	}
	return nil
}

// artifact is one entry of GitHub's artifact listing.
type artifact struct {
	ID      int64 `json:"id"`
	Expired bool  `json:"expired"`
}

// errArchive is an inputs artifact that does not hold exactly one file.
var errArchive = errors.New("an inputs artifact holds one file")

// only returns the one file of a zip archive.
func only(archive []byte) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errArchive, err)
	}
	if len(zr.File) != 1 {
		return nil, fmt.Errorf("%w, not %d", errArchive, len(zr.File))
	}
	rc, err := zr.File[0].Open()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errArchive, err)
	}
	defer func() { _ = rc.Close() }()
	raw, err := io.ReadAll(rc)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errArchive, err)
	}
	return raw, nil
}

// sampleSize is how many paths a reason names before counting the rest.
const sampleSize = 3

// sample names the first paths and counts the rest.
func sample(paths []string) string {
	if len(paths) <= sampleSize {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:sampleSize], ", "), len(paths)-sampleSize)
}

func split(out string) []string {
	var paths []string
	for p := range strings.SplitSeq(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}
