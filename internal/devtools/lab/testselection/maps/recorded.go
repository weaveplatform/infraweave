package maps

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// LandedDepth is how many first-parent commits, the merge-base first,
// Fetch looks up a landed record for, and how many parents deep a landed
// record looks for the artifacts its run was not due to upload. A landed
// record stands in for a published one only while the publish workflow
// has not finished, which is minutes, so only the newest commits of main
// can need one.
const LandedDepth = 3

// Mainline is the branch whose runs publish records.
const Mainline = "main"

// GateWorkflow is the workflow whose pull-request runs record the maps and
// the coverage baseline of their merge commit.
const GateWorkflow = "quality-gate.yml"

// SelectionArtifact is the artifact each gate run uploads its test selection in, as
// SelectionFile; the test selection names the merge commit the run tested and what the
// run was due to record.
const (
	SelectionArtifact = "test-selection"
	SelectionFile     = "test-selection.json"
)

// ErrNoRecord is returned for a commit no run recorded: no run on main
// published its artifacts, and no successful pull-request run tested its
// tree.
var ErrNoRecord = errors.New("no record")

// Record is the selection-maps and coverage-baseline artifacts that
// describe the tree of a main commit.
type Record struct {
	// Commit is the main commit described.
	Commit string
	// Run is the workflow run that recorded Commit: the run on main that
	// uploaded the maps artifact, or the landed pull request's run.
	Run int64
	// Merge is the merge commit a landed record's run tested, whose tree
	// is Commit's; empty for a published record.
	Merge string
	// Maps and Baseline are the two artifacts.
	Maps, Baseline Artifact
	// Landed is true for the record of the pull-request run that tested
	// the tree Commit holds.
	Landed bool
	// Packs reports whether a landed record's run packed Go cache entries,
	// which it does when every package's tests ran.
	Packs bool
}

// Artifact is one artifact of a record.
type Artifact struct {
	ID int64
	// Name is the commit the artifact's name carries: Commit when main
	// published it, a merge commit when a pull request's run uploaded it.
	Name string
	// From is the first parent of Commit whose record holds the artifact,
	// when the run that landed Commit recorded nothing for it, or empty
	// for an artifact of Commit's own run.
	From string
}

// artifact is an entry of the GitHub artifact listings.
type artifact struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Expired     bool   `json:"expired"`
	CreatedAt   string `json:"created_at"` //nolint:tagliatelle // GitHub's spelling
	WorkflowRun struct {
		ID               int64  `json:"id"`
		RepositoryID     int64  `json:"repository_id"`      //nolint:tagliatelle // as above
		HeadRepositoryID int64  `json:"head_repository_id"` //nolint:tagliatelle // as above
		HeadBranch       string `json:"head_branch"`        //nolint:tagliatelle // as above
	} `json:"workflow_run"` //nolint:tagliatelle // as above
}

// api runs gh api on path and decodes its JSON into v.
func api(ctx context.Context, gh GH, path string, v any) error {
	out, err := gh(ctx, "api", path)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrMaps, path, err)
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrMaps, path, err)
	}
	return nil
}

// Published returns the record a run on main of this repository uploaded
// for commit: the newest unexpired selection-maps-<commit> and
// coverage-baseline-<commit> artifacts whose run's branch is main and
// whose head repository is the repository itself. An artifact of the same
// name from any other branch, a fork's or a cloud-run/ branch's included,
// describes a tree main never held. It returns nil without an error when
// either artifact is missing.
func Published(ctx context.Context, gh GH, commit string) (*Record, error) {
	maps, err := published(ctx, gh, ArtifactPrefix+commit)
	if err != nil || maps == nil {
		return nil, err
	}
	baseline, err := published(ctx, gh, BaselinePrefix+commit)
	if err != nil || baseline == nil {
		return nil, err
	}
	return &Record{
		Commit: commit, Run: maps.WorkflowRun.ID,
		Maps: Artifact{ID: maps.ID, Name: commit}, Baseline: Artifact{ID: baseline.ID, Name: commit},
	}, nil
}

