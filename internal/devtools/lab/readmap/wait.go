package readmap

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"regexp"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/gocache"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
)

// LandedBound is how long after the run that records a main commit
// started, the landed pull request's gate run or the publish run of its
// push, Wait gives up on it. Of the 30 successful pull-request runs of the
// quality gate from 2026-12-17 to 2026-12-20, those that ran the whole
// selection took 26 to 53 minutes from start to end, and those from
// 2026-12-18 on 26 to 39; the bound leaves 6 minutes over the longest of
// the latter. A publish run that runs the gate on the pushed commit
// uploads the record when the gate's maps and coverage jobs end, within
// the same bound. A run that takes longer leaves the selection as it is
// without a wait. The publish run starts at the merge, after the landed
// run, and before the test selection job of any pull request that merges
// into the commit, so the two waits end within this bound of the job's
// start. The gate's test selection job's timeout-minutes must hold the
// test selection's own 10 minutes, this and gocache.PublishBound, which
// the ci rules check.
const LandedBound = 45 * time.Minute

// Run statuses and conclusions as the Actions API spells them.
const (
	statusCompleted   = "completed"
	conclusionSuccess = "success"
)

// WaitOutcome is how a wait for the landed run ended.
type WaitOutcome int

const (
	// Recorded is a commit with a published or landed record already: the
	// selection reads it, so nothing is waited for.
	Recorded WaitOutcome = iota
	// NoLandedPull is a commit no merged pull request landed, as a direct
	// push: no landed run will record it.
	NoLandedPull
	// NoLandedRun is a landed pull request whose final head has no gate
	// run, queued or otherwise.
	NoLandedRun
	// LandedPassed is a landed run that passed.
	LandedPassed
	// LandedFailed is a landed run that ended without passing: it records
	// nothing.
	LandedFailed
	// LandedBoundPassed is a landed run that had not ended LandedBound
	// after it started.
	LandedBoundPassed
)

// PublishOutcome is how the wait for the publish run of a commit's push
// ended. The publish workflow runs the gate on the pushed commit when no
// landed run tested its tree, so a landed outcome that leaves no record
// hands the wait to that run.
type PublishOutcome int

const (
	// NoPublishWait is a landed outcome the publish run is not waited
	// for after: a record already, a landed run that recorded the
	// commit's tree, or a landed run past its bound.
	NoPublishWait PublishOutcome = iota
	// NoPublishRun is a commit whose push has no publish run, queued or
	// otherwise.
	NoPublishRun
	// PublishRecorded is a publish run that left the commit's record.
	PublishRecorded
	// PublishEnded is a publish run that ended without the record, as
	// when the gate it ran on the pushed commit failed.
	PublishEnded
	// PublishBoundPassed is a publish run that had not left the record
	// LandedBound after it started.
	PublishBoundPassed
)

// PublishRuns lists the publish workflow's runs on a push of a commit to
// main; gocache's Actions client reads them.
type PublishRuns interface {
	PublishRuns(ctx context.Context, commit string) ([]gocache.PublishRun, error)
}

// Waited is what Wait found and how long it waited.
type Waited struct {
	// Outcome is what the landed run showed, and Publish how the wait for
	// the publish run that followed it ended.
	Outcome WaitOutcome
	Publish PublishOutcome
	// Commit is the commit whose record was waited for.
	Commit string
	// Record is the commit's record, when Recorded, when LandedPassed and
	// the run tested the commit's tree, or when PublishRecorded.
	Record *selection.Record
	// Pull is the pull request that landed Commit, and Run the latest
	// attempt of its gate run on Pull.Head that was read.
	Pull selection.Pull
	Run  gocache.Run
	// PublishRun is the publish run of Commit's push that was read.
	PublishRun gocache.PublishRun
	Waited     time.Duration
}

