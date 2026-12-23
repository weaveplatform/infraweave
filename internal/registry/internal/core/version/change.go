package version

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/testcase"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// Change is a proposed change of a module: a commit pushed to one of its
// repository's branches whose test cases run without releasing a version.
type Change struct {
	Account   kernel.AccountID
	Module    kernel.ULID
	ID        kernel.ULID
	Branch    string
	Commit    registryapi.Commit
	Tests     []testcase.Case
	CreatedAt time.Time
}

// suite is what c's test runs test.
func (c Change) suite() suite {
	return suite{v: Version{Account: c.Account, Module: c.Module, Commit: c.Commit}, change: c.ID, branch: c.Branch}
}

// proposed starts the test cases that the configuration file at p's
// commit names, on p's branch, in depends_on order: no version is
// created and no number read. A branch's commit is tested once, however
// often its push is delivered. A disabled module, a file that names no
// test case and one that does not parse start nothing and answer nil, as
// a tracking push does. A p that asks for an untested commit starts
// nothing while a run of the module tested it, on any branch.
//
// ref: Spacelift as observed, 2026-12-19: one TESTING run per test case, belonging to no version, triggeredBy empty
// ref: Spacelift as observed, 2026-12-23 (C383): a pull request starts the runs of a head that has none, and only then
func (s *Service) proposed(ctx context.Context, m port.Module, p registryapi.Push) error {
	src, err := s.source()
	if err != nil {
		return err
	}
	commit, err := src.Resolve(ctx, m.Account, m.ID, p.Commit)
	if err != nil {
		return err //nolint:wrapcheck // the vcs domain names the read
	}
	_, tests, err := s.readFile(ctx, src, m, commit.Hash, true)
	if err != nil {
		return silent(err)
	}
	if len(tests) == 0 {
		return nil
	}
	d, err := s.testRunDeps()
	if err != nil {
		return err
	}
	if err := checkCases(d.Runtime, tests); err != nil {
		return silent(err)
	}
	c := Change{
		Account: m.Account, Module: m.ID, ID: kernel.NewULID(), Branch: p.Branch, Commit: commit, Tests: tests, CreatedAt: s.now(),
	}
	//nolint:wrapcheck // each step in the transaction names itself
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		if p.Untested {
			tested, err := s.store.CommitTestRuns(ctx, m.Account, []kernel.ULID{m.ID}, commit.Hash)
			if err != nil || len(tested) > 0 {
				return err //nolint:wrapcheck // the store names the read
			}
		}
		added, err := s.store.AddChange(ctx, c)
		if err != nil || !added {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.startTests(ctx, c.suite(), tests, independent(tests))
	})
}

// independent are the indexes of the cases that wait on no other.
func independent(cases []testcase.Case) []int {
	var out []int
	for i, c := range cases {
		if len(c.DependsOn) == 0 {
			out = append(out, i)
		}
	}
	return out
}

// silent is nil for err, a *kernel.Invalid, which a proposing push does
// not report, and any other err as it is.
func silent(err error) error {
	if _, ok := errors.AsType[*kernel.Invalid](err); ok {
		return nil
	}
	return err
}

var _ runsapi.TestRetries = (*Service)(nil)

// Retried records to as the test run of the case that from, a proposed
// change's run, tests: the newest run of a case is the one its commit
// reports and its dependants wait on.
//
// ref: Spacelift as observed, 2026-12-19: "A versionless test run has canRetry: true; runRetry creates a new TESTING run with the same title"
func (s *Service) Retried(ctx context.Context, acct kernel.AccountID, from, to kernel.ULID) error {
	r, err := s.store.TestRunOf(ctx, acct, from)
	if errors.Is(err, ErrNotFound) || err == nil && r.Change.IsZero() {
		return fmt.Errorf("%w: %s", runsapi.ErrNotProposedTest, from)
	} else if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	m, err := s.modules.ByID(ctx, acct, r.Module)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	if m.Disabled {
		return fmt.Errorf("%w: %s", runsapi.ErrModuleDisabled, m.Slug)
	}
	r.Run, r.Passed, r.CreatedAt = to, nil, s.now()
	return s.store.AddTestRun(ctx, r) //nolint:wrapcheck // the store names the write
}
