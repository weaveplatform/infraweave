package testselection

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/gocache"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/readmap"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
)

// The timeline of a release pull request whose merge base B landed before
// its own run passed: the landed run starts, B is merged, and the release
// pull request's test selection reaches the wait 13 and a half minutes
// after the landed run started.
var (
	landedStarted = time.Date(2026, 12, 20, 19, 5, 32, 0, time.UTC)
	selectionAt   = time.Date(2026, 12, 20, 19, 19, 0, 0, time.UTC)
	landedPassed  = time.Date(2026, 12, 20, 19, 44, 17, 0, time.UTC)
)

// landedHead is the final head of the pull request landedGH serves.
var landedHead = strings.Repeat("e", 40)

// landedRun is a chi model of the Actions API's listing of the gate's
// pull-request runs on the landed pull request's final head, against an
// injected clock: run 90 is in progress from landedStarted until ends,
// and then completed with conclusion. When it ends successfully, the hub
// lists it among the head's successful runs, as GitHub does, so the run's
// landed record appears then.
type landedRun struct {
	t          *testing.T
	now        time.Time
	ends       time.Time
	conclusion string
	hub        *hub
	sleeps     []time.Duration
	// recorded, when set, is when the publish run of recordedCommit's
	// push, which runs the gate on the pushed commit, publishes its record;
	// the run is in progress from landedStarted on.
	recorded       time.Time
	recordedCommit string
}

// successPath is the hub's listing of the landed head's successful runs.
var successPath = "actions/workflows/" + selection.GateWorkflow + "/runs?event=pull_request&status=success&head_sha=" + landedHead + "&per_page=20"

func newLandedRun(t *testing.T, h *hub, ends time.Time, conclusion string) *landedRun {
	t.Helper()
	l := &landedRun{t: t, now: selectionAt, ends: ends, conclusion: conclusion, hub: h}
	l.list()
	return l
}

// list sets the hub's successful runs to what GitHub lists at l.now.
func (l *landedRun) list() {
	if !l.recorded.IsZero() && !l.now.Before(l.recorded) {
		l.hub.publishedGH(l.t, l.recordedCommit)
	}
	if !l.now.Before(l.ends) && l.conclusion == "success" {
		l.hub.paths[successPath] = `{"workflow_runs":[{"id":90,"run_number":1,"run_attempt":1,"conclusion":"success"}]}`
		return
	}
	l.hub.paths[successPath] = `{"workflow_runs":[]}`
}

func (l *landedRun) Now() time.Time { return l.now }

func (l *landedRun) Sleep(_ context.Context, d time.Duration) error {
	l.sleeps = append(l.sleeps, d)
	l.now = l.now.Add(d)
	l.list()
	return nil
}

func (l *landedRun) server() *httptest.Server {
	r := chi.NewRouter()
	r.Get("/repos/{owner}/{repo}/actions/workflows/{workflow}/runs", func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		if chi.URLParam(req, "workflow") == gocache.PublishWorkflow {
			runs := []any{}
			if !l.recorded.IsZero() {
				runs = append(runs, map[string]any{"id": 95, "status": "in_progress", "run_started_at": landedStarted.Format(time.RFC3339)})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(runs), "workflow_runs": runs})
			return
		}
		if chi.URLParam(req, "workflow") != selection.GateWorkflow || q.Get("event") != "pull_request" || q.Get("head_sha") != landedHead {
			l.t.Errorf("the runs read asks for %s, event %q, head %q", chi.URLParam(req, "workflow"), q.Get("event"), q.Get("head_sha"))
		}
		run := map[string]any{"id": 90, "status": "in_progress", "run_started_at": landedStarted.Format(time.RFC3339)}
		if !l.now.Before(l.ends) {
			run["status"], run["conclusion"] = "completed", l.conclusion
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 1, "workflow_runs": []any{run}})
	})
	srv := httptest.NewServer(r)
	l.t.Cleanup(srv.Close)
	return srv
}