// String is the result as one Markdown line for the job summary. A
// landed outcome that leaves the record to the publish run is told with
// what the publish run did.
func (w Waited) String() string {
	waited := "no wait"
	if w.Waited > 0 {
		waited = "waited " + w.Waited.Round(time.Second).String()
	}
	fallback := "the selection diffs from the newest recorded ancestor and names " + w.Commit
	if w.Publish != NoPublishWait || leavesToPublish(w) {
		return w.publishLine(fallback, waited)
	}
	switch w.Outcome {
	case Recorded:
		kind := "published"
		if w.Record.Landed {
			kind = "landed"
		}
		return fmt.Sprintf("Selection maps wait: not needed: %s has a %s record, of run %d; %s.", w.Commit, kind, w.Record.Run, waited)
	case LandedPassed:
		return fmt.Sprintf("Selection maps wait: landed run %d of pull request #%d passed; the selection diffs from %s with its record, %s.",
			w.Run.ID, w.Pull.Number, w.Commit, waited)
	case LandedBoundPassed:
		return fmt.Sprintf("Selection maps wait: ran out: landed run %d of pull request #%d had not passed %s after it started; %s, %s.",
			w.Run.ID, w.Pull.Number, LandedBound, fallback, waited)
	case NoLandedPull, NoLandedRun, LandedFailed:
	}
	return fmt.Sprintf("Selection maps wait: outcome %d", int(w.Outcome))
}

// publishLine is the line of a wait the landed run handed to the publish
// run: why no landed run records the commit, then what the publish run
// did.
func (w Waited) publishLine(fallback, waited string) string {
	why := w.landedReason()
	switch w.Publish {
	case NoPublishRun:
		return fmt.Sprintf("Selection maps wait: %s, and no publish run of %s exists or is queued to record it on the push; %s, %s.", why, w.Commit, fallback, waited)
	case PublishRecorded:
		return fmt.Sprintf("Selection maps wait: %s; publish run %d recorded %s on the push, and the selection diffs from it, %s.", why, w.PublishRun.ID, w.Commit, waited)
	case PublishEnded:
		return fmt.Sprintf("Selection maps wait: %s; publish run %d ended without recording %s; %s, %s.", why, w.PublishRun.ID, w.Commit, fallback, waited)
	case PublishBoundPassed:
		return fmt.Sprintf("Selection maps wait: ran out: %s, and publish run %d had not recorded %s %s after it started; %s, %s.",
			why, w.PublishRun.ID, w.Commit, LandedBound, fallback, waited)
	case NoPublishWait:
	}
	return fmt.Sprintf("Selection maps wait: publish outcome %d", int(w.Publish))
}

// landedReason says why the landed run leaves no record of the commit.
func (w Waited) landedReason() string {
	switch w.Outcome {
	case NoLandedPull:
		return fmt.Sprintf("no merged pull request landed %s, so no landed run will record it", w.Commit)
	case NoLandedRun:
		return fmt.Sprintf("no %s run of pull request #%d's final head %s exists or is queued", selection.GateWorkflow, w.Pull.Number, w.Pull.Head)
	case LandedFailed:
		return fmt.Sprintf("landed run %d of pull request #%d ended %s, so it records nothing of %s",
			w.Run.ID, w.Pull.Number, cmp.Or(w.Run.Conclusion, "without a conclusion"), w.Commit)
	case Recorded, LandedPassed, LandedBoundPassed:
	}
	return fmt.Sprintf("landed run %d of pull request #%d passed, but recorded another tree than %s's", w.Run.ID, w.Pull.Number, w.Commit)
}

// Waiter waits for the landed run of a main commit, and then for the
// publish run of its push, reading records and pull requests through GH,
// the gate's runs through Runs, the publish runs through Publish, the
// time through Now and pausing through Sleep.
type Waiter struct {
	GH      selection.GH
	Runs    gocache.Runs
	Publish PublishRuns
	Now     func() time.Time
	Sleep   func(context.Context, time.Duration) error
	// Progress receives a line each time what the landed run or the
	// publish run shows changes; nil discards them.
	Progress io.Writer
}

