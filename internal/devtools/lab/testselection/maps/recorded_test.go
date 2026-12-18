package maps

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// site is a fake GitHub API: each gh api path answers with its body or
// fails with its error, and any other path fails as not found.
type site struct {
	paths  map[string]string
	errors map[string]error
	zips   map[int64][]byte
	calls  []string
}

func newSite() *site {
	return &site{paths: map[string]string{}, errors: map[string]error{}, zips: map[int64][]byte{}}
}

func (s *site) gh(_ context.Context, args ...string) ([]byte, error) {
	path := strings.TrimPrefix(args[len(args)-1], "repos/{owner}/{repo}/")
	s.calls = append(s.calls, path)
	if err := s.errors[path]; err != nil {
		return nil, err
	}
	if body, ok := s.paths[path]; ok {
		return []byte(body), nil
	}
	var id int64
	if _, err := fmt.Sscanf(path, "actions/artifacts/%d/zip", &id); err == nil && s.zips[id] != nil {
		return s.zips[id], nil
	}
	return nil, errors.New("HTTP 404: " + path)
}

// listing is the artifact listing path of name.
func listing(name string) string { return "actions/artifacts?name=" + name + "&per_page=100" }

const (
	landedCommit = "1111111111111111111111111111111111111111"
	mergeCommit  = "2222222222222222222222222222222222222222"
	rerunMerge   = "3333333333333333333333333333333333333333"
	prHead       = "4444444444444444444444444444444444444444"
)

// runsPath lists the successful pull-request runs of prHead.
var runsPath = "actions/workflows/" + GateWorkflow + "/runs?event=pull_request&status=success&head_sha=" + prHead + "&per_page=20"

// landedSite is a site where the pull request at prHead landed as
// landedCommit and its runs 10, which tested mergeCommit, and 11, a
// re-run that tested newerTree, both passed.
func landedSite(t *testing.T, newerTree string) *site {
	t.Helper()
	s := newSite()
	s.paths["git/commits/"+landedCommit] = `{"tree":{"sha":"landed-tree"}}`
	s.paths["git/commits/"+mergeCommit] = `{"tree":{"sha":"landed-tree"}}`
	s.paths["git/commits/"+rerunMerge] = `{"tree":{"sha":"` + newerTree + `"}}`
	s.paths["commits/"+landedCommit+"/pulls"] = `[{"number":3,"merged_at":null},{"number":4,"merged_at":"2026-12-01T00:00:00Z"}]`
	s.paths["pulls/4"] = `{"head":{"sha":"` + prHead + `"}}`
	s.paths[runsPath] = `{"workflow_runs":[` +
		`{"id":10,"run_number":7,"run_attempt":1,"conclusion":"success"},` +
		`{"id":11,"run_number":7,"run_attempt":2,"conclusion":"success"}]}`
	s.paths["actions/runs/10/artifacts?per_page=100&page=1"] = `{"artifacts":[` +
		`{"id":20,"name":"cover-unit-linux","expired":false},` +
		`{"id":23,"name":"` + SelectionArtifact + `","expired":false},` +
		`{"id":21,"name":"` + ArtifactPrefix + mergeCommit + `","expired":false},` +
		`{"id":22,"name":"` + BaselinePrefix + mergeCommit + `","expired":false}]}`
	s.paths["actions/runs/11/artifacts?per_page=100&page=1"] = `{"artifacts":[` +
		`{"id":33,"name":"` + SelectionArtifact + `","expired":false},` +
		`{"id":31,"name":"` + ArtifactPrefix + rerunMerge + `","expired":false},` +
		`{"id":32,"name":"` + BaselinePrefix + rerunMerge + `","expired":false}]}`
	s.zips[23] = selectionZip(t, mergeCommit, `{"coverage":true,"reads":true}`, "all")
	s.zips[33] = selectionZip(t, rerunMerge, `{"coverage":true,"reads":true}`, "all")
	s.zips[21] = archive(t, map[string][]byte{ReadsFile: []byte(strings.ReplaceAll(string(fixture(t)), commit, mergeCommit))})
	return s
}