// published returns the newest unexpired artifact called name that a run
// on main of this repository uploaded, or nil.
func published(ctx context.Context, gh GH, name string) (*artifact, error) {
	var listing struct {
		Artifacts []artifact `json:"artifacts"`
	}
	if err := api(ctx, gh, "repos/{owner}/{repo}/actions/artifacts?name="+name+"&per_page=100", &listing); err != nil {
		return nil, err
	}
	var kept []artifact
	for _, a := range listing.Artifacts {
		r := a.WorkflowRun
		if a.Name == name && !a.Expired && r.HeadBranch == Mainline && r.RepositoryID != 0 && r.HeadRepositoryID == r.RepositoryID {
			kept = append(kept, a)
		}
	}
	if len(kept) == 0 {
		return nil, nil //nolint:nilnil // no artifact of main by that name
	}
	// RFC 3339 times of one zone sort as strings; the ID breaks a tie.
	slices.SortStableFunc(kept, func(a, b artifact) int {
		return cmp.Or(strings.Compare(b.CreatedAt, a.CreatedAt), cmp.Compare(b.ID, a.ID))
	})
	return &kept[0], nil
}

// Landed returns the record of the pull request that landed as commit:
// that of its newest successful quality-gate run whose test selection artifact names
// a merge commit M with the tree of commit. The run's selection-maps-<M>
// and coverage-baseline-<M> artifacts are its recordings joined with what
// its test selection read, which is exactly what the publish workflow rekeys and
// publishes under commit, so they are the record of commit before that
// workflow finishes; Fetch rekeys them in memory. A run whose test selection was not
// due to record one of them uploads none, and commit's tree then has what
// the record of its first parent holds, which the record takes, at most
// LandedDepth parents deep. It returns nil without an error when no merged
// pull request landed commit, as for a direct push, when no successful run
// tested its tree, as for a pull request merged behind main or with a red
// or unfinished run, or when an artifact that was due is missing.
func Landed(ctx context.Context, gh GH, commit string) (*Record, error) {
	return landed(ctx, gh, commit, 0)
}

// landed is Landed for a commit depth first parents below the one whose
// record is sought.
func landed(ctx context.Context, gh GH, commit string, depth int) (*Record, error) {
	c, err := commitOf(ctx, gh, commit)
	if err != nil {
		return nil, err
	}
	pull, err := LandedPull(ctx, gh, commit)
	if err != nil || pull.Number == 0 {
		return nil, err
	}
	runs, err := passedRuns(ctx, gh, pull.Head)
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		rec, err := recordOf(ctx, gh, run, c.Tree.SHA)
		if err != nil {
			return nil, err
		}
		if rec != nil {
			rec.Commit = commit
			return carry(ctx, gh, rec, c, depth)
		}
	}
	return nil, nil //nolint:nilnil // no successful run tested the tree
}

// Pull is the merged pull request that landed a main commit: its number
// and the final head its gate runs tested.
type Pull struct {
	Number int
	Head   string
}