// Wait waits until the gate run of the pull request that landed commit,
// on that pull request's final head, has ended, within LandedBound of the
// run's start, and, when that leaves no record of commit, until the
// publish run of commit's push has recorded it, within LandedBound of
// that run's start; it returns what it found. A pull request merged
// before its run passed leaves commit without a landed record until the
// run passes. A landed run that tested another tree, as for a pull
// request merged behind main, or that ended red, and a direct push leave
// commit to the publish run, which runs the gate on the pushed commit and
// publishes its record. Wait returns at once when commit has a record,
// when the landed run has ended, when a bound has passed already and when
// the push has no publish run. A read that fails ends the wait with the
// error: the selection then diffs as without one.
func (w Waiter) Wait(ctx context.Context, commit string) (Waited, error) {
	start := w.Now()
	res, slept, err := w.landed(ctx, commit, start)
	if err != nil || !leavesToPublish(res) {
		return res, err
	}
	return w.published(ctx, res, start, slept)
}

// leavesToPublish reports whether the landed run's outcome leaves the
// commit's record to the publish run of its push.
func leavesToPublish(res Waited) bool {
	switch res.Outcome {
	case NoLandedPull, NoLandedRun, LandedFailed:
		return true
	case LandedPassed:
		return res.Record == nil
	case Recorded, LandedBoundPassed:
	}
	return false
}

// landed waits for the landed run of commit, reporting whether it paused.
func (w Waiter) landed(ctx context.Context, commit string, start time.Time) (Waited, bool, error) {
	res := Waited{Commit: commit}
	rec, err := selection.Recorded(ctx, w.GH, commit, true)
	if err != nil {
		return res, false, fmt.Errorf("the record of %s: %w", commit, err)
	}
	if rec != nil {
		res.Outcome, res.Record = Recorded, rec
		return res, false, nil
	}
	if res.Pull, err = selection.LandedPull(ctx, w.GH, commit); err != nil {
		return res, false, fmt.Errorf("the pull request that landed %s: %w", commit, err)
	}
	if res.Pull.Number == 0 {
		res.Outcome = NoLandedPull
		return res, false, nil
	}
	runs, err := w.runs(ctx, res.Pull)
	if err != nil {
		return res, false, err
	}
	if len(runs) == 0 {
		res.Outcome = NoLandedRun
		return res, false, nil
	}
	res.Run = slices.MaxFunc(runs, func(a, b gocache.Run) int { return cmp.Compare(a.ID, b.ID) })
	// The deadline is fixed at the first read: a rerun restarts the run's
	// attempt, and the test selection job's timeout holds one bound.
	deadline := res.Run.StartedAt.Add(LandedBound)
	said, slept := "", false
	for {
		if line := fmt.Sprintf("landed run %d is %s", res.Run.ID, res.Run.Status); line != said && w.Progress != nil {
			_, _ = fmt.Fprintln(w.Progress, line)
			said = line
		}
		now := w.Now()
		if slept {
			res.Waited = now.Sub(start)
		}
		if res.Run.Status == statusCompleted {
			res, err = w.ended(ctx, res)
			return res, slept, err
		}
		if !now.Before(deadline) {
			res.Outcome = LandedBoundPassed
			return res, slept, nil
		}
		if err := w.Sleep(ctx, min(gocache.PollInterval, deadline.Sub(now))); err != nil {
			return res, slept, fmt.Errorf("wait for landed run %d: %w", res.Run.ID, err)
		}
		slept = true
		if runs, err = w.runs(ctx, res.Pull); err != nil {
			return res, slept, err
		}
		if i := slices.IndexFunc(runs, func(r gocache.Run) bool { return r.ID == res.Run.ID }); i >= 0 {
			res.Run = runs[i]
		}
	}
}

