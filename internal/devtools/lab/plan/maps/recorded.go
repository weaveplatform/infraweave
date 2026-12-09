package maps

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// LandedDepth is how many first-parent commits, the merge-base first,
// Fetch looks up a landed record for. A landed record stands in for a
// published one only while the publish workflow has not finished, which
// is minutes, so only the newest commits of main can need one.
const LandedDepth = 3

// Mainline is the branch whose runs publish records.
const Mainline = "main"

// GateWorkflow is the workflow whose pull-request runs record the maps and
// the coverage baseline of their merge commit.
const GateWorkflow = "quality-gate.yml"

// ErrNoRecord is returned for a commit no run recorded: no run on main
// published its artifacts, and no successful pull-request run tested its
// tree.
var ErrNoRecord = errors.New("no record")

// Record is the selection-maps and coverage-baseline artifacts that
// describe the tree of a main commit.
type Record struct {
	// Commit is the main commit described.
	Commit string
	// Name is the commit the artifacts' names carry: Commit when main
	// published them, the pull request's merge commit when they are
	// landed.
	Name string
	// Run is the workflow run that uploaded the maps artifact.
	Run int64
	// Maps and Baseline are the artifacts' IDs.
	Maps, Baseline int64
	// Landed is true for the artifacts of the pull-request run that
	// tested the tree Commit holds.
	Landed bool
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
	return &Record{Commit: commit, Name: commit, Run: maps.WorkflowRun.ID, Maps: maps.ID, Baseline: baseline.ID}, nil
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
// the selection-maps-<M> and coverage-baseline-<M> artifacts of its
// newest successful quality-gate run whose merge commit M has the tree of
// commit. The run's maps are its recordings joined with the maps its plan
// read, which is exactly what the publish workflow rekeys and publishes
// under commit, so they are the record of commit before that workflow
// finishes; Fetch rekeys them in memory. It returns nil without an error
// when no merged pull request landed commit, as for a direct push, or no
// successful run tested its tree, as for a pull request merged behind
// main or with a red or unfinished run.
func Landed(ctx context.Context, gh GH, commit string) (*Record, error) {
	tree, err := treeOf(ctx, gh, commit)
	if err != nil {
		return nil, err
	}
	var pulls []pullRef
	if err := api(ctx, gh, "repos/{owner}/{repo}/commits/"+commit+"/pulls", &pulls); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(pulls, func(p pullRef) bool { return p.MergedAt != nil })
	if i < 0 {
		return nil, nil //nolint:nilnil // no pull request landed commit
	}
	var pull struct {
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := api(ctx, gh, fmt.Sprintf("repos/{owner}/{repo}/pulls/%d", pulls[i].Number), &pull); err != nil {
		return nil, err
	}
	runs, err := passedRuns(ctx, gh, pull.Head.SHA)
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		rec, err := recordOf(ctx, gh, run, tree)
		if err != nil || rec != nil {
			if rec != nil {
				rec.Commit = commit
			}
			return rec, err
		}
	}
	return nil, nil //nolint:nilnil // no successful run tested the tree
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

// recordOf returns the record run left when its merge commit has tree:
// its unexpired selection-maps-<M> and coverage-baseline-<M> artifacts,
// read page by page until both are found or a page is not full.
func recordOf(ctx context.Context, gh GH, run int64, tree string) (*Record, error) {
	ids := map[string]int64{}
	var names []string
	for page := 1; ; page++ {
		var listing struct {
			Artifacts []artifact `json:"artifacts"`
		}
		path := fmt.Sprintf("repos/{owner}/{repo}/actions/runs/%d/artifacts?per_page=%d&page=%d", run, artifactPage, page)
		if err := api(ctx, gh, path, &listing); err != nil {
			return nil, err
		}
		for _, a := range listing.Artifacts {
			if a.Expired {
				continue
			}
			ids[a.Name] = a.ID
			if merge, ok := strings.CutPrefix(a.Name, ArtifactPrefix); ok && commitPattern.MatchString(merge) {
				names = append(names, merge)
			}
		}
		merge := slices.IndexFunc(names, func(m string) bool { return ids[BaselinePrefix+m] != 0 })
		if merge >= 0 {
			return matchTree(ctx, gh, run, tree, names[merge], ids)
		}
		if len(listing.Artifacts) < artifactPage {
			return nil, nil //nolint:nilnil // the run left no record
		}
	}
}

// matchTree returns the record of run's artifacts of merge when merge has
// tree.
func matchTree(ctx context.Context, gh GH, run int64, tree, merge string, ids map[string]int64) (*Record, error) {
	mergeTree, err := treeOf(ctx, gh, merge)
	if err != nil {
		return nil, err
	}
	if mergeTree != tree {
		return nil, nil //nolint:nilnil // the run tested another tree
	}
	return &Record{Name: merge, Run: run, Maps: ids[ArtifactPrefix+merge], Baseline: ids[BaselinePrefix+merge], Landed: true}, nil
}

// treeOf returns the tree of commit through the API: a pull request's
// merge commit is in no local clone.
func treeOf(ctx context.Context, gh GH, commit string) (string, error) {
	var c struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	path := "repos/{owner}/{repo}/git/commits/" + commit
	if err := api(ctx, gh, path, &c); err != nil {
		return "", err
	}
	if c.Tree.SHA == "" {
		return "", fmt.Errorf("%w: %s names no tree", ErrMaps, path)
	}
	return c.Tree.SHA, nil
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
// ErrNoRecord when there is none. It never substitutes an ancestor's: a
// caller that republishes what it fetched under commit would otherwise
// publish another tree's coverage as commit's.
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
// commit. The artifact must name rec.Name: a landed record's maps name
// the merge commit its run tested, and Rekey moves them to the main
// commit of the same tree.
func Download(ctx context.Context, gh GH, rec *Record) (*Maps, error) {
	name := ArtifactPrefix + rec.Name
	archive, err := gh(ctx, "api", fmt.Sprintf("repos/{owner}/{repo}/actions/artifacts/%d/zip", rec.Maps))
	if err != nil {
		return nil, fmt.Errorf("%w: download %s: %w", ErrMaps, name, err)
	}
	m, err := unpack(archive)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if m.Commit != rec.Name {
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
