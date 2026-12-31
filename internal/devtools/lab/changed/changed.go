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

	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/graph"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// ErrSettings is returned for settings that name no workflow, no job or
// nothing the job covers, a path pattern that does not parse, or a
// capability profile beside hand-listed inputs.
var ErrSettings = errors.New("changed settings")

// Branch is the branch whose runs count as a job's passes.
const Branch = "main"

// Window is how many of the workflow's newest completed runs on Branch
// are searched for the job's last pass.
const Window = 100

// InputsPrefix names the artifact a job's run uploads with the inputs it
// tested: inputs-<job>.
const InputsPrefix = "inputs-"

// DefaultKey is the output name the decision is appended under.
const DefaultKey = "run"

// Settings are changed's settings, the changed section of
// infraweave-lab's configuration.
type Settings struct {
	// Workflow is the workflow file whose runs hold the job's passes,
	// such as nightly.yml.
	Workflow string `mapstructure:"workflow"`
	// Job is the job's name; a matrix job's legs, named the job's name
	// and a space and more, count as the job, and so does a job whose name
	// holds it as one of its " · "-separated parts, such as postgres=next
	// in a name that leads with its hosting environment and capability
	// profile.
	Job string `mapstructure:"job"`
	// HostingEnvironment and CapabilityProfile name the capability
	// profile whose inputs the catalogue, the import graph and main's
	// recorded reads give, in place of hand-listed packages, paths and
	// parallel job partitions. They come together or not at all.
	HostingEnvironment string `mapstructure:"hosting-environment"`
	CapabilityProfile  string `mapstructure:"capability-profile"`
	// ScheduledRun is a scheduled run that the capability profile files
	// declare, one of capabilityprofile.ScheduledRuns, in place of
	// hand-listed packages, paths and parallel job partitions: the files
	// name them. Inputs may stand beside it.
	ScheduledRun string `mapstructure:"scheduled-run"`
	// Packages are go list patterns: a change to a file of a main-module
	// package they or their tests depend on counts.
	Packages []string `mapstructure:"packages"`
	// Paths are slash-separated patterns relative to the repository: a
	// pattern ending in / matches every path below it, and any other is
	// path.Match's.
	Paths []string `mapstructure:"paths"`
	// ParallelJobPartitions are parallel job partitions: a change counts
	// when the test selection from the last pass selects one of them, or everything.
	ParallelJobPartitions []string `mapstructure:"parallel-job-partitions"`
	// StatusContext is a commit status context, such as
	// cloud/aws/object-storage-drivers, whose newest success on Branch is the
	// last pass in place of a workflow run of Job. It excludes Workflow, Job
	// and Inputs: a status belongs to a commit, not a run, so no run's
	// artifacts exist for an inputs file to be compared with.
	StatusContext string `mapstructure:"status-context"`
	// Inputs is a file of the job's inputs from outside the repository,
	// such as the release indexes it reads; it counts when it differs from
	// the file the last pass uploaded as inputs-<job>.
	Inputs string `mapstructure:"inputs"`
	// Output is a file the decision is appended to as <key>=<true|false>
	// and last-pass=<commit>, such as $GITHUB_OUTPUT; empty writes none.
	Output string `mapstructure:"output"`
	// Key is the output name of the decision; empty is DefaultKey.
	Key string `mapstructure:"key"`
}

// GH runs gh with args in the repository and returns its standard output.
type GH func(ctx context.Context, args ...string) ([]byte, error)

// Git runs git with args in the repository and returns its standard
// output.
type Git func(ctx context.Context, args ...string) (string, error)

// Go runs go with args in the repository and returns its standard output.
type Go func(ctx context.Context, args ...string) ([]byte, error)

// Selection selects the change from base to the checked-out HEAD.
type Selection func(ctx context.Context, base string) (*testselection.Selection, error)

// Tools are what Decide runs.
type Tools struct {
	GH        GH
	Git       Git
	Go        Go
	Selection Selection
	// Catalog is the capability profile catalogue of the checkout.
	Catalog func() (*capabilityprofile.Catalog, error)
	// Graph is the checkout's import graph.
	Graph func(ctx context.Context) (*graph.Graph, error)
	// Checkout is the repository's root directory.
	Checkout func() (string, error)
	// Reads are main's recorded reads, those of the newest first-parent
	// commit of HEAD that has a record.
	Reads func(ctx context.Context) (*selection.Maps, error)
	// RunID is the run deciding, GITHUB_RUN_ID, which is never its own
	// last pass; empty outside Actions.
	RunID string
}