// An artifact of the right name counts only when a run on main of this
// repository uploaded it: a run of another branch, a cloud-run/ branch
// included, or of a fork's head tested a tree main never held.
func TestUnitPublishedIgnoresArtifactsOfOtherBranchesAndForks(t *testing.T) {
	run := func(id int64, branch string, head int64) string {
		return fmt.Sprintf(`"workflow_run":{"id":%d,"repository_id":1,"head_repository_id":%d,"head_branch":"%s"}`, id, head, branch)
	}
	entry := func(id int64, name, created, run string) string {
		return fmt.Sprintf(`{"id":%d,"name":"%s","expired":false,"created_at":"%s",%s}`, id, name, created, run)
	}
	maps, base := ArtifactPrefix+commit, BaselinePrefix+commit
	s := newSite()
	s.paths[listing(maps)] = `{"artifacts":[` +
		entry(5, maps, "2026-12-05T00:00:00Z", run(55, "feature", 1)) + "," +
		entry(6, maps, "2026-12-06T00:00:00Z", run(56, "cloud-run/fix", 1)) + "," +
		entry(7, maps, "2026-12-07T00:00:00Z", run(57, "main", 2)) + "," +
		entry(8, maps, "2026-12-08T00:00:00Z", `"workflow_run":{"id":58,"head_branch":"main"}`) + "," +
		entry(2, maps, "2026-12-01T00:00:00Z", run(52, "main", 1)) + "," +
		entry(3, maps, "2026-12-02T00:00:00Z", run(53, "main", 1)) + "," +
		`{"id":4,"name":"` + maps + `","expired":true,"created_at":"2026-12-04T00:00:00Z",` + run(54, "main", 1) + `}]}`
	s.paths[listing(base)] = `{"artifacts":[` + entry(9, base, "2026-12-01T00:00:00Z", run(52, "main", 1)) + `]}`
	rec, err := Published(t.Context(), s.gh, commit)
	if err != nil || rec == nil || *rec != (Record{Commit: commit, Run: 53, Maps: Artifact{ID: 3, Name: commit}, Baseline: Artifact{ID: 9, Name: commit}}) {
		t.Fatalf("Published = %+v, %v; want the newest unexpired artifacts of main's runs", rec, err)
	}
	s.paths[listing(base)] = `{"artifacts":[` + entry(9, base, "2026-12-01T00:00:00Z", run(59, "feature", 1)) + `]}`
	if rec, err := Published(t.Context(), s.gh, commit); err != nil || rec != nil {
		t.Errorf("Published with a baseline of another branch alone = %+v, %v; want none", rec, err)
	}
	s.errors[listing(base)] = errors.New("HTTP 502")
	if _, err := Published(t.Context(), s.gh, commit); !errors.Is(err, ErrMaps) {
		t.Errorf("a failing listing: %v", err)
	}
}

// The landed record is the newest passing run whose merge commit has the
// landed commit's tree: a re-run after main moved tested another tree.
func TestUnitLandedMatchesTheRunByTree(t *testing.T) {
	s := landedSite(t, "a-newer-main's-tree")
	rec, err := Landed(t.Context(), s.gh, landedCommit)
	want := Record{
		Commit: landedCommit, Run: 10, Merge: mergeCommit, Landed: true, Packs: true,
		Maps: Artifact{ID: 21, Name: mergeCommit}, Baseline: Artifact{ID: 22, Name: mergeCommit},
	}
	if err != nil || rec == nil || *rec != want {
		t.Fatalf("Landed = %+v, %v; want %+v", rec, err, want)
	}
	m, err := Download(t.Context(), s.gh, rec)
	if err != nil || m.Commit != landedCommit || len(m.Reads) == 0 {
		t.Errorf("Download = %+v, %v; want the merge commit's maps rekeyed to %s", m, err, landedCommit)
	}
	s = landedSite(t, "landed-tree")
	if rec, err := Landed(t.Context(), s.gh, landedCommit); err != nil || rec == nil || rec.Run != 11 || rec.Merge != rerunMerge {
		t.Errorf("Landed with both runs on the tree = %+v, %v; want the newest attempt, run 11", rec, err)
	}
	s = landedSite(t, "a-newer-main's-tree")
	s.paths["commits/"+landedCommit+"/pulls"] = `[{"number":3,"merged_at":null}]`
	if rec, err := Landed(t.Context(), s.gh, landedCommit); err != nil || rec != nil {
		t.Errorf("Landed without a merged pull request = %+v, %v; want none", rec, err)
	}
	s = landedSite(t, "a-newer-main's-tree")
	s.paths["git/commits/"+mergeCommit] = `{"tree":{"sha":"behind-main"}}`
	if rec, err := Landed(t.Context(), s.gh, landedCommit); err != nil || rec != nil {
		t.Errorf("Landed of a pull request merged behind main = %+v, %v; want none", rec, err)
	}
	s = landedSite(t, "a-newer-main's-tree")
	s.paths["actions/runs/10/artifacts?per_page=100&page=1"] = `{"artifacts":[` +
		`{"id":21,"name":"` + ArtifactPrefix + mergeCommit + `","expired":false},` +
		`{"id":22,"name":"` + BaselinePrefix + mergeCommit + `","expired":true}]}`
	if rec, err := Landed(t.Context(), s.gh, landedCommit); err != nil || rec != nil {
		t.Errorf("Landed of a run whose baseline expired = %+v, %v; want none", rec, err)
	}
}