// published waits for the publish run of res.Commit's push to publish the
// commit's record. It reads the published record each poll, not the
// run's end: the record is uploaded when the gate's maps and coverage
// jobs end, before the run's cache jobs, which gocache wait waits for. A
// landed record is not read again: the landed run's outcome says none
// will come.
func (w Waiter) published(ctx context.Context, res Waited, start time.Time, slept bool) (Waited, error) {
	runs, err := w.publishRuns(ctx, res.Commit)
	if err != nil {
		return res, err
	}
	if len(runs) == 0 {
		res.Publish = NoPublishRun
		return res, nil
	}
	res.PublishRun = slices.MaxFunc(runs, func(a, b gocache.PublishRun) int { return cmp.Compare(a.ID, b.ID) })
	deadline := res.PublishRun.StartedAt.Add(LandedBound)
	said := ""
	for {
		if line := fmt.Sprintf("publish run %d is %s", res.PublishRun.ID, res.PublishRun.Status); line != said && w.Progress != nil {
			_, _ = fmt.Fprintln(w.Progress, line)
			said = line
		}
		rec, err := selection.Recorded(ctx, w.GH, res.Commit, false)
		if err != nil {
			return res, fmt.Errorf("the record of %s: %w", res.Commit, err)
		}
		now := w.Now()
		if slept {
			res.Waited = now.Sub(start)
		}
		switch {
		case rec != nil:
			res.Publish, res.Record = PublishRecorded, rec
			return res, nil
		case res.PublishRun.Status == statusCompleted:
			res.Publish = PublishEnded
			return res, nil
		case !now.Before(deadline):
			res.Publish = PublishBoundPassed
			return res, nil
		}
		if err := w.Sleep(ctx, min(gocache.PollInterval, deadline.Sub(now))); err != nil {
			return res, fmt.Errorf("wait for publish run %d: %w", res.PublishRun.ID, err)
		}
		slept = true
		if runs, err = w.publishRuns(ctx, res.Commit); err != nil {
			return res, err
		}
		if i := slices.IndexFunc(runs, func(r gocache.PublishRun) bool { return r.ID == res.PublishRun.ID }); i >= 0 {
			res.PublishRun = runs[i]
		}
	}
}

// publishRuns lists the publish runs of commit's push.
func (w Waiter) publishRuns(ctx context.Context, commit string) ([]gocache.PublishRun, error) {
	runs, err := w.Publish.PublishRuns(ctx, commit)
	if err != nil {
		return nil, fmt.Errorf("the publish runs of %s: %w", commit, err)
	}
	return runs, nil
}

// runs lists the gate's runs of pull's final head.
func (w Waiter) runs(ctx context.Context, pull selection.Pull) ([]gocache.Run, error) {
	runs, err := w.Runs.PullRequestRuns(ctx, selection.GateWorkflow, pull.Head)
	if err != nil {
		return nil, fmt.Errorf("the %s runs of pull request #%d: %w", selection.GateWorkflow, pull.Number, err)
	}
	return runs, nil
}

// ended judges a landed run that has ended. A passed run's record is read
// again, so the line says whether the selection reads it: a pull request
// merged behind main passed on another tree than the commit's.
func (w Waiter) ended(ctx context.Context, res Waited) (Waited, error) {
	if res.Run.Conclusion != conclusionSuccess {
		res.Outcome = LandedFailed
		return res, nil
	}
	res.Outcome = LandedPassed
	rec, err := selection.Recorded(ctx, w.GH, res.Commit, true)
	if err != nil {
		return res, fmt.Errorf("the record of %s: %w", res.Commit, err)
	}
	res.Record = rec
	return res, nil
}

// WaitTools are what maps wait reads GitHub and the clock through.
type WaitTools struct {
	// GH returns the gh that reads records and pull requests in the
	// repository; nil leaves maps wait nothing to read.
	GH     func(ctx context.Context) (selection.GH, error)
	Getenv func(string) string
	Now    func() time.Time
	Sleep  func(context.Context, time.Duration) error
}

// fullCommit is a full commit hash.
var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

