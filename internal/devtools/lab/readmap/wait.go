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

// LandedBound is how long after the landed run started Wait gives up on
// it. Of the 30 successful pull-request runs of the quality gate from
// 2026-12-17 to 2026-12-20, those that ran the whole selection took 26 to
// 53 minutes from start to end, and those from 2026-12-18 on 26 to 39;
// the bound leaves 6 minutes over the longest of the latter. A run that
// takes longer leaves the selection as it is without a wait. The gate's
// test selection job's timeout-minutes must hold the test selection's own
// 10 minutes, this and gocache.PublishBound, which the ci rules check.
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

// Waited is what Wait found and how long it waited.
type Waited struct {
	Outcome WaitOutcome
	// Commit is the commit whose record was waited for.
	Commit string
	// Record is the commit's record, when Recorded, or when LandedPassed
	// and the run tested the commit's tree.
	Record *selection.Record
	// Pull is the pull request that landed Commit, and Run the latest
	// attempt of its gate run on Pull.Head that was read.
	Pull   selection.Pull
	Run    gocache.Run
	Waited time.Duration
}

// String is the result as one Markdown line for the job summary.
func (w Waited) String() string {
	waited := "no wait"
	if w.Waited > 0 {
		waited = "waited " + w.Waited.Round(time.Second).String()
	}
	fallback := "the selection diffs from the newest recorded ancestor and names " + w.Commit
	switch w.Outcome {
	case Recorded:
		kind := "published"
		if w.Record.Landed {
			kind = "landed"
		}
		return fmt.Sprintf("Selection maps wait: not needed: %s has a %s record, of run %d; %s.", w.Commit, kind, w.Record.Run, waited)
	case NoLandedPull:
		return fmt.Sprintf("Selection maps wait: not needed: no merged pull request landed %s, so no landed run will record it; %s, %s.", w.Commit, fallback, waited)
	case NoLandedRun:
		return fmt.Sprintf("Selection maps wait: not needed: no %s run of pull request #%d's final head %s exists or is queued; %s, %s.",
			selection.GateWorkflow, w.Pull.Number, w.Pull.Head, fallback, waited)
	case LandedPassed:
		if w.Record == nil {
			return fmt.Sprintf("Selection maps wait: landed run %d of pull request #%d passed, but recorded another tree than %s's; %s, %s.",
				w.Run.ID, w.Pull.Number, w.Commit, fallback, waited)
		}
		return fmt.Sprintf("Selection maps wait: landed run %d of pull request #%d passed; the selection diffs from %s with its record, %s.",
			w.Run.ID, w.Pull.Number, w.Commit, waited)
	case LandedFailed:
		return fmt.Sprintf("Selection maps wait: landed run %d of pull request #%d ended %s, so it records nothing of %s; %s, %s.",
			w.Run.ID, w.Pull.Number, cmp.Or(w.Run.Conclusion, "without a conclusion"), w.Commit, fallback, waited)
	case LandedBoundPassed:
		return fmt.Sprintf("Selection maps wait: ran out: landed run %d of pull request #%d had not passed %s after it started; %s, %s.",
			w.Run.ID, w.Pull.Number, LandedBound, fallback, waited)
	}
	return fmt.Sprintf("Selection maps wait: outcome %d", int(w.Outcome))
}

// Waiter waits for the landed run of a main commit, reading records and
// pull requests through GH, the gate's runs through Runs, the time
// through Now and pausing through Sleep.
type Waiter struct {
	GH    selection.GH
	Runs  gocache.Runs
	Now   func() time.Time
	Sleep func(context.Context, time.Duration) error
	// Progress receives a line each time what the landed run shows
	// changes; nil discards them.
	Progress io.Writer
}