// Only a successful run records: a pull request merged with its run red
// or still running has no landed record.
func TestUnitLandedIgnoresARunThatDidNotSucceed(t *testing.T) {
	s := landedSite(t, "landed-tree")
	s.paths[runsPath] = `{"workflow_runs":[` +
		`{"id":10,"run_number":7,"run_attempt":1,"conclusion":"failure"},` +
		`{"id":11,"run_number":8,"run_attempt":1,"conclusion":null}]}`
	if rec, err := Landed(t.Context(), s.gh, landedCommit); err != nil || rec != nil {
		t.Errorf("Landed = %+v, %v; want none", rec, err)
	}
	for _, c := range s.calls {
		if strings.HasPrefix(c, "actions/runs/") {
			t.Errorf("Landed read the artifacts of a run that did not succeed: %s", c)
		}
	}
}

// Each lookup Landed makes fails it, rather than reading as no record.
func TestUnitLandedFailsWhenALookupFails(t *testing.T) {
	for _, path := range []string{
		"git/commits/" + landedCommit, "commits/" + landedCommit + "/pulls", "pulls/4", runsPath,
		"actions/runs/11/artifacts?per_page=100&page=1", "git/commits/" + rerunMerge,
	} {
		s := landedSite(t, "a-newer-main's-tree")
		s.errors[path] = errors.New("HTTP 502")
		if rec, err := Landed(t.Context(), s.gh, landedCommit); !errors.Is(err, ErrMaps) || !strings.Contains(err.Error(), path) {
			t.Errorf("a failing %s: %+v, %v", path, rec, err)
		}
	}
	s := landedSite(t, "a-newer-main's-tree")
	s.paths["git/commits/"+landedCommit] = `{}`
	if _, err := Landed(t.Context(), s.gh, landedCommit); !errors.Is(err, ErrMaps) || !strings.Contains(err.Error(), "names no tree") {
		t.Errorf("a commit without a tree: %v", err)
	}
}

// Fetch takes a landed record only among the newest LandedDepth commits,
// keyed by the main commit, and falls back to the nearest published one.
func TestUnitFetchReadsALandedRecordNearTheMergeBase(t *testing.T) {
	s := landedSite(t, "a-newer-main's-tree")
	s.paths[listing(ArtifactPrefix+landedCommit)] = `{"artifacts":[]}`
	m, err := Fetch(t.Context(), s.gh, []string{landedCommit, commit})
	if err != nil || m.Commit != landedCommit {
		t.Fatalf("Fetch = %+v, %v; want the landed record of %s", m, err, landedCommit)
	}
	var calls []string
	published := fakeGH(map[string][]byte{commit: archive(t, map[string][]byte{ReadsFile: fixture(t)})}, &calls)
	chain := make([]string, 0, LandedDepth+2)
	for i := range LandedDepth {
		chain = append(chain, strings.Repeat(string(rune('5'+i)), 40))
	}
	chain = append(chain, landedCommit, commit)
	both := func(ctx context.Context, args ...string) ([]byte, error) {
		path := strings.TrimPrefix(args[len(args)-1], "repos/{owner}/{repo}/")
		if _, ok := s.paths[path]; ok {
			return s.gh(ctx, args...)
		}
		return published(ctx, args...)
	}
	if m, err := Fetch(t.Context(), both, chain); err != nil || m.Commit != commit {
		t.Errorf("Fetch with the landed record beyond %d commits = %+v, %v; want the published %s", LandedDepth, m, err, commit)
	}
}

