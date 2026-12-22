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
// to end on their own, and ACTIVE once every case passed. The version's
// row is locked before its test runs' rows on every path, so two runs
// ending together wait on each other rather than deadlock. An ending no
// version names, such as that of a deleted version's run, and one heard
// before change nothing.
//
// ref: decision 0014 § "Module versions", "Test outcome"
// ref: Spacelift as observed, 2026-12-19: the version FAILED as soon as the first test run failed; that run carried on to its own end
func (s *Service) Ended(ctx context.Context, e runsapi.TestEnded) error {
	r, err := s.store.TestRunOf(ctx, e.Account, e.Run)
	if errors.Is(err, ErrNotFound) {
		return nil
	} else if err != nil {
		return err //nolint:wrapcheck // the store names the read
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
		if err := s.store.SetVersionState(ctx, v.Account, v.Module, v.ID, StateFailed); err != nil {
			return err //nolint:wrapcheck // as above
		}
		return s.skipDependants(ctx, v, r)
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
		return s.store.SetVersionState(ctx, v.Account, v.Module, v.ID, StateActive) //nolint:wrapcheck // as above
	}
	return s.startReady(ctx, v, started, passedIDs)
}

// skipDependants gives each of v's cases not yet started that depends on
// failed's case, directly or through another such case, a run created
// SKIPPED whose note names the run of the case it depends on.
//
// ref: Spacelift as observed, 2026-12-22 (C351): the dependant's history is QUEUED>SKIPPED, noted "run <id> from stack iwcmod, which this stack depends on, did not finish successfully or was skipped"
func (s *Service) skipDependants(ctx context.Context, v Version, failed TestRun) error {
	if failed.ID == "" {
		return nil
	}
	cases, err := s.store.TestCases(ctx, v.Account, v.Module, v.ID)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	runs, err := s.store.TestRuns(ctx, v.Account, v.Module, v.ID)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	started := map[int]bool{}
	for _, t := range runs {
		started[t.Index] = true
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
		u := queue[0]
		for i, c := range cases {
			if started[i] || !slices.Contains(c.DependsOn, u.id) {
				continue
			}
			started[i] = true
			note := fmt.Sprintf("run %s from module %s, which this module depends on, did not finish successfully or was skipped",
				u.run, m.Slug)
			run, err := s.startTest(ctx, v, cases, i, note)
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

// startReady starts each of v's cases not yet started whose dependencies
// have all passed.
//
// ref: report 15 § 5.1, "in depends_on order when set"
func (s *Service) startReady(ctx context.Context, v Version, started map[int]bool, passed map[string]bool) error {
	cases, err := s.store.TestCases(ctx, v.Account, v.Module, v.ID)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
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
	return s.startTests(ctx, v, cases, ready)
}