// Pass is the commit at which the job last passed and, when a workflow
// run is that pass, the run. No derived rule reads a run's artifacts, so
// a pass without a run decides every capability profile; only --inputs
// needs the run.
type Pass struct {
	Commit string
	Run    int64
	URL    string
}

// Decision is whether the job has something to run, and why.
type Decision struct {
	Run bool
	// Pass is the job's last pass, or nil when none was found.
	Pass *Pass
	// Reasons say why the job runs; empty when it has nothing to run.
	Reasons []string
}

// derived reports whether s names a capability profile.
func (s Settings) derived() bool { return s.HostingEnvironment != "" || s.CapabilityProfile != "" }

// check holds s to naming a workflow, a job and something the job covers:
// a capability profile, whose inputs are derived, a scheduled run, whose
// inputs its files declare, or hand-listed ones.
func (s Settings) check() error {
	if s.StatusContext != "" {
		if s.Workflow != "" || s.Job != "" || s.Inputs != "" {
			return fmt.Errorf("%w: --status-context takes the last pass from a commit status; --workflow, --job and --inputs name a workflow run's", ErrSettings)
		}
	} else if s.Workflow == "" || s.Job == "" {
		return fmt.Errorf("%w: --workflow and --job are required", ErrSettings)
	}
	if err := s.checkScheduledRun(); err != nil {
		return err
	}
	if s.derived() {
		if s.HostingEnvironment == "" || s.CapabilityProfile == "" {
			return fmt.Errorf("%w: --hosting-environment and --capability-profile come together", ErrSettings)
		}
		if len(s.Packages) > 0 || len(s.Paths) > 0 || len(s.ParallelJobPartitions) > 0 {
			return fmt.Errorf("%w: --capability-profile %s/%s derives its inputs; --packages, --paths and --parallel-job-partitions list them by hand",
				ErrSettings, s.HostingEnvironment, s.CapabilityProfile)
		}
		return nil
	}
	if s.ScheduledRun != "" {
		return nil
	}
	if len(s.Packages) == 0 && len(s.Paths) == 0 && len(s.ParallelJobPartitions) == 0 && s.Inputs == "" {
		return fmt.Errorf(
			"%w: name what %s covers with --hosting-environment and --capability-profile, with --scheduled-run, or with --packages, --paths, --parallel-job-partitions or --inputs",
			ErrSettings,
			s.name(),
		)
	}
	for _, p := range s.Paths {
		if _, err := path.Match(strings.TrimSuffix(p, "/"), ""); err != nil || p == "" || path.IsAbs(p) {
			return fmt.Errorf("%w: --paths %q is no relative, slash-separated pattern", ErrSettings, p)
		}
	}
	return nil
}

// checkScheduledRun holds --scheduled-run to a run that exists, with
// nothing beside it that says what the run covers another way.
func (s Settings) checkScheduledRun() error {
	switch {
	case s.ScheduledRun == "":
		return nil
	case !slices.Contains(capabilityprofile.ScheduledRuns, s.ScheduledRun):
		return fmt.Errorf("%w: --scheduled-run %q is none of %s", ErrSettings, s.ScheduledRun, strings.Join(capabilityprofile.ScheduledRuns, ", "))
	case s.StatusContext != "":
		return fmt.Errorf("%w: --scheduled-run %s passes in a workflow's runs, not by --status-context", ErrSettings, s.ScheduledRun)
	case s.derived() || len(s.Packages) > 0 || len(s.Paths) > 0 || len(s.ParallelJobPartitions) > 0:
		return fmt.Errorf(
			"%w: the capability profile files declare what --scheduled-run %s covers; --hosting-environment, --capability-profile, --packages, --paths and --parallel-job-partitions name it another way",
			ErrSettings,
			s.ScheduledRun,
		)
	}
	return nil
}

// declared is s with the packages, paths and parallel job partitions the
// capability profile files declare its scheduled run to cover.
func (s Settings) declared(t Tools) (Settings, error) {
	c, err := t.Catalog()
	if err != nil {
		return s, err
	}
	run, err := c.ScheduledRun(s.ScheduledRun)
	if err != nil {
		return s, err //nolint:wrapcheck // the reason names the run
	}
	s.Packages, s.Paths, s.ParallelJobPartitions = run.Packages, run.Paths, run.ParallelJobPartitions
	return s, nil
}