// LandedPull returns the merged pull request that landed commit, or a
// Pull of number 0 when none did, as for a direct push.
func LandedPull(ctx context.Context, gh GH, commit string) (Pull, error) {
	var pulls []pullRef
	if err := api(ctx, gh, "repos/{owner}/{repo}/commits/"+commit+"/pulls", &pulls); err != nil {
		return Pull{}, err
	}
	i := slices.IndexFunc(pulls, func(p pullRef) bool { return p.MergedAt != nil })
	if i < 0 {
		return Pull{}, nil
	}
	var pull struct {
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := api(ctx, gh, fmt.Sprintf("repos/{owner}/{repo}/pulls/%d", pulls[i].Number), &pull); err != nil {
		return Pull{}, err
	}
	return Pull{Number: pulls[i].Number, Head: pull.Head.SHA}, nil
}

// carry fills each artifact rec's run was not due to upload from the
// record of c's first parent, or returns nil when it has none within
// LandedDepth.
func carry(ctx context.Context, gh GH, rec *Record, c gitCommit, depth int) (*Record, error) {
	if rec.Maps.ID != 0 && rec.Baseline.ID != 0 {
		return rec, nil
	}
	if depth >= LandedDepth || len(c.Parents) == 0 {
		return nil, nil //nolint:nilnil // no parent within reach to carry from
	}
	parent := c.Parents[0].SHA
	prev, err := Published(ctx, gh, parent)
	if err == nil && prev == nil {
		prev, err = landed(ctx, gh, parent, depth+1)
	}
	if err != nil || prev == nil {
		return nil, err
	}
	if rec.Maps.ID == 0 {
		rec.Maps = Artifact{ID: prev.Maps.ID, Name: prev.Maps.Name, From: parent}
	}
	if rec.Baseline.ID == 0 {
		rec.Baseline = Artifact{ID: prev.Baseline.ID, Name: prev.Baseline.Name, From: parent}
	}
	return rec, nil
}

// passedRuns lists the successful pull-request runs of the gate workflow
// at head, newest first: by run number, then attempt.
func passedRuns(ctx context.Context, gh GH, head string) ([]int64, error) {
	var listing struct {
		Runs []workflowRun `json:"workflow_runs"` //nolint:tagliatelle // GitHub's spelling
	}
	path := "repos/{owner}/{repo}/actions/workflows/" + GateWorkflow +
		"/runs?event=pull_request&status=success&head_sha=" + head + "&per_page=20"
	if err := api(ctx, gh, path, &listing); err != nil {
		return nil, err
	}
	runs := slices.DeleteFunc(listing.Runs, func(r workflowRun) bool { return r.Conclusion != "success" })
	slices.SortStableFunc(runs, func(a, b workflowRun) int {
		return cmp.Or(cmp.Compare(b.Number, a.Number), cmp.Compare(b.Attempt, a.Attempt))
	})
	ids := make([]int64, 0, len(runs))
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	return ids, nil
}

// artifactPage is how many artifacts one page of a run's listing holds,
// GitHub's maximum. A quality-gate run uploads close to that many, one per
// job and system, so a run with more holds its record on a later page.
const artifactPage = 100

// storedSelection is what a record reads of a run's sel: the merge commit it
// selected, what the run was due to record, and the Go tests' mode. A test selection
// without records, of an older schema, was due to record both, and its
// run packed whenever its tests ran.
type storedSelection struct {
	Head    string `json:"head"`
	Records *struct {
		Coverage bool `json:"coverage"`
		Reads    bool `json:"reads"`
	} `json:"records"`
	Go struct {
		Tests struct {
			Mode string `json:"mode"`
		} `json:"tests"`
	} `json:"go"`
}

// testsAll is the test selection's Go tests mode in which every package runs, the
// one mode whose run packs Go cache entries.
const testsAll = "all"

// recordOf returns the record run left when the merge commit its test selection
// names has tree: its unexpired selection-maps-<M> and
// coverage-baseline-<M> artifacts, read page by page, where an artifact
// the test selection was not due to record may be missing and then has ID 0. A run
// without a test selection artifact, whose test selection tested another tree, or that lacks
// an artifact it was due to upload, left no record of tree.
func recordOf(ctx context.Context, gh GH, run int64, tree string) (*Record, error) {
	ids, err := runArtifacts(ctx, gh, run)
	if err != nil || ids[SelectionArtifact] == 0 {
		return nil, err
	}
	p, err := downloadSelection(ctx, gh, ids[SelectionArtifact])
	if err != nil {
		return nil, err
	}
	if !commitPattern.MatchString(p.Head) {
		return nil, nil //nolint:nilnil // the test selection selected the working tree, not a merge commit
	}
	c, err := commitOf(ctx, gh, p.Head)
	if err != nil {
		return nil, err
	}
	if c.Tree.SHA != tree {
		return nil, nil //nolint:nilnil // the run tested another tree
	}
	dueMaps, dueBaseline := true, true
	if p.Records != nil {
		dueMaps, dueBaseline = p.Records.Reads, p.Records.Coverage
	}
	rec := &Record{
		Run: run, Merge: p.Head, Landed: true, Packs: p.Records == nil || p.Go.Tests.Mode == testsAll,
		Maps: Artifact{ID: ids[ArtifactPrefix+p.Head], Name: p.Head}, Baseline: Artifact{ID: ids[BaselinePrefix+p.Head], Name: p.Head},
	}
	if rec.Maps.ID == 0 && dueMaps || rec.Baseline.ID == 0 && dueBaseline {
		return nil, nil //nolint:nilnil // an artifact the run was due to upload is missing
	}
	if rec.Maps.ID == 0 {
		rec.Maps.Name = ""
	}
	if rec.Baseline.ID == 0 {
		rec.Baseline.Name = ""
	}
	return rec, nil
}

// runArtifacts returns the IDs of run's unexpired artifacts by name.
func runArtifacts(ctx context.Context, gh GH, run int64) (map[string]int64, error) {
	artifacts, err := listArtifacts(ctx, gh, run)
	if err != nil {
		return nil, err
	}
	ids := map[string]int64{}
	for _, a := range artifacts {
		if !a.Expired {
			ids[a.Name] = a.ID
		}
	}
	return ids, nil
}

// listArtifacts returns run's artifacts, read page by page until a page is
// not full.
func listArtifacts(ctx context.Context, gh GH, run int64) ([]artifact, error) {
	var out []artifact
	for page := 1; ; page++ {
		var listing struct {
			Artifacts []artifact `json:"artifacts"`
		}
		path := fmt.Sprintf("repos/{owner}/{repo}/actions/runs/%d/artifacts?per_page=%d&page=%d", run, artifactPage, page)
		if err := api(ctx, gh, path, &listing); err != nil {
			return nil, err
		}
		out = append(out, listing.Artifacts...)
		if len(listing.Artifacts) < artifactPage {
			return out, nil
		}
	}
}

// downloadSelection downloads the test selection artifact id and decodes its SelectionFile.
func downloadSelection(ctx context.Context, gh GH, id int64) (*storedSelection, error) {
	archive, err := gh(ctx, "api", fmt.Sprintf("repos/{owner}/{repo}/actions/artifacts/%d/zip", id))
	if err != nil {
		return nil, fmt.Errorf("%w: download the %s artifact: %w", ErrMaps, SelectionArtifact, err)
	}
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("%w: the %s artifact: %w", ErrMaps, SelectionArtifact, err)
	}
	for _, f := range zr.File {
		if f.Name != SelectionFile {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrMaps, SelectionFile, err)
		}
		raw, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrMaps, SelectionFile, err)
		}
		var p storedSelection
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrMaps, SelectionFile, err)
		}
		return &p, nil
	}
	return nil, fmt.Errorf("%w: the %s artifact has no %s", ErrMaps, SelectionArtifact, SelectionFile)
}

