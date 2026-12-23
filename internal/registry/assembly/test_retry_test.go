package assembly

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// retried tells the registry that to retries from.
func (h testRunHarness) retried(t *testing.T, from, to kernel.ULID) error {
	t.Helper()
	//nolint:wrapcheck // the test reads the registry's error
	return tx.Do(t.Context(), h.db, tx.Options{}, func(ctx context.Context) error {
		return h.d.TestRetries().Retried(ctx, h.acct, from, to)
	})
}

// TestAccARetriedTestRunStandsForItsCase checks that the run that retries a
// proposed change's takes over its test case: its outcome is the commit's
// and starts the cases that wait on it, and neither a version's run nor one
// of a disabled module is replaced.
func TestAccARetriedTestRunStandsForItsCase(t *testing.T) {
	h := newTestRunHarness(t, chainedCases)
	commit := strings.Repeat("a", 40)
	h.propose(t, "feature", commit)
	failed, retry := h.runs.ids[0], kernel.NewULID()
	h.end(t, failed, kernel.RunStateFailed, kernel.RunStatePlanning, true)
	if err := h.retried(t, failed, retry); err != nil {
		t.Fatalf("Retried = %v", err)
	}
	tests, err := h.d.Modules().CommitTests(t.Context(), h.acct, []kernel.ULID{h.module}, commit)
	if err != nil || len(tests) != 2 || tests[0].Run != retry || tests[0].Name != "a" || tests[0].Passed != nil {
		t.Fatalf("CommitTests after the retry = %+v, %v", tests, err)
	}
	h.end(t, retry, kernel.RunStateFinished, "", true)
	tests, err = h.d.Modules().CommitTests(t.Context(), h.acct, []kernel.ULID{h.module}, commit)
	if err != nil || tests[0].Passed == nil || !*tests[0].Passed {
		t.Errorf("CommitTests after the retry passed = %+v, %v", tests, err)
	}
	if err := h.retried(t, kernel.NewULID(), kernel.NewULID()); !errors.Is(err, runsapi.ErrNotProposedTest) {
		t.Errorf("a retry of an unknown run = %v", err)
	}
	if _, err := h.d.svc.SetDisabled(t.Context(), kernel.Principal{AccountID: h.acct}, "terraform-aws-vpc", true); err != nil {
		t.Fatal(err)
	}
	if err := h.retried(t, retry, kernel.NewULID()); !errors.Is(err, runsapi.ErrModuleDisabled) {
		t.Errorf("a retry on a disabled module = %v", err)
	}

	h = newTestRunHarness(t, chainedCases)
	h.released(t)
	if err := h.retried(t, h.runs.ids[0], kernel.NewULID()); !errors.Is(err, runsapi.ErrNotProposedTest) {
		t.Errorf("a retry of a version's run = %v", err)
	}
}
