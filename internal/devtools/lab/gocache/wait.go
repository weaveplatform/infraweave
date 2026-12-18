package gocache

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// PublishWorkflow is the workflow whose run on a push to main saves main's
// Go caches under the pushed commit.
const PublishWorkflow = "selection-maps.yml"

// CacheJobName is the name of the publish workflow's job that saves one Go
// cache, a leg per kind and system. GitHub lists each leg by the name with
// both filled in, and a matrix job it skipped as one job under the name as
// written.
const CacheJobName = "Publish Go's ${{ matrix.kind }} cache (${{ matrix.os }})"

// WaitedKind is the kind of cache Wait waits for: the unit jobs restore it.
// The FIPS leg ended last in four of the six runs PublishBound is sized
// from, 27 minutes after the start in one; the jobs that restore the FIPS
// cache restore an older one when it is late.
const WaitedKind = "go"

// PublishBound is how long after its publish run started Wait gives up on
// a commit's go caches. In the six publish runs of 2026-12-15 and
// 2026-12-16 that saved them, the last go leg ended 11 to 20 minutes after
// the run started, the 20 behind a macOS runner queued for 7; the bound
// leaves 5 minutes over the longest. The gate's test selection job's timeout-minutes
// must hold the test selection's own 10 minutes and this, which the ci rules check.
const PublishBound = 25 * time.Minute

// PollInterval is the time between two reads of the publish run, two API
// calls each: a whole bound is 50 calls, so the waits of a few pull
// requests opened after one merge stay well inside the 1,000 an hour a
// repository's workflow token has, which every job of every run shares.
const PollInterval = time.Minute

// mainline is the branch whose pushes publish.
const mainline = "main"

// Run statuses and conclusions as the Actions API spells them.
const (
	statusCompleted   = "completed"
	conclusionSkipped = "skipped"
)

// PublishRun is a run of PublishWorkflow on a push to main.
type PublishRun struct {
	ID int64
	// Status is queued, in_progress, completed or another status of the
	// Actions API.
	Status string
	// StartedAt is when the run's latest attempt started.
	StartedAt time.Time
}

// PublishJob is a job of a publish run's latest attempt.
type PublishJob struct {
	Name, Status, Conclusion string
}

// Actions reads the publish workflow's runs of a commit and their jobs.
type Actions interface {
	// PublishRuns lists the runs of PublishWorkflow on a push of commit to
	// main, queued ones included.
	PublishRuns(ctx context.Context, commit string) ([]PublishRun, error)
	// PublishJobs lists the jobs of the latest attempt of run.
	PublishJobs(ctx context.Context, run int64) ([]PublishJob, error)
}

// ErrActions is returned for a read of the Actions API that fails.
var ErrActions = errors.New("GitHub Actions")

// Outcome is how a wait ended.
type Outcome int

const (
	// NoPublishRun is a commit with no publish run: no cache of it will
	// come, so nothing is waited for.
	NoPublishRun Outcome = iota
	// NoCacheJobs is a publish run that saves no go cache: its cache
	// jobs were skipped, as for a landed run that packed nothing, or it
	// ended without them.
	NoCacheJobs
	// CacheJobsEnded is a publish run whose go leg of every system waited
	// for has ended.
	CacheJobsEnded
	// BoundPassed is a publish run whose go legs had not all ended
	// PublishBound after it started.
	BoundPassed
)

// Result is what Wait found and how long it waited.
type Result struct {
	Outcome Outcome
	// Commit is the commit whose caches were waited for.
	Commit string
	// Run is the publish run read, 0 when there is none.
	Run int64
	// Legs are the conclusions of the go legs that ended, by system.
	Legs map[string]string
	// Pending are the systems whose go leg had not ended, for BoundPassed.
	Pending []string
	Waited  time.Duration
}

// String is the result as one Markdown line for the job summary.
func (r Result) String() string {
	waited := "no wait"
	if r.Waited > 0 {
		waited = "waited " + r.Waited.Round(time.Second).String()
	}
	fallback := "the jobs restore the newest older cache"
	switch r.Outcome {
	case NoPublishRun:
		return fmt.Sprintf("Go cache wait: no publish run of %s exists or is queued, so no cache of it will come; %s, %s.", r.Commit, fallback, waited)
	case NoCacheJobs:
		return fmt.Sprintf("Go cache wait: publish run %d of %s saves no %s cache; %s, %s.", r.Run, r.Commit, WaitedKind, fallback, waited)
	case CacheJobsEnded:
		return fmt.Sprintf("Go cache wait: publish run %d of %s ended its %s cache jobs (%s); %s.", r.Run, r.Commit, WaitedKind, legs(r.Legs), waited)
	case BoundPassed:
		return fmt.Sprintf("Go cache wait: publish run %d of %s had not saved the %s cache of %s %s after it started; %s, %s.",
			r.Run, r.Commit, WaitedKind, strings.Join(r.Pending, ", "), PublishBound, fallback, waited)
	}
	return fmt.Sprintf("Go cache wait: outcome %d", int(r.Outcome))
}

// legs lists conclusions by system, in system order.
func legs(m map[string]string) string {
	systems := make([]string, 0, len(m))
	for s := range m {
		systems = append(systems, s)
	}
	slices.Sort(systems)
	parts := make([]string, 0, len(systems))
	for _, s := range systems {
		parts = append(parts, s+" "+m[s])
	}
	return strings.Join(parts, ", ")
}