// Require refuses a commit without a record with ErrNoRecord, naming it,
// and passes a failing lookup through as itself.
func TestUnitRequireRefusesACommitWithoutARecord(t *testing.T) {
	s := landedSite(t, "a-newer-main's-tree")
	s.paths[listing(ArtifactPrefix+landedCommit)] = `{"artifacts":[]}`
	s.paths["commits/"+landedCommit+"/pulls"] = `[]`
	_, err := Require(t.Context(), s.gh, landedCommit)
	if !errors.Is(err, ErrNoRecord) || err.Error() != "no record of "+landedCommit+": no pull-request run tested its tree" {
		t.Errorf("Require = %v", err)
	}
	s.errors["commits/"+landedCommit+"/pulls"] = errors.New("HTTP 502")
	if _, err := Require(t.Context(), s.gh, landedCommit); errors.Is(err, ErrNoRecord) || !errors.Is(err, ErrMaps) {
		t.Errorf("Require with a failing lookup = %v", err)
	}
	delete(s.errors, "commits/"+landedCommit+"/pulls")
	s.paths["commits/"+landedCommit+"/pulls"] = `[{"number":4,"merged_at":"2026-12-01T00:00:00Z"}]`
	if rec, err := Require(t.Context(), s.gh, landedCommit); err != nil || !rec.Landed {
		t.Errorf("Require of a landed commit = %+v, %v", rec, err)
	}
}

// Download refuses maps that name another commit than the record's, and a
// download that fails.
func TestUnitDownloadRefusesMapsOfAnotherCommit(t *testing.T) {
	s := landedSite(t, "a-newer-main's-tree")
	rec := &Record{Commit: landedCommit, Maps: Artifact{ID: 21, Name: rerunMerge}, Landed: true}
	if _, err := Download(t.Context(), s.gh, rec); !errors.Is(err, ErrMaps) || !strings.Contains(err.Error(), "records commit "+mergeCommit) {
		t.Errorf("Download of another commit's maps: %v", err)
	}
	rec.Maps.ID = 99
	if _, err := Download(t.Context(), s.gh, rec); !errors.Is(err, ErrMaps) {
		t.Errorf("a failing download: %v", err)
	}
}

// A run's listing holds 100 artifacts a page: a run whose first page is
// full of other artifacts keeps its record on the second, which Landed
// reads, and a full last page leads to one more, empty, read.
func TestUnitLandedReadsTheRunsArtifactsPageByPage(t *testing.T) {
	s := landedSite(t, "a-newer-main's-tree")
	first := make([]string, 0, 100)
	for i := range 99 {
		first = append(first, fmt.Sprintf(`{"id":%d,"name":"cover-%d","expired":false}`, 1000+i, i))
	}
	first = append(first, `{"id":22,"name":"`+BaselinePrefix+mergeCommit+`","expired":false}`)
	s.paths["actions/runs/10/artifacts?per_page=100&page=1"] = `{"artifacts":[` + strings.Join(first, ",") + `]}`
	s.paths["actions/runs/10/artifacts?per_page=100&page=2"] = `{"artifacts":[` +
		`{"id":23,"name":"` + SelectionArtifact + `","expired":false},{"id":21,"name":"` + ArtifactPrefix + mergeCommit + `","expired":false}]}`
	rec, err := Landed(t.Context(), s.gh, landedCommit)
	if err != nil || rec == nil || rec.Maps.ID != 21 || rec.Baseline.ID != 22 || rec.Merge != mergeCommit {
		t.Fatalf("Landed with the selection-maps artifact on page 2 = %+v, %v", rec, err)
	}
	s.paths["actions/runs/10/artifacts?per_page=100&page=2"] = `{"artifacts":[]}`
	if rec, err := Landed(t.Context(), s.gh, landedCommit); err != nil || rec != nil {
		t.Errorf("Landed with no selection-maps artifact on any page = %+v, %v", rec, err)
	}
	if !slices.Contains(s.calls, "actions/runs/10/artifacts?per_page=100&page=2") || slices.Contains(s.calls, "actions/runs/10/artifacts?per_page=100&page=3") {
		t.Errorf("pages read: %q; want pages 1 and 2 of run 10", s.calls)
	}
}