func newWait(load func(*cobra.Command) (Settings, error), t WaitTools) *cobra.Command {
	wait := &cobra.Command{
		Use:   "wait --commit <merge base>",
		Short: "Wait, within a bound, for the landed run or the publish run of a main commit to record it",
		Long: "wait waits for the record of --commit, so a test selection made afterwards diffs\n" +
			"from --commit rather than from an older record. First it waits for the record\n" +
			"the pull request which landed --commit leaves when its " + selection.GateWorkflow + " run on\n" +
			"its final head passes: a pull request merged before its run passed leaves its\n" +
			"commit without a record until then. When that leaves no record, because the run\n" +
			"tested another tree, as for a pull request merged behind main, or ended without\n" +
			"passing, or no pull request or no run landed --commit, it waits for the publish\n" +
			"run of --commit's push, which runs the gate on the pushed commit and publishes\n" +
			"its record. It reads each run every " + gocache.PollInterval.String() + " and stops " + LandedBound.String() + " after that run\n" +
			"started. It does not wait when --commit has a published or landed record, when\n" +
			"a run has ended, when a bound has passed or when the push has no publish run,\n" +
			"queued or otherwise. It prints one Markdown line for the job summary naming the\n" +
			"outcome, the runs and how long it waited, and a line to standard error each time\n" +
			"a run's status changes. A publish run that ends without the record, a bound\n" +
			"that passes and a read of GitHub that fails, which also prints a warning, leave\n" +
			"the test selection as without the wait: it diffs from the newest recorded\n" +
			"ancestor and names the commit it could not use. wait exits 0 however it ends. It\n" +
			"reads records and pull requests with gh, and the runs with GH_TOKEN, a token\n" +
			"with actions: read, GH_REPO, owner/name, and GITHUB_API_URL, which defaults to\n" +
			"api.github.com.",
		Example: "  infraweave-lab maps wait --commit \"$MERGE_BASE\"",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if !fullCommit.MatchString(s.Commit) {
				return fmt.Errorf("%w: %q is not a full commit hash", ErrNoCommit, s.Commit)
			}
			if t.GH == nil {
				return fmt.Errorf("%w: no GitHub to wait in", ErrRecord)
			}
			token := t.Getenv("GH_TOKEN")
			if token == "" {
				return fmt.Errorf("%w: GH_TOKEN is unset; wait reads the landed and publish runs with it", ErrRecord)
			}
			runs, err := gocache.NewRuns(token, t.Getenv("GH_REPO"), t.Getenv("GITHUB_API_URL"))
			if err != nil {
				return fmt.Errorf("%w: %w", ErrRecord, err)
			}
			publish, err := gocache.NewActions(token, t.Getenv("GH_REPO"), t.Getenv("GITHUB_API_URL"))
			if err != nil {
				return fmt.Errorf("%w: %w", ErrRecord, err)
			}
			gh, err := t.GH(cmd.Context())
			if err != nil {
				return fmt.Errorf("%w: %w", ErrRecord, err)
			}
			w := Waiter{GH: gh, Runs: runs, Publish: publish, Now: t.Now, Sleep: t.Sleep, Progress: cmd.ErrOrStderr()}
			r, err := w.Wait(cmd.Context(), s.Commit)
			switch {
			case err != nil && cmd.Context().Err() != nil:
				return err
			case err != nil:
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "::warning title=maps wait::%v\n", err)
				_, err = fmt.Fprintf(cmd.OutOrStdout(),
					"Selection maps wait: the runs that record %s could not be read, so the selection diffs as without the wait: %v.\n", s.Commit, err)
				return err //nolint:wrapcheck // a write to the caller's writer
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), r)
			return err //nolint:wrapcheck // a write to the caller's writer
		},
	}
	wait.Flags().String("commit", "", "Main commit whose landed run or publish run to wait for.\n"+
		"Values: a full 40-hex commit hash.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, the merge base the gate's test selection diffs from.")
	return wait
}