// Waiter waits for the publish run of a commit, reading the time through
// Now and pausing through Sleep.
type Waiter struct {
	Actions Actions
	Now     func() time.Time
	Sleep   func(context.Context, time.Duration) error
	// Progress receives a line each time what the publish run shows
	// changes; nil discards them.
	Progress io.Writer
}

// Wait waits until the publish run of commit has ended the go leg of each
// of systems, within PublishBound of the run's start, and returns what it
// found. It returns at once when no publish run of commit exists or is
// queued, when the run's cache jobs were skipped or it ended without them,
// and when the bound has passed already. An Actions read that fails ends
// the wait with the error: the jobs then restore as they would without one.
func (w Waiter) Wait(ctx context.Context, commit string, systems []string) (Result, error) {
	start := w.Now()
	res := Result{Commit: commit}
	runs, err := w.Actions.PublishRuns(ctx, commit)
	if err != nil {
		return res, fmt.Errorf("the publish runs of %s: %w", commit, err)
	}
	if len(runs) == 0 {
		return res, nil
	}
	run := newest(runs)
	res.Run = run.ID
	// The deadline is fixed at the first read: a rerun of the publish
	// run restarts its attempt, and the test selection job's timeout holds one bound.
	deadline := run.StartedAt.Add(PublishBound)
	said, slept := "", false
	for {
		jobs, err := w.Actions.PublishJobs(ctx, run.ID)
		if err != nil {
			return res, fmt.Errorf("the jobs of publish run %d: %w", run.ID, err)
		}
		st := judge(run, jobs, systems)
		res.Legs, res.Pending = st.legs, st.pending
		if line := st.String(run); line != said && w.Progress != nil {
			_, _ = fmt.Fprintln(w.Progress, line)
			said = line
		}
		now := w.Now()
		// The reads alone take a second or two; a wait that never paused is
		// none.
		if slept {
			res.Waited = now.Sub(start)
		}
		if st.done {
			res.Outcome = st.outcome
			return res, nil
		}
		if !now.Before(deadline) {
			res.Outcome = BoundPassed
			return res, nil
		}
		if err := w.Sleep(ctx, min(PollInterval, deadline.Sub(now))); err != nil {
			return res, fmt.Errorf("wait for publish run %d: %w", run.ID, err)
		}
		slept = true
		if runs, err = w.Actions.PublishRuns(ctx, commit); err != nil {
			return res, fmt.Errorf("the publish runs of %s: %w", commit, err)
		}
		if i := slices.IndexFunc(runs, func(r PublishRun) bool { return r.ID == run.ID }); i >= 0 {
			run = runs[i]
		}
	}
}

// newest is the run of the highest ID, the one created last.
func newest(runs []PublishRun) PublishRun {
	return slices.MaxFunc(runs, func(a, b PublishRun) int { return cmp.Compare(a.ID, b.ID) })
}

// state is what one read of a publish run's jobs says.
type state struct {
	done    bool
	outcome Outcome
	legs    map[string]string
	pending []string
	why     string
}

func (s state) String(run PublishRun) string {
	return fmt.Sprintf("publish run %d is %s: %s", run.ID, run.Status, s.why)
}

// judge reads the go legs of systems from a publish run's jobs. A cache
// job listed under CacheJobName itself never ran its matrix: the landed
// run packed nothing, or the job finding it failed, so no go cache comes.
func judge(run PublishRun, jobs []PublishJob, systems []string) state {
	st := state{legs: map[string]string{}}
	skipped := false
	found := map[string]bool{}
	for _, j := range jobs {
		if j.Name == CacheJobName {
			skipped = j.Status == statusCompleted
			continue
		}
		system, ok := goLeg(j.Name)
		if !ok || !slices.Contains(systems, system) {
			continue
		}
		found[system] = true
		if j.Status == statusCompleted {
			st.legs[system] = j.Conclusion
		}
	}
	for _, s := range systems {
		if _, ended := st.legs[s]; !ended {
			st.pending = append(st.pending, s)
		}
	}
	switch {
	case len(st.pending) == 0:
		st.done, st.outcome, st.why = true, CacheJobsEnded, "its "+WaitedKind+" cache jobs ended ("+legs(st.legs)+")"
	case skipped && len(found) == 0:
		st.done, st.outcome, st.why = true, NoCacheJobs, "its cache jobs were "+conclusionSkipped
	case run.Status == statusCompleted:
		st.done, st.outcome, st.why = true, NoCacheJobs, "it ended without the "+WaitedKind+" cache jobs of "+strings.Join(st.pending, ", ")
	default:
		st.why = "waiting for the " + WaitedKind + " cache of " + strings.Join(st.pending, ", ")
	}
	return st
}

// goLeg returns the system of a cache job's go leg, by the name GitHub
// gives it with the matrix filled in.
func goLeg(name string) (string, bool) {
	prefix, suffix, _ := strings.Cut(strings.ReplaceAll(CacheJobName, "${{ matrix.kind }}", WaitedKind), "${{ matrix.os }}")
	system, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return "", false
	}
	system, ok = strings.CutSuffix(system, suffix)
	return system, ok && system != ""
}

// Sleep pauses for d or until ctx ends.
func Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err() //nolint:wrapcheck // the caller names what it waited for
	case <-t.C:
		return nil
	}
}
