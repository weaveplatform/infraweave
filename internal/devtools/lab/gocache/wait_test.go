package gocache_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/gocache"
)

const (
	mergeBase  = "120b6a33f00d0000000000000000000000000000"
	runID      = 49553511473
	fakeToken  = "fixture-token"
	repository = "weaveplatform/infraweave"
)

var systems = []string{"ubuntu-latest", "macos-latest", "windows-latest"}

// clock is the injected time: Sleep moves it on by the pause asked for.
type clock struct {
	mu     sync.Mutex
	now    time.Time
	sleeps []time.Duration
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	return nil
}

// job is a publish run's job as the Actions API lists it.
type job struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion,omitempty"`
}

// publish is a publish run's course from its start: what the run and its
// jobs show at each moment after it. A nil publish is a commit no publish
// run exists for.
type publish struct {
	// show is the run's status and jobs at elapsed after its start.
	show func(elapsed time.Duration) (string, []job)
}

// fakeActions is a chi model of the two Actions API reads the wait makes,
// against the injected clock: the runs of the publish workflow on a push
// of a commit to main, and the latest attempt's jobs of a run.
type fakeActions struct {
	t       *testing.T
	clock   *clock
	started time.Time
	run     *publish
	// broken answers every read with this status when set, and brokenJobs
	// the jobs reads alone.
	broken, brokenJobs int
	// older lists, before the run, an older run of the same commit that
	// ended long ago.
	older bool
	reads struct {
		sync.Mutex
		runs, jobs int
	}
}

func (f *fakeActions) server() *httptest.Server {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("Authorization") != "Bearer "+fakeToken {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if f.broken != 0 {
				http.Error(w, "broken", f.broken)
				return
			}
			next.ServeHTTP(w, req)
		})
	})
	r.Get("/repos/{owner}/{repo}/actions/workflows/{workflow}/runs", f.runs)
	r.Get("/repos/{owner}/{repo}/actions/runs/{run}/jobs", f.jobs)
	srv := httptest.NewServer(r)
	f.t.Cleanup(srv.Close)
	return srv
}

func (f *fakeActions) repository(w http.ResponseWriter, req *http.Request) bool {
	if chi.URLParam(req, "owner")+"/"+chi.URLParam(req, "repo") != repository {
		http.NotFound(w, req)
		return false
	}
	return true
}

func (f *fakeActions) runs(w http.ResponseWriter, req *http.Request) {
	if !f.repository(w, req) {
		return
	}
	f.reads.Lock()
	f.reads.runs++
	f.reads.Unlock()
	q := req.URL.Query()
	if chi.URLParam(req, "workflow") != gocache.PublishWorkflow || q.Get("event") != "push" || q.Get("branch") != "main" {
		f.t.Errorf("the runs read asks for %s, event %q, branch %q", chi.URLParam(req, "workflow"), q.Get("event"), q.Get("branch"))
	}
	type run struct {
		ID           int64  `json:"id"`
		Status       string `json:"status"`
		RunStartedAt string `json:"run_started_at"` //nolint:tagliatelle // GitHub's spelling
	}
	runs := []run{}
	if f.run != nil && q.Get("head_sha") == mergeBase {
		status, _ := f.run.show(f.clock.Now().Sub(f.started))
		if f.older {
			runs = append(runs, run{ID: runID - 1, Status: "completed", RunStartedAt: f.started.Add(-time.Hour).Format(time.RFC3339)})
		}
		runs = append(runs, run{ID: runID, Status: status, RunStartedAt: f.started.Format(time.RFC3339)})
	}
	writeJSON(f.t, w, map[string]any{"total_count": len(runs), "workflow_runs": runs})
}

func (f *fakeActions) jobs(w http.ResponseWriter, req *http.Request) {
	if !f.repository(w, req) {
		return
	}
	f.reads.Lock()
	f.reads.jobs++
	f.reads.Unlock()
	if f.brokenJobs != 0 {
		http.Error(w, "broken", f.brokenJobs)
		return
	}
	if req.URL.Query().Get("filter") != "latest" {
		f.t.Errorf("the jobs read asks for filter %q, not the latest attempt", req.URL.Query().Get("filter"))
	}
	if f.run == nil || chi.URLParam(req, "run") != strconv.Itoa(runID) {
		http.NotFound(w, req)
		return
	}
	_, jobs := f.run.show(f.clock.Now().Sub(f.started))
	writeJSON(f.t, w, map[string]any{"total_count": len(jobs), "jobs": jobs})
}

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Error(err)
	}
}