// gitCommit is what the API's commit holds of a commit: its tree and its
// parents, the first parent first.
type gitCommit struct {
	Tree struct {
		SHA string `json:"sha"`
	} `json:"tree"`
	Parents []struct {
		SHA string `json:"sha"`
	} `json:"parents"`
}

// commitOf returns commit's tree and parents through the API: a pull
// request's merge commit is in no local clone.
func commitOf(ctx context.Context, gh GH, commit string) (gitCommit, error) {
	var c gitCommit
	path := "repos/{owner}/{repo}/git/commits/" + commit
	if err := api(ctx, gh, path, &c); err != nil {
		return c, err
	}
	if c.Tree.SHA == "" {
		return c, fmt.Errorf("%w: %s names no tree", ErrMaps, path)
	}
	return c, nil
}

// Recorded returns the record of commit: the published one, else, when
// landed is true, the landed one, else nil.
func Recorded(ctx context.Context, gh GH, commit string, landed bool) (*Record, error) {
	rec, err := Published(ctx, gh, commit)
	if err != nil || rec != nil || !landed {
		return rec, err
	}
	return Landed(ctx, gh, commit)
}

// Require returns the record of commit, published or landed, and
// ErrNoRecord when there is none. It substitutes an ancestor's artifact
// only where Landed does, for one the run that landed commit was not due
// to record; a caller that republishes what it fetched under commit would
// otherwise publish another tree's coverage as commit's.
func Require(ctx context.Context, gh GH, commit string) (*Record, error) {
	rec, err := Recorded(ctx, gh, commit, true)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, fmt.Errorf("%w of %s: no pull-request run tested its tree", ErrNoRecord, commit)
	}
	return rec, nil
}

// Download returns the read map of rec's maps artifact, keyed by rec's
// commit. The artifact must name rec.Maps.Name: a landed record's maps
// name the merge commit its run tested, and Rekey moves them to the main
// commit of the same tree.
func Download(ctx context.Context, gh GH, rec *Record) (*Maps, error) {
	name := ArtifactPrefix + rec.Maps.Name
	archive, err := gh(ctx, "api", fmt.Sprintf("repos/{owner}/{repo}/actions/artifacts/%d/zip", rec.Maps.ID))
	if err != nil {
		return nil, fmt.Errorf("%w: download %s: %w", ErrMaps, name, err)
	}
	m, err := unpack(archive)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if m.Commit != rec.Maps.Name {
		return nil, fmt.Errorf("%w: %s records commit %s", ErrMaps, name, m.Commit)
	}
	Rekey(m, rec.Commit)
	return m, nil
}

// Rekey moves the read map m to commit, a main commit whose tree is the
// one m was recorded on. The entries carry no commit, so the map's is the
// only one.
func Rekey(m *Maps, commit string) { m.Commit = commit }

// pullRef is an entry of the pull requests associated with a commit.
type pullRef struct {
	Number   int     `json:"number"`
	MergedAt *string `json:"merged_at"` //nolint:tagliatelle // GitHub's spelling
}

// workflowRun is an entry of a workflow's run listing.
type workflowRun struct {
	ID         int64  `json:"id"`
	Number     int64  `json:"run_number"`  //nolint:tagliatelle // GitHub's spelling
	Attempt    int64  `json:"run_attempt"` //nolint:tagliatelle // as above
	Conclusion string `json:"conclusion"`
}