// wait runs the wait for commit against h and l, as the gate's test
// selection job does before it selects.
func (l *landedRun) wait(t *testing.T, commit string) readmap.Waited {
	t.Helper()
	srv := l.server()
	runs, err := gocache.NewRuns("token", "owner/repo", srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	publish, err := gocache.NewActions("token", "owner/repo", srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	w := readmap.Waiter{GH: l.hub.gh(""), Runs: runs, Publish: publish, Now: l.Now, Sleep: l.Sleep}
	got, err := w.Wait(t.Context(), commit)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range l.sleeps {
		if d <= 0 || d > gocache.PollInterval {
			t.Errorf("a pause of %s; each is at most %s", d, gocache.PollInterval)
		}
	}
	return got
}

// A release pull request opened after B merged, while the run that landed
// B is still running, waits for that run, and once it passes diffs from
// B with its landed record: the change to CHANGELOG.md alone is class
// release-only.
func TestUnitSelectionWaitsForTheLandedRunAndDiffsFromTheMergeBase(t *testing.T) {
	t.Parallel()
	dir, a, b := history(t)
	h := newHub().publishedGH(t, a).landedGH(t, b, strings.Repeat("f", 40), "tree-of-"+b, 90)
	l := newLandedRun(t, h, landedPassed, "success")
	got := l.wait(t, b)
	if got.Outcome != readmap.LandedPassed || got.Record == nil || got.Waited != 26*time.Minute {
		t.Fatalf("wait = %+v; want the landed run passed after 26m, with B's record", got)
	}
	if line := got.String(); !strings.Contains(line, "landed run 90 of pull request #5 passed") || !strings.Contains(line, "waited 26m0s") {
		t.Errorf("the summary line %q names neither the passed run nor the wait", line)
	}
	p := selectionWith(t, dir, b, h)
	if p.Base != b || p.Maps == nil || *p.Maps != b || p.Unrecorded != nil || p.Class != ClassReleaseOnly {
		t.Fatalf("sel = base %s, maps %v, unrecorded %v, class %q; want class %s from B %s", p.Base, p.Maps, p.Unrecorded, p.Class, ClassReleaseOnly, b)
	}
	want{}.check(t, p)
}

// A landed run that has not passed LandedBound after it started ends the
// wait, and one that ends red ends it at once: either way no landed
// record of B comes, so the test selection diffs from A, the newest
// recorded ancestor, selects what B changed, and names B. The summary
// line says the wait ran out, or that the landed run failed.
func TestUnitSelectionFallsBackWhenTheLandedRunDoesNotPassWithinTheBound(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		ends       time.Time
		conclusion string
		outcome    readmap.WaitOutcome
		waited     time.Duration
		line       string
	}{
		"the bound passes first": {
			ends: landedStarted.Add(readmap.LandedBound + 10*time.Minute), conclusion: "success",
			outcome: readmap.LandedBoundPassed, waited: landedStarted.Add(readmap.LandedBound).Sub(selectionAt),
			line: "Selection maps wait: ran out: landed run 90 of pull request #5 had not passed 45m0s after it started",
		},
		"the landed run ends red": {
			ends: landedPassed, conclusion: "failure",
			outcome: readmap.LandedFailed, waited: 26 * time.Minute,
			line: "Selection maps wait: landed run 90 of pull request #5 ended failure, so it records nothing of ",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, a, b := history(t)
			h := newHub().publishedGH(t, a).landedGH(t, b, strings.Repeat("f", 40), "tree-of-"+b, 90)
			l := newLandedRun(t, h, tc.ends, tc.conclusion)
			got := l.wait(t, b)
			if got.Outcome != tc.outcome || got.Waited != tc.waited || got.Record != nil {
				t.Fatalf("wait = %+v; want outcome %d after %s, with no record", got, tc.outcome, tc.waited)
			}
			fallback := "the selection diffs from the newest recorded ancestor and names " + b
			if line := got.String(); !strings.HasPrefix(line, tc.line) || !strings.Contains(line, fallback) || !strings.Contains(line, "waited "+tc.waited.String()) {
				t.Errorf("the summary line %q; want %q, %q and the time waited", line, tc.line, fallback)
			}
			p := selectionWith(t, dir, b, h)
			if p.Everything != nil || p.Base != a || p.Unrecorded == nil || *p.Unrecorded != b || p.Class != "" {
				t.Fatalf("sel = everything %v, base %s, unrecorded %v, class %q; want the diff from A %s naming B", p.Everything, p.Base, p.Unrecorded, p.Class, a)
			}
			if got := partitionNames(p.Features); !slices.Equal(got, []string{"terraform", "core"}) {
				t.Errorf("parallel job partitions %v; B changed internal/top, which the server binary links", got)
			}
			var text bytes.Buffer
			if err := p.WriteText(&text); err != nil || !strings.HasPrefix(text.String(), "no pull request run recorded "+b+"; selecting from "+a+"\n") {
				t.Errorf("the test selection (%v) does not name B first:\n%s", err, text.String())
			}
		})
	}
}