// selectionZip is a run's test selection artifact: the test selection of head, with records as its
// JSON, or none when records is empty, and the Go tests' mode.
func selectionZip(t *testing.T, head, records, mode string) []byte {
	t.Helper()
	sel := `{"schema":7,"head":"` + head + `","go":{"tests":{"mode":"` + mode + `"}}`
	if records != "" {
		sel += `,"records":` + records
	}
	return archive(t, map[string][]byte{SelectionFile: []byte(sel + "}")})
}

const parentCommit = "5555555555555555555555555555555555555555"

// recordless makes run 10 of landedSite a run whose test selection recorded what
// records says and that uploaded only uploads, run 11 a run of another
// tree, and landedCommit's first parent parentCommit, whose record main
// published as artifacts 41 and 42.
func recordless(t *testing.T, records string, uploads ...string) *site {
	t.Helper()
	s := landedSite(t, "a-newer-main's-tree")
	s.paths["git/commits/"+landedCommit] = `{"tree":{"sha":"landed-tree"},"parents":[{"sha":"` + parentCommit + `"}]}`
	entries := []string{`{"id":23,"name":"` + SelectionArtifact + `","expired":false}`}
	for i, prefix := range []string{ArtifactPrefix, BaselinePrefix} {
		if slices.Contains(uploads, prefix) {
			entries = append(entries, fmt.Sprintf(`{"id":%d,"name":"%s%s","expired":false}`, 21+i, prefix, mergeCommit))
		}
	}
	s.paths["actions/runs/10/artifacts?per_page=100&page=1"] = `{"artifacts":[` + strings.Join(entries, ",") + `]}`
	s.zips[23] = selectionZip(t, mergeCommit, records, "packages")
	main := `"workflow_run":{"id":70,"repository_id":1,"head_repository_id":1,"head_branch":"main"}`
	for i, prefix := range []string{ArtifactPrefix, BaselinePrefix} {
		s.paths[listing(prefix+parentCommit)] = fmt.Sprintf(`{"artifacts":[{"id":%d,"name":"%s%s","expired":false,"created_at":"2026-12-01T00:00:00Z",%s}]}`,
			41+i, prefix, parentCommit, main)
	}
	s.zips[41] = archive(t, map[string][]byte{ReadsFile: []byte(strings.ReplaceAll(string(fixture(t)), commit, parentCommit))})
	return s
}