// Wait waits until the gate run of the pull request that landed commit,
// on that pull request's final head, has ended, within LandedBound of the
// run's start, and returns what it found. A pull request merged before
// its run passed leaves commit without a landed record until the run
// passes, and the publish workflow, which ran at the merge, publishes
// nothing for it, so that run is the one record of commit that can still
// come. Wait returns at once when commit has a record, when no merged
// pull request landed it, when the final head has no gate run, when the
// run has ended and when the bound has passed already. A read that fails
// ends the wait with the error: the selection then diffs as without one.
func (w Waiter) Wait(ctx context.Context, commit string) (Waited, error) {
	start := w.Now()
	res := Waited{Commit: commit}
	rec, err := selection.Recorded(ctx, w.GH, commit, true)
	if err != nil {
		return res, fmt.Errorf("the record of %s: %w", commit, err)
	}
	if rec != nil {
		res.Outcome, res.Record = Recorded, rec
		return res, nil
	}
	if res.Pull, err = selection.LandedPull(ctx, w.GH, commit); err != nil {
		return res, fmt.Errorf("the pull request that landed %s: %w", commit, err)
	}
	if res.Pull.Number == 0 {
		res.Outcome = NoLandedPull
		return res, nil
	}
	runs, err := w.runs(ctx, res.Pull)
	if err != nil {
		return res, err
	}
	if len(runs) == 0 {
		res.Outcome = NoLandedRun
		return res, nil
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
			return w.ended(ctx, res)
		}
		if !now.Before(deadline) {
			res.Outcome = LandedBoundPassed
			return res, nil
		}
		if err := w.Sleep(ctx, min(gocache.PollInterval, deadline.Sub(now))); err != nil {
			return res, fmt.Errorf("wait for landed run %d: %w", res.Run.ID, err)
		}
		slept = true
		if runs, err = w.runs(ctx, res.Pull); err != nil {
			return res, err
		}
		if i := slices.IndexFunc(runs, func(r gocache.Run) bool { return r.ID == res.Run.ID }); i >= 0 {
			res.Run = runs[i]
		}
	}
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
		Short: "Wait, within a bound, for the landed run of a main commit to record it",
		Long: "wait waits for the record of --commit that the pull request which landed it\n" +
			"leaves when its " + selection.GateWorkflow + " run on its final head passes, so a test\n" +
			"selection made afterwards diffs from --commit rather than from an older\n" +
			"record. A pull request merged before its run passed leaves its commit without a\n" +
			"record until then: the publish workflow, which runs at the merge, finds no\n" +
			"passed run and publishes nothing. wait reads that run every " + gocache.PollInterval.String() + " and stops\n" +
			LandedBound.String() + " after the run started. It does not wait when --commit has a published\n" +
			"or landed record, when no merged pull request landed it, as for a direct push,\n" +
			"when the final head has no run, queued or otherwise, when the run has ended, or\n" +
			"when the bound has passed. It prints one Markdown line for the job summary\n" +
			"naming the outcome, the landed run and how long it waited, and a line to standard\n" +
			"error each time the run's status changes. A run that ends without passing, a\n" +
			"bound that passes and a read of GitHub that fails, which also prints a warning,\n" +
			"leave the test selection as without the wait: it diffs from the newest recorded\n" +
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
				return fmt.Errorf("%w: GH_TOKEN is unset; wait reads the landed run with it", ErrRecord)
			}
			runs, err := gocache.NewRuns(token, t.Getenv("GH_REPO"), t.Getenv("GITHUB_API_URL"))
			if err != nil {
				return fmt.Errorf("%w: %w", ErrRecord, err)
			}
			gh, err := t.GH(cmd.Context())
			if err != nil {
				return fmt.Errorf("%w: %w", ErrRecord, err)
			}
			w := Waiter{GH: gh, Runs: runs, Now: t.Now, Sleep: t.Sleep, Progress: cmd.ErrOrStderr()}
			r, err := w.Wait(cmd.Context(), s.Commit)
			switch {
			case err != nil && cmd.Context().Err() != nil:
				return err
			case err != nil:
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "::warning title=maps wait::%v\n", err)
				_, err = fmt.Fprintf(cmd.OutOrStdout(),
					"Selection maps wait: the landed run of %s could not be read, so the selection diffs as without the wait: %v.\n", s.Commit, err)
				return err //nolint:wrapcheck // a write to the caller's writer
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), r)
			return err //nolint:wrapcheck // a write to the caller's writer
		},
	}
	wait.Flags().String("commit", "", "Main commit whose landed run to wait for.\n"+
		"Values: a full 40-hex commit hash.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, the merge base the gate's test selection diffs from.")
	return wait
}