// Run finds the job's last pass in the workflow's runs and decides from
// it. A last pass that cannot be looked up counts as none, so the job
// runs; only settings that name nothing to compare fail it.
func Run(ctx context.Context, s Settings, t Tools) (Decision, error) {
	if err := s.check(); err != nil {
		return Decision{}, err
	}
	var pass *Pass
	var err error
	if s.StatusContext != "" {
		pass, err = LastPassByStatus(ctx, t.GH, s.StatusContext)
	} else {
		pass, err = LastPass(ctx, t.GH, s.Workflow, s.Job, t.RunID)
	}
	if err != nil {
		return Decision{Run: true, Reasons: []string{"its last pass could not be found: " + err.Error()}}, nil
	}
	if pass == nil && s.StatusContext != "" {
		return Decision{Run: true, Reasons: []string{fmt.Sprintf("none of the newest %d commits of %s has status %s in state success", StatusWindow, Branch, s.StatusContext)}}, nil
	}
	if pass == nil {
		return Decision{Run: true, Reasons: []string{fmt.Sprintf("none of the newest %d completed runs of %s on %s passed it", Window, s.Workflow, Branch)}}, nil
	}
	return Decide(ctx, s, *pass, t)
}

// Decide reports whether anything s names changed since pass. Whatever it
// cannot establish counts as a change, so the job runs rather than skips:
// a gh, git or go failure, inputs that cannot be derived, or a pass whose
// commit the checkout lacks. Only settings that name nothing to compare
// fail it.
func Decide(ctx context.Context, s Settings, pass Pass, t Tools) (Decision, error) {
	if err := s.check(); err != nil {
		return Decision{}, err
	}
	d := Decision{Pass: &pass}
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
	if s.ScheduledRun != "" {
		if s, err = s.declared(t); err != nil {
			d.Reasons = append(d.Reasons, fmt.Sprintf("what %s covers could not be read: %v", s.ScheduledRun, err))
		}
	}
	if s.derived() {
		d.Reasons = append(d.Reasons, matchDerived(ctx, s, t, paths)...)
	}
	d.Reasons = append(d.Reasons, matchPaths(s.Paths, paths)...)
	if len(s.Packages) > 0 {
		d.Reasons = append(d.Reasons, matchPackages(ctx, t.Go, s.Packages, paths)...)
	}
	if len(s.ParallelJobPartitions) > 0 {
		d.Reasons = append(d.Reasons, matchPartitions(ctx, t.Selection, pass.Commit, s.ParallelJobPartitions)...)
	}
	if s.Inputs != "" {
		d.Reasons = append(d.Reasons, matchInputs(ctx, t.GH, pass.Run, s.Job, s.Inputs)...)
	}
	d.Run = len(d.Reasons) > 0
	return d, nil
}

// LastPass returns the newest of the workflow's newest Window completed
// runs on Branch, other than runID, in which every job named job, or a
// matrix leg of it, concluded success, and nil when none did. A returned
// run of another head branch, such as a cloud-run/ branch's, is never a
// pass: it proved a fix before it merged, and main's own last pass still
// stands.
func LastPass(ctx context.Context, gh GH, workflow, job, runID string) (*Pass, error) {
	out, err := gh(ctx, "api", "--method", "GET", "repos/{owner}/{repo}/actions/workflows/"+workflow+"/runs",
		"-f", "branch="+Branch, "-f", "status=completed", "-f", "per_page="+strconv.Itoa(Window))
	if err != nil {
		return nil, fmt.Errorf("list the runs of %s: %w", workflow, err)
	}
	var runs struct {
		Runs []struct {
			ID         int64  `json:"id"`
			HeadSHA    string `json:"head_sha"`    //nolint:tagliatelle // GitHub's field
			HTMLURL    string `json:"html_url"`    //nolint:tagliatelle // GitHub's field
			HeadBranch string `json:"head_branch"` //nolint:tagliatelle // GitHub's field
		} `json:"workflow_runs"` //nolint:tagliatelle // GitHub's field
	}
	if err := json.Unmarshal(out, &runs); err != nil {
		return nil, fmt.Errorf("the runs of %s: %w", workflow, err)
	}
	for _, r := range runs.Runs {
		if strconv.FormatInt(r.ID, 10) == runID || r.HeadBranch != Branch {
			continue
		}
		out, err := gh(ctx, "api", "--method", "GET", fmt.Sprintf("repos/{owner}/{repo}/actions/runs/%d/jobs", r.ID), "-f", "per_page=100")
		if err != nil {
			return nil, fmt.Errorf("list the jobs of run %d: %w", r.ID, err)
		}
		var jobs struct {
			Jobs []struct {
				Name       string `json:"name"`
				Conclusion string `json:"conclusion"`
			} `json:"jobs"`
		}
		if err := json.Unmarshal(out, &jobs); err != nil {
			return nil, fmt.Errorf("the jobs of run %d: %w", r.ID, err)
		}
		legs, passed := 0, true
		for _, j := range jobs.Jobs {
			if !isLeg(j.Name, job) {
				continue
			}
			legs++
			passed = passed && j.Conclusion == "success"
		}
		if legs > 0 && passed {
			return &Pass{Commit: r.HeadSHA, Run: r.ID, URL: r.HTMLURL}, nil
		}
	}
	return nil, nil //nolint:nilnil // no pass is no error
}