// A merge base no pull request landed, as a direct push, and one that has
// a record already, are not waited for: no read of the runs pauses.
func TestUnitSelectionWaitsForNoRunWhenNothingWillRecordOrTheBaseIsRecorded(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		hub     func(t *testing.T, b string) *hub
		outcome readmap.WaitOutcome
		line    string
	}{
		"a direct push": {
			hub:     func(*testing.T, string) *hub { return newHub() },
			outcome: readmap.NoLandedPull, line: "Selection maps wait: no merged pull request landed ",
		},
		"a published record": {
			hub:     func(t *testing.T, b string) *hub { return newHub().publishedGH(t, b) },
			outcome: readmap.Recorded, line: "Selection maps wait: not needed: ",
		},
		"a landed record": {
			hub: func(t *testing.T, b string) *hub {
				return newHub().landedGH(t, b, strings.Repeat("f", 40), "tree-of-"+b, 90)
			},
			outcome: readmap.Recorded, line: "Selection maps wait: not needed: ",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := strings.Repeat("b", 40)
			h := tc.hub(t, b)
			l := &landedRun{t: t, now: selectionAt, ends: landedPassed, conclusion: "success", hub: h}
			got := l.wait(t, b)
			if got.Outcome != tc.outcome || len(l.sleeps) != 0 || got.Waited != 0 {
				t.Fatalf("wait = %+v after pauses %v; want outcome %d at once", got, l.sleeps, tc.outcome)
			}
			if line := got.String(); !strings.HasPrefix(line, tc.line) || !strings.HasSuffix(line, "no wait.") {
				t.Errorf("the summary line %q; want %q and no wait", line, tc.line)
			}
		})
	}
}

// A merge base B whose landed run passed on another tree, as a pull
// request merged behind main, is recorded by the publish run of its push,
// which runs the gate on B: the wait goes on to that run, and once B's
// record is published the test selection diffs from B, so what landed
// since A stays out of this change's selection.
func TestUnitSelectionWaitsForThePushTimeRecordingOfTheMergeBase(t *testing.T) {
	t.Parallel()
	dir, a, b := history(t)
	h := newHub().publishedGH(t, a).landedGH(t, b, strings.Repeat("f", 40), "another-tree", 90)
	l := newLandedRun(t, h, selectionAt, "success")
	l.recorded, l.recordedCommit = selectionAt.Add(30*time.Minute), b
	got := l.wait(t, b)
	if got.Outcome != readmap.LandedPassed || got.Publish != readmap.PublishRecorded || got.Record == nil || got.Waited != 30*time.Minute {
		t.Fatalf("wait = %+v; want the landed run's other tree, then B's published record after 30m", got)
	}
	if line := got.String(); !strings.Contains(line, "publish run 95 recorded "+b+" on the push") {
		t.Errorf("the summary line %q does not name the publish run's record", line)
	}
	p := selectionWith(t, dir, b, h)
	if p.Base != b || p.Maps == nil || *p.Maps != b || p.Unrecorded != nil || p.Class != ClassReleaseOnly {
		t.Fatalf("sel = base %s, maps %v, unrecorded %v, class %q; want class %s from B %s", p.Base, p.Maps, p.Unrecorded, p.Class, ClassReleaseOnly, b)
	}
}