// leg is the go cache job of a system, as GitHub names a matrix leg.
func leg(system, status, conclusion string) job {
	return job{Name: "Publish Go's go cache (" + system + ")", Status: status, Conclusion: conclusion}
}

// ended returns a leg's state at elapsed for a leg that ends at end.
func ended(system string, elapsed, end time.Duration) job {
	if elapsed < end {
		return leg(system, "in_progress", "")
	}
	return leg(system, "completed", "success")
}

// polled is d rounded up to the poll interval: when a wait that began on
// a poll sees what changed d later.
func polled(d time.Duration) time.Duration {
	return (d + gocache.PollInterval - 1) / gocache.PollInterval * gocache.PollInterval
}

// findTakes is how long the publish run's job that finds the landed run
// takes: the cache jobs exist only after it.
const findTakes = 150 * time.Second

func finding(elapsed time.Duration) (bool, []job) {
	if elapsed < findTakes {
		return true, []job{{Name: "Find the landed run", Status: "in_progress"}}
	}
	return false, []job{{Name: "Find the landed run", Status: "completed", Conclusion: "success"}}
}

// publishing is a publish run whose landed run packed: the Linux leg ends
// 8 minutes after the run starts, macOS 11, Windows 12 and the FIPS leg 20.
var publishing = &publish{show: func(e time.Duration) (string, []job) {
	if running, jobs := finding(e); running {
		return "in_progress", jobs
	}
	_, jobs := finding(e)
	jobs = append(jobs,
		ended("ubuntu-latest", e, 8*time.Minute), ended("macos-latest", e, 11*time.Minute), ended("windows-latest", e, 12*time.Minute),
		job{Name: "Publish Go's fips cache (ubuntu-latest)", Status: "in_progress"},
	)
	if e < 20*time.Minute {
		return "in_progress", jobs
	}
	return "completed", jobs
}}

// packingNothing is a publish run whose landed run packed no cache: its
// cache jobs are skipped once the find job ends.
var packingNothing = &publish{show: func(e time.Duration) (string, []job) {
	if running, jobs := finding(e); running {
		return "in_progress", jobs
	}
	_, jobs := finding(e)
	return "in_progress", append(jobs,
		job{Name: gocache.CacheJobName, Status: "completed", Conclusion: "skipped"},
		job{Name: "Publish Go's tools cache", Status: "in_progress"},
	)
}}

// stuck is a publish run whose go legs never end.
var stuck = &publish{show: func(e time.Duration) (string, []job) {
	_, jobs := finding(e)
	return "in_progress", append(jobs, ended("ubuntu-latest", e, time.Hour), ended("macos-latest", e, time.Hour), ended("windows-latest", e, time.Hour))
}}

