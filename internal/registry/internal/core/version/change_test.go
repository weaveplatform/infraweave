package version_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// TestUnitProposedChangeFailures checks that a proposing push fails with
// whichever read or write fails, so that its delivery is tried again.
func TestUnitProposedChangeFailures(t *testing.T) {
	for name, change := range map[string]func(*fixture){
		"no source is bound":              func(f *fixture) { f.svc = f.service(true, false, true) },
		"no run is bound":                 func(f *fixture) { f.svc = f.service(true, true, false) },
		"the commit is unresolved":        func(f *fixture) { f.sources.resolveErr = errBoom },
		"the file is unread":              func(f *fixture) { f.sources.fileErr = errBoom },
		"the commit's test runs unread":   func(f *fixture) { f.store.errs["CommitTestRuns"] = errBoom },
		"the change is not recorded":      func(f *fixture) { f.store.errs["AddChange"] = errBoom },
		"the runs' elements are not read": func(f *fixture) { f.elementsErr = errBoom },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.sources.file, f.sources.hasFile = "tests:\n  - name: plain\n", true
			change(f)
			err := f.svc.Pushed(t.Context(), registryapi.Push{
				Account: f.modules.m.Account, Module: f.modules.m.ID, Branch: "feature", Commit: strings.Repeat("a", 40),
				Outcome: registryapi.PushPropose, Untested: true,
			})
			if err == nil {
				t.Error("Pushed = nil, want the failure")
			}
		})
	}
}

// TestUnitRetriedRefusals checks the runs a retry is not recorded for: one
// no proposed change owns, one of a disabled module and one unread.
func TestUnitRetriedRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*fixture)
		want   error
	}{
		"no test run":          {func(f *fixture) { f.store.errs["TestRunOf"] = version.ErrNotFound }, runsapi.ErrNotProposedTest},
		"a version's test run": {func(f *fixture) { f.store.run.Change = kernel.ULID{} }, runsapi.ErrNotProposedTest},
		"a disabled module":    {func(f *fixture) { f.modules.m.Disabled = true }, runsapi.ErrModuleDisabled},
		"an unread test run":   {func(f *fixture) { f.store.errs["TestRunOf"] = errBoom }, errBoom},
		"an unread module":     {func(f *fixture) { f.modules.err = errBoom }, errBoom},
		"an unwritten run":     {func(f *fixture) { f.store.errs["AddTestRun"] = errBoom }, errBoom},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.store.run = version.TestRun{Account: f.modules.m.Account, Module: f.modules.m.ID, Change: kernel.NewULID(), Run: kernel.NewULID()}
			tc.change(f)
			if err := f.svc.Retried(t.Context(), f.modules.m.Account, f.store.run.Run, kernel.NewULID()); !errors.Is(err, tc.want) {
				t.Errorf("Retried = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestUnitProposedChangeOfARefusedTestCase checks that a push whose file
// has a test case no run can take starts nothing and is not tried again.
func TestUnitProposedChangeOfARefusedTestCase(t *testing.T) {
	f := newFixture(t)
	f.sources.file, f.sources.hasFile = "tests:\n  - name: plain\n", true
	f.runtime.err = &kernel.Invalid{Detail: "no such tool"}
	if err := f.svc.Pushed(t.Context(), registryapi.Push{
		Account: f.modules.m.Account, Module: f.modules.m.ID, Branch: "feature", Commit: strings.Repeat("a", 40), Outcome: registryapi.PushPropose,
	}); err != nil || len(f.creator.reqs) != 0 {
		t.Errorf("Pushed = %v and started %+v, want nothing", err, f.creator.reqs)
	}
}
