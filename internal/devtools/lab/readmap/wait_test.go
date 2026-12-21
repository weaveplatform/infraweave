package readmap_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/gocache"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/readmap"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
)

// head is the final head of the pull request that landed commit.
var head = strings.Repeat("e", 40)

// started is when the landed run started; the wait begins 10 minutes on.
var started = time.Date(2026, 12, 20, 19, 0, 0, 0, time.UTC)

// pushed is when the publish run of commit started, at the merge, 5
// minutes after the landed run.
var pushed = started.Add(5 * time.Minute)

// gitHub is a chi model of the GitHub API reads maps wait makes, through
// gh for records and pull requests and through the Actions client for the
// gate's runs and the publish workflow's, against an injected clock.
// Commit has no record: no artifact of main, and no successful run on the
// final head.
type gitHub struct {
	t   *testing.T
	now time.Time
	// published gives commit a published record, and publishedAt gives it
	// one from that time on.
	published   bool
	publishedAt time.Time
	// pull is true when a merged pull request landed commit, and runs when
	// its final head has a gate run, which ends at ends with conclusion.
	pull, runs bool
	ends       time.Time
	conclusion string
	// publish is true when a publish run of commit's push exists, which
	// started at pushed and ends at publishEnds.
	publish     bool
	publishEnds time.Time
	// broken fails every read whose path holds it.
	broken string
	// runReads counts the reads of the gate's runs through the Actions
	// client, and failAfter fails those after it when set.
	runReads, failAfter int
	// publishReads counts the reads of the publish workflow's runs.
	publishReads int
	sleeps       int
	srv          *httptest.Server
}

