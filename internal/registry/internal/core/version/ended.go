package version

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/testcase"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

var _ runsapi.TestHook = (*Service)(nil)

// Ended judges the test case whose run e ended, in the transaction that
// ends the run: it records whether the case passed, makes a PENDING
// version FAILED at its first case that did not, leaving its other runs
// to end on their own, and ACTIVE once every case passed and, for a
// version a PARSE run parses, that run finished. The version's
// row is locked before its test runs' rows on every path, so two runs
// ending together wait on each other rather than deadlock. An ending no
// version names, such as that of a deleted version's run, and one heard
// before change nothing.
//
// ref: decision 0014 § "Module versions", "Test outcome"
// ref: Spacelift as observed, 2026-12-19: the version FAILED as soon as the first test run failed; that run carried on to its own end
// ref: capture C362
func (s *Service) Ended(ctx context.Context, e runsapi.TestEnded) error {
	r, err := s.store.TestRunOf(ctx, e.Account, e.Run)
	if errors.Is(err, ErrNotFound) {
		return nil
	} else if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	if r.Version.IsZero() {
		return s.proposalEnded(ctx, e, r)
	}
	v, err := s.store.LockVersion(ctx, e.Account, r.Module, r.Version)
	if errors.Is(err, ErrNotFound) {
		return nil
	} else if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	passed := testcase.Passed(r.Negative, e)
	recorded, err := s.store.SetTestPassed(ctx, e.Account, e.Run, passed)
	if err != nil || !recorded || v.State != StatePending {
		return err //nolint:wrapcheck // the store names the write
	}
	if !passed {
		if err := s.settled(ctx, v, StateFailed); err != nil {
			return err
		}
		return s.skipDependants(ctx, suite{v: v}, r)
	}
	runs, err := s.store.TestRuns(ctx, v.Account, v.Module, v.ID)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	done, started, passedIDs := 0, map[int]bool{}, map[string]bool{}
	for _, t := range runs {
		started[t.Index] = true
		if t.Passed != nil && *t.Passed {
			done++
			if t.ID != "" {
				passedIDs[t.ID] = true
			}
		}
	}
	if done >= v.TestCount {
		if !parsed(v) {
			return nil
		}
		return s.settled(ctx, v, StateActive)
	}
	return s.startReady(ctx, suite{v: v}, started, passedIDs)
}

// proposalEnded judges the test case of a proposed local workspace, or of
// a proposed change, whose run e ended, r its record: a case that passed starts the cases that
// waited on it, and one that did not skips them, as a version's do. The
// proposal's row is locked first, so two runs ending together start a
// dependant once. No version changes.
//
// ref: report 15 § 5.1, § 5.2
func (s *Service) proposalEnded(ctx context.Context, e runsapi.TestEnded, r TestRun) error {
	u, err := s.lockProposal(ctx, r)
	if errors.Is(err, ErrNotFound) {
		return nil
	} else if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	passed := testcase.Passed(r.Negative, e)
	recorded, err := s.store.SetTestPassed(ctx, e.Account, e.Run, passed)
	if err != nil || !recorded {
		return err //nolint:wrapcheck // the store names the write
	}
	if !passed {
		return s.skipDependants(ctx, u, r)
	}
	runs, err := u.runs(ctx, s.store)
	if err != nil {
		return err
	}
	started, passedIDs := map[int]bool{}, map[string]bool{}
	for _, t := range runs {
		started[t.Index] = true
		if t.Passed != nil && *t.Passed && t.ID != "" {
			passedIDs[t.ID] = true
		}
	}
	return s.startReady(ctx, u, started, passedIDs)
}

// lockProposal reads the suite of r, a run of no version, holding its row
// until the transaction ends.
func (s *Service) lockProposal(ctx context.Context, r TestRun) (suite, error) {
	if !r.Change.IsZero() {
		c, err := s.store.LockChange(ctx, r.Account, r.Module, r.Change)
		return c.suite(), err //nolint:wrapcheck // the store names the read
	}
	w, err := s.store.LockWorkspace(ctx, r.Account, r.Module, r.Workspace)
	return w.suite(), err //nolint:wrapcheck // as above
}

// skipDependants gives each of u's cases not yet started that depends on
// failed's case, directly or through another such case, a run created
// SKIPPED whose note names the run of the case it depends on.
//
// ref: Spacelift as observed, 2026-12-22 (C351): the dependant's history is QUEUED>SKIPPED, noted "run <id> from stack iwcmod, which this stack depends on, did not finish successfully or was skipped"
func (s *Service) skipDependants(ctx context.Context, u suite, failed TestRun) error {
	if failed.ID == "" {
		return nil
	}
	v := u.v
	cases, err := u.cases(ctx, s.store)
	if err != nil {
		return err
	}
	runs, err := u.runs(ctx, s.store)
	if err != nil {
		return err
	}
	started := map[int]bool{}
	for _, t := range runs {
		started[t.Index] = true
	}
	if u, err = s.tracking(ctx, u); err != nil {
		return err
	}
	m, err := s.modules.ByID(ctx, v.Account, v.Module)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	type upstream struct {
		id  string
		run kernel.ULID
	}
	for queue := []upstream{{failed.ID, failed.Run}}; len(queue) > 0; queue = queue[1:] {
		up := queue[0]
		for i, c := range cases {
			if started[i] || !slices.Contains(c.DependsOn, up.id) {
				continue
			}
			started[i] = true
			note := fmt.Sprintf("run %s from module %s, which this module depends on, did not finish successfully or was skipped",
				up.run, m.Slug)
			run, err := s.startTest(ctx, u, cases, i, note)
			if err != nil {
				return err
			}
			if c.ID != "" {
				queue = append(queue, upstream{c.ID, run})
			}
		}
	}
	return nil
}

// startReady starts each of u's cases not yet started whose dependencies
// have all passed.
//
// ref: report 15 § 5.1, "in depends_on order when set"
func (s *Service) startReady(ctx context.Context, u suite, started map[int]bool, passed map[string]bool) error {
	cases, err := u.cases(ctx, s.store)
	if err != nil {
		return err
	}
	var ready []int
	for i, c := range cases {
		if started[i] || len(c.DependsOn) == 0 {
			continue
		}
		if !slices.ContainsFunc(c.DependsOn, func(d string) bool { return !passed[d] }) {
			ready = append(ready, i)
		}
	}
	return s.startTests(ctx, u, cases, ready)
}