// waiting builds a waiter against a fake whose publish run started
// elapsed before the wait begins.
func waiting(t *testing.T, run *publish, elapsed time.Duration) (*fakeActions, *clock, gocache.Waiter) {
	t.Helper()
	c := &clock{now: now}
	f := &fakeActions{t: t, clock: c, started: now.Add(-elapsed), run: run}
	srv := f.server()
	a, err := gocache.NewActions(fakeToken, repository, srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	return f, c, gocache.Waiter{Actions: a, Now: c.Now, Sleep: c.Sleep}
}

func checkSleeps(t *testing.T, c *clock) {
	t.Helper()
	for _, d := range c.sleeps {
		if d <= 0 || d > gocache.PollInterval {
			t.Errorf("a pause of %s; each is at most %s", d, gocache.PollInterval)
		}
	}
}

// A pull request whose test selection reaches the wait 3 minutes after its merge
// base's publish run started waits for that run's go legs and no longer:
// every system's ends 12 minutes after the start, the Linux leg alone 8.
// The FIPS leg, still running, is not waited for.
// An older run of the same commit, ended an hour before, is not the one
// read.
func TestUnitWaitEndsWhenThePublishRunSavesTheGoCaches(t *testing.T) {
	for name, c := range map[string]struct {
		systems []string
		waited  time.Duration
		legs    string
	}{
		"every system": {systems, 9 * time.Minute, "macos-latest success, ubuntu-latest success, windows-latest success"},
		"Linux alone":  {[]string{"ubuntu-latest"}, 5 * time.Minute, "ubuntu-latest success"},
	} {
		t.Run(name, func(t *testing.T) {
			f, clk, w := waiting(t, publishing, 3*time.Minute)
			f.older = true
			r, err := w.Wait(t.Context(), mergeBase, c.systems)
			if err != nil {
				t.Fatal(err)
			}
			if r.Outcome != gocache.CacheJobsEnded || r.Run != runID || r.Waited != c.waited {
				t.Errorf("the wait ended with %+v, want the go cache jobs ended after %s", r, c.waited)
			}
			want := "Go cache wait: publish run 49553511473 of " + mergeBase + " ended its go cache jobs (" + c.legs + "); waited " + c.waited.String() + "."
			if r.String() != want {
				t.Errorf("the line is %q, want %q", r.String(), want)
			}
			checkSleeps(t, clk)
		})
	}
}

// A commit no publish run exists or is queued for gets no wait: the jobs
// restore at once, as without the wait.
func TestUnitWaitDoesNotWaitWithoutAPublishRun(t *testing.T) {
	f, clk, w := waiting(t, nil, 0)
	r, err := w.Wait(t.Context(), mergeBase, systems)
	if err != nil {
		t.Fatal(err)
	}
	if r.Outcome != gocache.NoPublishRun || r.Waited != 0 || len(clk.sleeps) != 0 || f.reads.jobs != 0 {
		t.Errorf("without a publish run the wait ended with %+v after pauses %v and %d jobs reads", r, clk.sleeps, f.reads.jobs)
	}
	if !strings.Contains(r.String(), "no publish run of "+mergeBase+" exists or is queued") || !strings.HasSuffix(r.String(), "no wait.") {
		t.Errorf("the line is %q", r.String())
	}
}

// A publish run whose landed run packed no cache skips its cache jobs once
// it has found the landed run: the wait ends there, and a test selection that comes
// after that does not wait at all.
func TestUnitWaitEndsWhenThePublishRunSavesNoCache(t *testing.T) {
	for name, c := range map[string]struct {
		elapsed, waited time.Duration
	}{
		"while the run finds the landed run": {time.Minute, polled(findTakes - time.Minute)},
		"after it skipped its cache jobs":    {5 * time.Minute, 0},
	} {
		t.Run(name, func(t *testing.T) {
			_, clk, w := waiting(t, packingNothing, c.elapsed)
			r, err := w.Wait(t.Context(), mergeBase, systems)
			if err != nil {
				t.Fatal(err)
			}
			if r.Outcome != gocache.NoCacheJobs || r.Waited != c.waited {
				t.Errorf("the wait ended with %+v, want no cache jobs after %s", r, c.waited)
			}
			if !strings.Contains(r.String(), "saves no go cache; the jobs restore the newest older cache") {
				t.Errorf("the line is %q", r.String())
			}
			checkSleeps(t, clk)
		})
	}
}

// A publish run that ended without its go legs, as one whose find job
// failed, ends the wait; so does one that saved them before the test selection.
func TestUnitWaitEndsAtARunThatHasEnded(t *testing.T) {
	failed := &publish{show: func(time.Duration) (string, []job) {
		return "completed", []job{
			{Name: "Find the landed run", Status: "completed", Conclusion: "failure"},
			{Name: gocache.CacheJobName, Status: "completed", Conclusion: "skipped"},
		}
	}}
	cancelled := &publish{show: func(time.Duration) (string, []job) {
		return "completed", []job{{Name: "Find the landed run", Status: "completed", Conclusion: "cancelled"}}
	}}
	for name, c := range map[string]struct {
		run     *publish
		outcome gocache.Outcome
	}{
		"failed to find the landed run":       {failed, gocache.NoCacheJobs},
		"cancelled before its jobs":           {cancelled, gocache.NoCacheJobs},
		"published before the test selection": {publishing, gocache.CacheJobsEnded},
	} {
		t.Run(name, func(t *testing.T) {
			_, clk, w := waiting(t, c.run, 21*time.Minute)
			r, err := w.Wait(t.Context(), mergeBase, systems)
			if err != nil {
				t.Fatal(err)
			}
			if r.Outcome != c.outcome || r.Waited != 0 || len(clk.sleeps) != 0 {
				t.Errorf("the wait ended with %+v after pauses %v", r, clk.sleeps)
			}
		})
	}
}

// A publish run whose go legs have not ended within the bound of its start
// ends the wait at the bound, the last pause cut to it, and one already
// past the bound gets no wait.
func TestUnitWaitEndsAtTheBound(t *testing.T) {
	for name, c := range map[string]struct {
		elapsed, waited time.Duration
	}{
		"reached during the wait": {3*time.Minute + 20*time.Second, gocache.PublishBound - 3*time.Minute - 20*time.Second},
		"passed before the wait":  {40 * time.Minute, 0},
	} {
		t.Run(name, func(t *testing.T) {
			_, clk, w := waiting(t, stuck, c.elapsed)
			r, err := w.Wait(t.Context(), mergeBase, systems)
			if err != nil {
				t.Fatal(err)
			}
			if r.Outcome != gocache.BoundPassed || r.Waited != c.waited {
				t.Errorf("the wait ended with %+v, want the bound after %s", r, c.waited)
			}
			if got := strings.Join(r.Pending, " "); got != "ubuntu-latest macos-latest windows-latest" {
				t.Errorf("pending %q", got)
			}
			want := "had not saved the go cache of ubuntu-latest, macos-latest, windows-latest 25m0s after it started; the jobs restore the newest older cache"
			if !strings.Contains(r.String(), want) {
				t.Errorf("the line is %q", r.String())
			}
			checkSleeps(t, clk)
			if left := (gocache.PublishBound - c.elapsed) % gocache.PollInterval; c.waited > 0 && clk.sleeps[len(clk.sleeps)-1] != left {
				t.Errorf("the last pause is %s, not the %s left to the bound", clk.sleeps[len(clk.sleeps)-1], left)
			}
		})
	}
}

// A publish run that is queued has no jobs yet; the wait keeps reading
// until they show, and says what it waits for each time that changes.
func TestUnitWaitReadsAQueuedRunUntilItsJobsShow(t *testing.T) {
	queued := &publish{show: func(e time.Duration) (string, []job) {
		if e < time.Minute {
			return "queued", nil
		}
		return publishing.show(e)
	}}
	_, _, w := waiting(t, queued, 0)
	var progress strings.Builder
	w.Progress = &progress
	r, err := w.Wait(t.Context(), mergeBase, []string{"windows-latest"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Outcome != gocache.CacheJobsEnded || r.Waited != 12*time.Minute {
		t.Errorf("the wait ended with %+v", r)
	}
	for _, want := range []string{
		"publish run 49553511473 is queued: waiting for the go cache of windows-latest\n",
		"publish run 49553511473 is in_progress: waiting for the go cache of windows-latest\n",
		"publish run 49553511473 is in_progress: its go cache jobs ended (windows-latest success)\n",
	} {
		if !strings.Contains(progress.String(), want) {
			t.Errorf("the progress lacks %q:\n%s", want, progress.String())
		}
	}
	if n := strings.Count(progress.String(), "\n"); n != 3 {
		t.Errorf("the progress has %d lines, one per change:\n%s", n, progress.String())
	}
}

// A read of the Actions API that fails ends the wait with the error, and
// so does a pause the context ends.
func TestUnitWaitStopsAtAFailedReadOrAnEndedContext(t *testing.T) {
	f, _, w := waiting(t, publishing, 0)
	f.broken = http.StatusInternalServerError
	if _, err := w.Wait(t.Context(), mergeBase, systems); !errors.Is(err, gocache.ErrActions) || !strings.Contains(err.Error(), "HTTP 500") {
		t.Errorf("a failed runs read: %v", err)
	}
	unread := &publish{show: publishing.show}
	f, clk, w := waiting(t, unread, 0)
	w.Sleep = func(ctx context.Context, d time.Duration) error {
		f.broken = http.StatusBadGateway
		return clk.Sleep(ctx, d)
	}
	if _, err := w.Wait(t.Context(), mergeBase, systems); !errors.Is(err, gocache.ErrActions) {
		t.Errorf("a failed read during the wait: %v", err)
	}
	_, _, w = waiting(t, stuck, 0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.Wait(ctx, mergeBase, systems); !errors.Is(err, context.Canceled) {
		t.Errorf("an ended context: %v", err)
	}
	f, _, w = waiting(t, publishing, 0)
	f.brokenJobs = http.StatusForbidden
	if _, err := w.Wait(t.Context(), mergeBase, systems); !errors.Is(err, gocache.ErrActions) || !strings.Contains(err.Error(), "jobs of run 49553511473: HTTP 403") {
		t.Errorf("a failed jobs read: %v", err)
	}
	if _, err := gocache.NewActions(fakeToken, "no-slash", ""); !errors.Is(err, gocache.ErrSettings) {
		t.Errorf("a repository that is not owner/name: %v", err)
	}
}

func TestUnitSleepPausesUntilTheContextEnds(t *testing.T) {
	if err := gocache.Sleep(t.Context(), time.Millisecond); err != nil {
		t.Errorf("a pause: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := gocache.Sleep(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("a pause the context ended: %v", err)
	}
}

// runWait runs gocache wait against the fake with the environment env.
func runWait(t *testing.T, f *fakeActions, s gocache.Settings, env map[string]string) (string, string, error) {
	t.Helper()
	tools := gocache.Tools{Now: f.clock.Now, Sleep: f.clock.Sleep, Getenv: func(k string) string { return env[k] }}
	cmd := gocache.NewCommand(func(*cobra.Command) (gocache.Settings, error) { return s, nil }, tools)
	var out, errOut strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"wait"})
	err := cmd.ExecuteContext(t.Context())
	return out.String(), errOut.String(), err
}

// gocache wait prints the wait's line, refuses settings that would key no
// cache, and turns a GitHub it cannot read into a warning: the test selection job
// goes on and the jobs restore as without a wait.
func TestUnitTheWaitCommandPrintsTheOutcomeAndNeverBlocksOnGitHub(t *testing.T) {
	c := &clock{now: now}
	f := &fakeActions{t: t, clock: c, started: now.Add(-3 * time.Minute), run: publishing}
	srv := f.server()
	env := map[string]string{"GH_TOKEN": fakeToken, "GH_REPO": repository, "GITHUB_API_URL": srv.URL + "/"}
	s := gocache.Settings{Commit: mergeBase, Systems: `["ubuntu-latest","macos-latest","windows-latest"]`}
	out, progress, err := runWait(t, f, s, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "Go cache wait: publish run 49553511473 of "+mergeBase+" ended its go cache jobs") || !strings.HasSuffix(out, "waited 9m0s.\n") {
		t.Errorf("the line is %q", out)
	}
	if !strings.Contains(progress, "waiting for the go cache of ubuntu-latest, macos-latest, windows-latest") {
		t.Errorf("the progress is %q", progress)
	}
	f.broken = http.StatusServiceUnavailable
	out, progress, err = runWait(t, f, s, env)
	if err != nil || !strings.Contains(out, "could not be read, so the jobs restore as without one") || !strings.Contains(progress, "::warning title=gocache wait::") {
		t.Errorf("an unreadable GitHub: %v, %q, %q", err, out, progress)
	}
	f.broken = 0
	for name, c := range map[string]struct {
		s   gocache.Settings
		env map[string]string
	}{
		"a short commit":       {gocache.Settings{Commit: "120b6a33", Systems: s.Systems}, env},
		"systems not JSON":     {gocache.Settings{Commit: mergeBase, Systems: "ubuntu-latest"}, env},
		"no systems":           {gocache.Settings{Commit: mergeBase, Systems: "[]"}, env},
		"an empty system":      {gocache.Settings{Commit: mergeBase, Systems: `[""]`}, env},
		"no token":             {s, map[string]string{"GH_REPO": repository}},
		"a repository unnamed": {s, map[string]string{"GH_TOKEN": fakeToken}},
	} {
		if _, _, err := runWait(t, f, c.s, c.env); !errors.Is(err, gocache.ErrSettings) {
			t.Errorf("%s: %v", name, err)
		}
	}
	failing := errors.New("no settings")
	cmd := gocache.NewCommand(func(*cobra.Command) (gocache.Settings, error) { return gocache.Settings{}, failing }, gocache.Tools{})
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs([]string{"wait"})
	if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, failing) {
		t.Errorf("settings that fail to load: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cmd = gocache.NewCommand(func(*cobra.Command) (gocache.Settings, error) { return s, nil },
		gocache.Tools{Now: c.Now, Sleep: c.Sleep, Getenv: func(k string) string { return env[k] }})
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs([]string{"wait"})
	if err := cmd.ExecuteContext(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("an ended context: %v", err)
	}
}

func TestUnitAWaitResultOfNoOutcomeSaysSo(t *testing.T) {
	if got := (gocache.Result{Outcome: gocache.Outcome(9)}).String(); got != "Go cache wait: outcome 9" {
		t.Errorf("an unknown outcome reads %q", got)
	}
}