func newGitHub(t *testing.T) *gitHub {
	t.Helper()
	g := &gitHub{
		t: t, now: started.Add(10 * time.Minute), pull: true, runs: true, ends: started.Add(20 * time.Minute), conclusion: "success",
		publishEnds: pushed.Add(40 * time.Minute),
	}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if g.broken != "" && strings.Contains(req.URL.String(), g.broken) {
				http.Error(w, "broken", http.StatusBadGateway)
				return
			}
			next.ServeHTTP(w, req)
		})
	})
	r.Get("/repos/owner/repo/actions/artifacts", func(w http.ResponseWriter, req *http.Request) {
		name := req.URL.Query().Get("name")
		if !g.published && (g.publishedAt.IsZero() || g.now.Before(g.publishedAt)) {
			fmt.Fprint(w, `{"artifacts":[]}`)
			return
		}
		fmt.Fprintf(w, `{"artifacts":[{"id":7,"name":%q,"expired":false,"created_at":"2026-12-20T00:00:00Z",`+
			`"workflow_run":{"id":70,"repository_id":1,"head_repository_id":1,"head_branch":"main"}}]}`, name)
	})
	r.Get("/repos/owner/repo/git/commits/{sha}", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, `{"tree":{"sha":"tree-of-%s"}}`, chi.URLParam(req, "sha"))
	})
	r.Get("/repos/owner/repo/commits/{sha}/pulls", func(w http.ResponseWriter, _ *http.Request) {
		if !g.pull {
			fmt.Fprint(w, `[]`)
			return
		}
		fmt.Fprint(w, `[{"number":3,"merged_at":null},{"number":5,"merged_at":"2026-12-20T19:14:07Z"}]`)
	})
	r.Get("/repos/owner/repo/pulls/5", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"head":{"sha":%q}}`, head)
	})
	r.Get("/repos/owner/repo/actions/workflows/{workflow}/runs", func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		if chi.URLParam(req, "workflow") == gocache.PublishWorkflow {
			if q.Get("head_sha") != commit || q.Get("event") != "push" || q.Get("branch") != "main" {
				t.Errorf("the publish runs read asks for head %q, event %q, branch %q", q.Get("head_sha"), q.Get("event"), q.Get("branch"))
			}
			g.publishReads++
			runs := []any{}
			if g.publish {
				run := map[string]any{"id": 95, "status": "in_progress", "run_started_at": pushed.Format(time.RFC3339)}
				if !g.now.Before(g.publishEnds) {
					run["status"], run["conclusion"] = "completed", "failure"
				}
				runs = append(runs, run)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(runs), "workflow_runs": runs})
			return
		}
		if chi.URLParam(req, "workflow") != selection.GateWorkflow || q.Get("head_sha") != head || q.Get("event") != "pull_request" {
			t.Errorf("the runs read asks for %s, head %q, event %q", chi.URLParam(req, "workflow"), q.Get("head_sha"), q.Get("event"))
		}
		if q.Get("status") == "success" {
			fmt.Fprint(w, `{"workflow_runs":[]}`)
			return
		}
		g.runReads++
		if g.failAfter > 0 && g.runReads > g.failAfter {
			http.Error(w, "broken", http.StatusBadGateway)
			return
		}
		runs := []any{}
		if g.runs {
			run := map[string]any{"id": 90, "status": "in_progress", "run_started_at": started.Format(time.RFC3339)}
			if !g.now.Before(g.ends) {
				run["status"], run["conclusion"] = "completed", g.conclusion
			}
			older := map[string]any{"id": 80, "status": "completed", "conclusion": "cancelled", "run_started_at": started.Add(-time.Hour).Format(time.RFC3339)}
			runs = append(runs, older, run)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(runs), "workflow_runs": runs})
	})
	g.srv = httptest.NewServer(r)
	t.Cleanup(g.srv.Close)
	return g
}

// gh answers gh api through the model, as gh does in the repository.
func (g *gitHub) gh(ctx context.Context, args ...string) ([]byte, error) {
	if len(args) != 2 || args[0] != "api" {
		return nil, fmt.Errorf("gh %v", args)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.srv.URL+"/"+strings.ReplaceAll(args[1], "{owner}/{repo}", "owner/repo"), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, args[1])
	}
	return body, nil
}

func (g *gitHub) sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	g.sleeps++
	g.now = g.now.Add(d)
	return nil
}

func (g *gitHub) tools() readmap.WaitTools {
	env := map[string]string{"GH_TOKEN": "token", "GH_REPO": "owner/repo", "GITHUB_API_URL": g.srv.URL + "/"}
	return readmap.WaitTools{
		GH:     func(context.Context) (selection.GH, error) { return g.gh, nil },
		Getenv: func(k string) string { return env[k] },
		Now:    func() time.Time { return g.now },
		Sleep:  g.sleep,
	}
}

func (g *gitHub) waiter() readmap.Waiter {
	runs, err := gocache.NewRuns("token", "owner/repo", g.srv.URL+"/")
	if err != nil {
		g.t.Fatal(err)
	}
	publish, err := gocache.NewActions("token", "owner/repo", g.srv.URL+"/")
	if err != nil {
		g.t.Fatal(err)
	}
	return readmap.Waiter{GH: g.gh, Runs: runs, Publish: publish, Now: func() time.Time { return g.now }, Sleep: g.sleep}
}

// runWait runs maps wait with tools and args, in a cancelled context when
// cancelled is set, returning what it printed
// to standard output and to standard error.
func runWait(t *testing.T, cancelled bool, tools readmap.WaitTools, args ...string) (string, string, error) {
	t.Helper()
	ctx := t.Context()
	if cancelled {
		c, cancel := context.WithCancel(ctx)
		cancel()
		ctx = c
	}
	cmd := readmap.NewCommand(func(c *cobra.Command) (readmap.Settings, error) {
		commit, _ := c.Flags().GetString("commit")
		return readmap.Settings{Commit: commit}, nil
	}, readmap.Repository{Wait: tools})
	var out, errOut strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"wait"}, args...))
	err := cmd.ExecuteContext(ctx)
	return out.String(), errOut.String(), err
}

// maps wait waits for the newest run of the landed head, not an older
// one, prints a progress line when its status changes and the outcome as
// the summary line. A run that passes on another tree than the commit's
// leaves no record, which the line says; with no publish run of the push
// to record it either, the selection diffs from the newest recorded
// ancestor.
func TestUnitMapsWaitWaitsForTheLandedRunAndPrintsItsOutcome(t *testing.T) {
	t.Parallel()
	g := newGitHub(t)
	out, progress, err := runWait(t, false, g.tools(), "--commit", commit)
	if err != nil {
		t.Fatal(err)
	}
	want := "Selection maps wait: landed run 90 of pull request #5 passed, but recorded another tree than " + commit +
		"'s, and no publish run of " + commit + " exists or is queued to record it on the push; " +
		"the selection diffs from the newest recorded ancestor and names " + commit + ", waited 10m0s.\n"
	if out != want {
		t.Errorf("maps wait printed %q; want %q", out, want)
	}
	if progress != "landed run 90 is in_progress\nlanded run 90 is completed\n" || g.sleeps != 10 {
		t.Errorf("progress %q after %d pauses; want the two statuses after 10", progress, g.sleeps)
	}
}

// A landed run that tested another tree leaves the commit to the publish
// run of its push, which runs the gate on the pushed commit: maps wait
// waits for that run's record, reading it each poll, and stops when it
// appears, before the run ends.
func TestUnitMapsWaitWaitsForThePushTimeRecording(t *testing.T) {
	t.Parallel()
	g := newGitHubPublishing(t)
	got, err := g.waiter().Wait(t.Context(), commit)
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != readmap.LandedPassed || got.Publish != readmap.PublishRecorded || got.Record == nil || got.Record.Run != 70 ||
		got.PublishRun.ID != 95 || got.Waited != 30*time.Minute {
		t.Fatalf("wait = %+v; want the landed run passed on another tree, then publish run 95's record after 30m", got)
	}
	want := "Selection maps wait: landed run 90 of pull request #5 passed, but recorded another tree than " + commit +
		"'s; publish run 95 recorded " + commit + " on the push, and the selection diffs from it, waited 30m0s."
	if got.String() != want {
		t.Errorf("line %q; want %q", got.String(), want)
	}
	out, progress, err := runWait(t, false, newGitHubPublishing(t).tools(), "--commit", commit)
	if err != nil || !strings.Contains(out, "publish run 95 recorded") ||
		progress != "landed run 90 is in_progress\nlanded run 90 is completed\npublish run 95 is in_progress\n" {
		t.Errorf("maps wait = %v, printing %q and progress %q", err, out, progress)
	}
}

// newGitHubPublishing is the model whose publish run records commit 35
// minutes after the push.
func newGitHubPublishing(t *testing.T) *gitHub {
	t.Helper()
	g := newGitHub(t)
	g.publish, g.publishedAt = true, pushed.Add(35*time.Minute)
	return g
}

// Each way the wait for the publish run ends has its own line, and the
// landed run's outcome that led to it opens the line.
func TestUnitMapsWaitNamesEachPublishOutcome(t *testing.T) {
	t.Parallel()
	fallback := "the selection diffs from the newest recorded ancestor and names " + commit + ", no wait."
	for name, tc := range map[string]struct {
		set     func(g *gitHub)
		sleeps  int
		landed  readmap.WaitOutcome
		publish readmap.PublishOutcome
		line    string
	}{
		"a direct push without a publish run": {
			set: func(g *gitHub) { g.pull = false }, landed: readmap.NoLandedPull, publish: readmap.NoPublishRun,
			line: "Selection maps wait: no merged pull request landed " + commit + ", so no landed run will record it, and no publish run of " +
				commit + " exists or is queued to record it on the push; " + fallback,
		},
		"no landed run, a publish run that recorded it": {
			set: func(g *gitHub) { g.runs, g.publish, g.publishedAt = false, true, g.now.Add(time.Minute) }, sleeps: 1,
			landed: readmap.NoLandedRun, publish: readmap.PublishRecorded,
			line: "Selection maps wait: no " + selection.GateWorkflow + " run of pull request #5's final head " + head +
				" exists or is queued; publish run 95 recorded " + commit + " on the push, and the selection diffs from it, waited 1m0s.",
		},
		"a red landed run, a publish run that ended red": {
			set: func(g *gitHub) {
				g.now, g.conclusion, g.publish = g.publishEnds, "cancelled", true
			},
			landed: readmap.LandedFailed, publish: readmap.PublishEnded,
			line: "Selection maps wait: landed run 90 of pull request #5 ended cancelled, so it records nothing of " + commit +
				"; publish run 95 ended without recording " + commit + "; " + fallback,
		},
		"a publish run past the bound": {
			set: func(g *gitHub) {
				g.now, g.publish, g.publishEnds = pushed.Add(readmap.LandedBound), true, pushed.Add(2*readmap.LandedBound)
			},
			landed: readmap.LandedPassed, publish: readmap.PublishBoundPassed,
			line: "Selection maps wait: ran out: landed run 90 of pull request #5 passed, but recorded another tree than " + commit +
				"'s, and publish run 95 had not recorded " + commit + " 45m0s after it started; " + fallback,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newGitHub(t)
			tc.set(g)
			got, err := g.waiter().Wait(t.Context(), commit)
			if err != nil || got.Outcome != tc.landed || got.Publish != tc.publish || g.sleeps != tc.sleeps {
				t.Fatalf("wait = %+v, %v after %d pauses; want outcomes %d and %d after %d", got, err, g.sleeps, tc.landed, tc.publish, tc.sleeps)
			}
			if got.String() != tc.line {
				t.Errorf("line %q; want %q", got.String(), tc.line)
			}
		})
	}
	unknown := readmap.Waited{Outcome: readmap.NoLandedPull, Publish: 99}
	if got := unknown.String(); got != "Selection maps wait: publish outcome 99" {
		t.Errorf("an unknown publish outcome's line %q", got)
	}
}

// A publish run's record reads no landed record: the landed run's outcome
// said it records none, and the publish run reads its runs again each
// poll, failing the wait when a read fails.
func TestUnitMapsWaitEndsOnAFailedReadOfThePublishRun(t *testing.T) {
	t.Parallel()
	g := newGitHub(t)
	g.now, g.broken = g.ends, "/"+gocache.PublishWorkflow+"/runs"
	if _, err := g.waiter().Wait(t.Context(), commit); err == nil || !strings.Contains(err.Error(), "the publish runs of "+commit) {
		t.Errorf("a failed read of the publish runs = %v", err)
	}
	g = newGitHub(t)
	g.now, g.publish = g.ends, true
	w := g.waiter()
	w.GH = func(ctx context.Context, args ...string) ([]byte, error) {
		if g.publishReads > 0 && strings.Contains(args[len(args)-1], "actions/artifacts?name=") {
			return nil, errors.New("HTTP 502")
		}
		return g.gh(ctx, args...)
	}
	if _, err := w.Wait(t.Context(), commit); err == nil || !strings.Contains(err.Error(), "the record of "+commit) {
		t.Errorf("a failed read of the publish run's record = %v", err)
	}
	g = newGitHub(t)
	g.now, g.publish = g.ends, true
	w = g.waiter()
	w.Publish = failingAfter{w.Publish, new(int)}
	if _, err := w.Wait(t.Context(), commit); err == nil || !strings.Contains(err.Error(), "the publish runs of "+commit) {
		t.Errorf("a failed second read of the publish runs = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	g = newGitHub(t)
	g.now, g.publish = g.ends, true
	w = g.waiter()
	w.Sleep = func(context.Context, time.Duration) error { cancel(); return context.Canceled }
	if _, err := w.Wait(ctx, commit); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled wait for the publish run = %v", err)
	}
}

// failingAfter fails every read of the publish runs after the first.
type failingAfter struct {
	inner readmap.PublishRuns
	reads *int
}

func (f failingAfter) PublishRuns(ctx context.Context, commit string) ([]gocache.PublishRun, error) {
	if *f.reads++; *f.reads > 1 {
		return nil, errors.New("HTTP 502")
	}
	return f.inner.PublishRuns(ctx, commit) //nolint:wrapcheck // the model's error
}

// Each outcome but a passed run has its own summary line.
func TestUnitMapsWaitNamesEachOutcome(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		set     func(g *gitHub)
		outcome readmap.WaitOutcome
		line    string
	}{
		"published": {
			set: func(g *gitHub) { g.published = true }, outcome: readmap.Recorded,
			line: "Selection maps wait: not needed: " + commit + " has a published record, of run 70; no wait.",
		},
		"no landed pull request": {
			set: func(g *gitHub) { g.pull = false }, outcome: readmap.NoLandedPull,
			line: "Selection maps wait: no merged pull request landed " + commit + ", so no landed run will record it, and no publish run of " +
				commit + " exists or is queued to record it on the push; the selection diffs from the newest recorded ancestor and names " + commit + ", no wait.",
		},
		"no landed run": {
			set: func(g *gitHub) { g.runs = false }, outcome: readmap.NoLandedRun,
			line: "Selection maps wait: no " + selection.GateWorkflow + " run of pull request #5's final head " + head +
				" exists or is queued, and no publish run of " + commit + " exists or is queued to record it on the push; " +
				"the selection diffs from the newest recorded ancestor and names " + commit + ", no wait.",
		},
		"cancelled": {
			set: func(g *gitHub) { g.now, g.conclusion = g.ends, "cancelled" }, outcome: readmap.LandedFailed,
			line: "Selection maps wait: landed run 90 of pull request #5 ended cancelled, so it records nothing of " + commit +
				", and no publish run of " + commit + " exists or is queued to record it on the push; " +
				"the selection diffs from the newest recorded ancestor and names " + commit + ", no wait.",
		},
		"ended without a conclusion": {
			set: func(g *gitHub) { g.now, g.conclusion = g.ends, "" }, outcome: readmap.LandedFailed,
			line: "Selection maps wait: landed run 90 of pull request #5 ended without a conclusion, so it records nothing of " + commit +
				", and no publish run of " + commit + " exists or is queued to record it on the push; " +
				"the selection diffs from the newest recorded ancestor and names " + commit + ", no wait.",
		},
		"past the bound": {
			set:     func(g *gitHub) { g.now, g.ends = started.Add(readmap.LandedBound), started.Add(2*readmap.LandedBound) },
			outcome: readmap.LandedBoundPassed,
			line: "Selection maps wait: ran out: landed run 90 of pull request #5 had not passed 45m0s after it started; " +
				"the selection diffs from the newest recorded ancestor and names " + commit + ", no wait.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newGitHub(t)
			tc.set(g)
			got, err := g.waiter().Wait(t.Context(), commit)
			if err != nil || got.Outcome != tc.outcome || g.sleeps != 0 {
				t.Fatalf("wait = %+v, %v after %d pauses; want outcome %d at once", got, err, g.sleeps, tc.outcome)
			}
			if got.String() != tc.line {
				t.Errorf("line %q; want %q", got.String(), tc.line)
			}
		})
	}
	landed := readmap.Waited{Outcome: readmap.Recorded, Commit: commit, Record: &selection.Record{Run: 90, Landed: true}}
	if got := landed.String(); got != "Selection maps wait: not needed: "+commit+" has a landed record, of run 90; no wait." {
		t.Errorf("a landed record's line %q", got)
	}
	passed := readmap.Waited{
		Outcome: readmap.LandedPassed,
		Commit:  commit,
		Record:  &selection.Record{},
		Pull:    selection.Pull{Number: 5},
		Run:     gocache.Run{ID: 90},
		Waited:  time.Minute,
	}
	if got := passed.String(); got != "Selection maps wait: landed run 90 of pull request #5 passed; the selection diffs from "+commit+" with its record, waited 1m0s." {
		t.Errorf("a passed run's line %q", got)
	}
	if got := (readmap.Waited{Outcome: 99}).String(); got != "Selection maps wait: outcome 99" {
		t.Errorf("an unknown outcome's line %q", got)
	}
}

// A read of GitHub that fails ends the wait with the error, which maps
// wait prints as a warning and as the summary line, exiting 0; a
// cancelled context fails it.
func TestUnitMapsWaitEndsOnAFailedRead(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(g *gitHub){
		"the record":       func(g *gitHub) { g.broken = "/actions/artifacts" },
		"the pull request": func(g *gitHub) { g.broken = "/pulls/5" },
		"the runs":         func(g *gitHub) { g.broken = "event=pull_request&head_sha" },
		"the runs again":   func(g *gitHub) { g.failAfter = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newGitHub(t)
			set(g)
			out, warning, err := runWait(t, false, g.tools(), "--commit", commit)
			if err != nil || !strings.HasPrefix(out, "Selection maps wait: the runs that record "+commit+" could not be read, so the selection diffs as without the wait: ") ||
				!strings.Contains(warning, "::warning title=maps wait::") {
				t.Errorf("maps wait = %v, printing %q and %q; want exit 0 with the warning and the line", err, out, warning)
			}
		})
	}
	g := newGitHub(t)
	g.now = g.ends
	w := g.waiter()
	reads := 0
	w.GH = func(ctx context.Context, args ...string) ([]byte, error) {
		if strings.Contains(args[len(args)-1], "status=success") {
			if reads++; reads > 1 {
				return nil, errors.New("HTTP 502")
			}
		}
		return g.gh(ctx, args...)
	}
	if _, err := w.Wait(t.Context(), commit); err == nil || !strings.Contains(err.Error(), "the record of "+commit) {
		t.Errorf("a failed read of the passed run's record = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := runWait(t, true, g.tools(), "--commit", commit); err == nil {
		t.Error("a cancelled maps wait exits 0")
	}
	if _, err := g.waiter().Wait(ctx, commit); err == nil {
		t.Error("a cancelled wait returns no error")
	}
}

// maps wait refuses to run without a full commit, a GitHub to read, a
// token and an owner/name repository.
func TestUnitMapsWaitRefusesWhatItCannotRead(t *testing.T) {
	t.Parallel()
	g := newGitHub(t)
	noToken := g.tools()
	noToken.Getenv = func(string) string { return "" }
	badRepo := g.tools()
	badRepo.Getenv = func(k string) string { return map[string]string{"GH_TOKEN": "token", "GH_REPO": "no-slash"}[k] }
	noGH := g.tools()
	noGH.GH = nil
	failingGH := g.tools()
	failingGH.GH = func(context.Context) (selection.GH, error) { return nil, errors.New("not a repository") }
	for name, tc := range map[string]struct {
		tools readmap.WaitTools
		args  []string
		is    error
	}{
		"no commit":     {g.tools(), nil, readmap.ErrNoCommit},
		"short commit":  {g.tools(), []string{"--commit", "abc"}, readmap.ErrNoCommit},
		"no GitHub":     {noGH, []string{"--commit", commit}, readmap.ErrRecord},
		"no token":      {noToken, []string{"--commit", commit}, readmap.ErrRecord},
		"a bad GH_REPO": {badRepo, []string{"--commit", commit}, readmap.ErrRecord},
		"no repository": {failingGH, []string{"--commit", commit}, readmap.ErrRecord},
	} {
		if _, _, err := runWait(t, false, tc.tools, tc.args...); !errors.Is(err, tc.is) {
			t.Errorf("%s: maps wait = %v; want %v", name, err, tc.is)
		}
	}
	cmd := readmap.NewCommand(func(*cobra.Command) (readmap.Settings, error) { return readmap.Settings{}, errors.New("settings") }, readmap.Repository{})
	cmd.SetArgs([]string{"wait", "--commit", commit})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.ExecuteContext(t.Context()); err == nil || err.Error() != "settings" {
		t.Errorf("maps wait with failing settings = %v", err)
	}
}