// matchDerived reports, for each rule, the changed paths that are inputs
// of the capability profile s names, as Inputs derives them from the
// checkout. A derivation that cannot be completed counts as a change.
func matchDerived(ctx context.Context, s Settings, t Tools, changed []string) []string {
	id := s.HostingEnvironment + "/" + s.CapabilityProfile
	fail := func(what string, err error) []string {
		return []string{fmt.Sprintf("the inputs of %s could not be derived: %s: %v", id, what, err)}
	}
	c, err := t.Catalog()
	if err != nil {
		return fail("the catalogue", err)
	}
	def, err := c.Definition(s.HostingEnvironment, s.CapabilityProfile)
	if err != nil {
		return fail("the catalogue", err)
	}
	g, err := t.Graph(ctx)
	if err != nil {
		return fail("the import graph", err)
	}
	root, err := t.Checkout()
	if err != nil {
		return fail("the checkout", err)
	}
	features, err := testselection.ReadFeatures(root, c.Placement())
	if err != nil {
		return fail("the feature files", err)
	}
	reads, err := t.Reads(ctx)
	if err != nil {
		return fail("main's recorded reads", err)
	}
	in, err := Inputs(c, g, features, os.DirFS(root), def, reads)
	if err != nil {
		return fail("the derivation", err)
	}
	return in.match(g, changed)
}

// match reports, rule by rule in the order the rules are numbered, the
// changed paths that are inputs, naming the first few.
func (d Derived) match(g *graph.Graph, changed []string) []string {
	hits := map[string][]string{}
	hit := func(rules []string, p string) {
		for _, r := range rules {
			if !slices.Contains(hits[r], p) {
				hits[r] = append(hits[r], p)
			}
		}
	}
	for _, p := range changed {
		for _, in := range d.Paths {
			if p == in || strings.HasSuffix(in, "/") && strings.HasPrefix(p, in) {
				hit(d.rules[in], p)
			}
		}
		if pkg, source := g.Owner(p); pkg != nil {
			if slices.Contains(d.TestBinaries, pkg.ImportPath) || source && slices.Contains(d.Packages, pkg.ImportPath) {
				hit(d.rules[pkg.ImportPath], p)
			}
		}
		if slices.Contains(d.Reads.Files, p) || slices.ContainsFunc(d.Reads.Dirs, func(dir string) bool {
			return dir == selection.RootListing && !strings.Contains(p, "/") || strings.HasPrefix(p, dir+"/")
		}) {
			hit([]string{RuleReads}, p)
		}
	}
	var reasons []string
	for _, r := range []string{RuleFiles, RuleRoots, RuleFeatures, RuleTestBinary, RuleModules, RuleInfrastructure, RuleShipped, RuleImages, RuleReads} {
		if len(hits[r]) > 0 {
			reasons = append(reasons, "changed "+sample(hits[r])+" ("+r+")")
		}
	}
	return reasons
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

// matchPartitions reports whether the test selection from base selects one of the
// parallel job partitions, or everything.
func matchPartitions(ctx context.Context, selectionFrom Selection, base string, partitions []string) []string {
	p, err := selectionFrom(ctx, base)
	if err != nil {
		return []string{"the test selection from its last pass failed: " + err.Error()}
	}
	if p.Everything != nil {
		return []string{fmt.Sprintf("the test selection from its last pass selects everything (%s: %s)", p.Everything.Rule, p.Everything.Detail)}
	}
	var reasons []string
	for _, part := range p.Features.ParallelJobPartitions {
		if slices.Contains(partitions, part.Name) {
			reasons = append(reasons, "the test selection from its last pass selects parallel job partition "+part.Name)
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

// isLeg reports whether the run's job named name is the job or a leg of
// it. A name that leads with the capability profile, such as
// "local-machine · go-acceptance-packages · postgres=next", is one job across several
// profiles, so the dimension names it as one part of the name.
func isLeg(name, job string) bool {
	return name == job || strings.HasPrefix(name, job+" ") || slices.Contains(strings.Split(name, " · "), job)
}