// A run whose test selection recorded neither the read map nor the coverage uploads
// neither: the landed commit's tree then has its first parent's record,
// which Landed takes for each, naming the parent, and the maps download
// rekeyed to the landed commit. A run that recorded reads alone keeps its
// own maps and takes the parent's baseline.
func TestUnitLandedCarriesTheParentsRecordWhenTheRunRecordedNothing(t *testing.T) {
	s := recordless(t, `{"coverage":false,"reads":false}`)
	rec, err := Landed(t.Context(), s.gh, landedCommit)
	want := Record{
		Commit: landedCommit, Run: 10, Merge: mergeCommit, Landed: true,
		Maps:     Artifact{ID: 41, Name: parentCommit, From: parentCommit},
		Baseline: Artifact{ID: 42, Name: parentCommit, From: parentCommit},
	}
	if err != nil || rec == nil || *rec != want {
		t.Fatalf("Landed = %+v, %v; want %+v", rec, err, want)
	}
	if m, err := Download(t.Context(), s.gh, rec); err != nil || m.Commit != landedCommit || len(m.Reads) == 0 {
		t.Errorf("Download = %+v, %v; want the parent's maps rekeyed to %s", m, err, landedCommit)
	}

	s = recordless(t, `{"coverage":false,"reads":true}`, ArtifactPrefix)
	rec, err = Landed(t.Context(), s.gh, landedCommit)
	if err != nil || rec == nil || rec.Maps != (Artifact{ID: 21, Name: mergeCommit}) ||
		rec.Baseline != (Artifact{ID: 42, Name: parentCommit, From: parentCommit}) {
		t.Errorf("Landed of a run that recorded reads alone = %+v, %v; want its own maps and the parent's baseline", rec, err)
	}

	// The parent has no published record but a landed one, whose own run
	// recorded nothing either: the chain ends LandedDepth parents deep.
	s = recordless(t, `{"coverage":false,"reads":false}`)
	chain := make([]string, 0, 1+LandedDepth+1)
	chain = append(chain, landedCommit)
	for i := range LandedDepth + 1 {
		chain = append(chain, strings.Repeat(string(rune('a'+i)), 40))
	}
	for i, c := range chain[1:] {
		s.paths["git/commits/"+chain[i]] = `{"tree":{"sha":"landed-tree"},"parents":[{"sha":"` + c + `"}]}`
		s.paths["commits/"+c+"/pulls"] = `[{"number":4,"merged_at":"2026-12-01T00:00:00Z"}]`
	}
	s.paths["git/commits/"+chain[len(chain)-1]] = `{"tree":{"sha":"landed-tree"},"parents":[{"sha":"` + parentCommit + `"}]}`
	for _, c := range chain[1:] {
		s.paths[listing(ArtifactPrefix+c)] = `{"artifacts":[]}`
	}
	if rec, err := Landed(t.Context(), s.gh, landedCommit); err != nil || rec != nil {
		t.Errorf("Landed through %d recordless parents = %+v, %v; want none", LandedDepth+1, rec, err)
	}
}

// An artifact the test selection was due to record and the run did not upload, as
// one that expired or a job that failed to upload, leaves no record: the
// parent's would pass for a tree it does not describe. A test selection of an older
// schema, without records, was due to record both, and a run without a
// test selection artifact is no record at all.
func TestUnitLandedReportsNoRecordWhenADueArtifactIsMissing(t *testing.T) {
	for name, s := range map[string]*site{
		"maps due":           recordless(t, `{"coverage":false,"reads":true}`),
		"baseline due":       recordless(t, `{"coverage":true,"reads":true}`, ArtifactPrefix),
		"no records written": recordless(t, ""),
	} {
		if rec, err := Landed(t.Context(), s.gh, landedCommit); err != nil || rec != nil {
			t.Errorf("%s: Landed = %+v, %v; want none", name, rec, err)
		}
	}
	s := landedSite(t, "a-newer-main's-tree")
	s.zips[23] = selectionZip(t, mergeCommit, "", "")
	if rec, err := Landed(t.Context(), s.gh, landedCommit); err != nil || rec == nil || !rec.Packs || rec.Maps.ID != 21 {
		t.Errorf("Landed of an older test selection's run with both artifacts = %+v, %v; want its own record, packed", rec, err)
	}
	s.paths["actions/runs/10/artifacts?per_page=100&page=1"] = `{"artifacts":[` +
		`{"id":21,"name":"` + ArtifactPrefix + mergeCommit + `","expired":false},` +
		`{"id":22,"name":"` + BaselinePrefix + mergeCommit + `","expired":false}]}`
	if rec, err := Landed(t.Context(), s.gh, landedCommit); err != nil || rec != nil {
		t.Errorf("Landed of a run without a test selection artifact = %+v, %v; want none", rec, err)
	}
	s.zips[23] = archive(t, map[string][]byte{"other.json": []byte("{}")})
	s.paths["actions/runs/10/artifacts?per_page=100&page=1"] = `{"artifacts":[{"id":23,"name":"` + SelectionArtifact + `","expired":false}]}`
	if _, err := Landed(t.Context(), s.gh, landedCommit); !errors.Is(err, ErrMaps) {
		t.Errorf("Landed of a test selection artifact without %s: %v", SelectionFile, err)
	}
}
