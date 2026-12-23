package version_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/testcase"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// endedFixture is a PENDING version of four cases, b after a, c after b
// and d after none, whose run of a ends; a and d have started.
func endedFixture(t *testing.T) (*fixture, runsapi.TestEnded) {
	t.Helper()
	f := newFixture(t)
	v := f.store.v
	f.store.v.TestCount = 4
	f.store.cases = []testcase.Case{
		{Name: "a", ID: "a"},
		{Name: "b", ID: "b", DependsOn: []string{"a"}},
		{Name: "c", DependsOn: []string{"b"}},
		{Name: "d", ID: "d"},
	}
	f.store.runs = []version.TestRun{
		{Account: v.Account, Module: v.Module, Version: v.ID, Run: kernel.NewULID(), Index: 0, ID: "a"},
		{Account: v.Account, Module: v.Module, Version: v.ID, Run: kernel.NewULID(), Index: 3, ID: "d"},
	}
	f.store.run = f.store.runs[0]
	return f, runsapi.TestEnded{Account: v.Account, Module: v.Module, Run: f.store.run.Run, State: kernel.RunStateFailed}
}

// TestUnitTestRunEnded checks how a test run's end judges its version:
// an end no version names or heard before changes nothing, a failure
// makes the version FAILED and skips the cases that depend on it, and a
// pass starts the cases it was the last dependency of, or makes the
// version ACTIVE after the last case passes.
func TestUnitTestRunEnded(t *testing.T) {
	for _, tc := range []struct {
		name    string
		state   kernel.RunState
		setup   func(f *fixture)
		want    func(error) bool
		states  []version.State
		created int
	}{
		{name: "no version names the run", setup: func(f *fixture) { f.store.errs["TestRunOf"] = version.ErrNotFound }, want: is(nil)},
		{name: "the test run is unread", setup: func(f *fixture) { f.store.errs["TestRunOf"] = errBoom }, want: is(errBoom)},
		{name: "the version is gone", setup: func(f *fixture) { f.store.errs["LockVersion"] = version.ErrNotFound }, want: is(nil)},
		{name: "the version is unread", setup: func(f *fixture) { f.store.errs["LockVersion"] = errBoom }, want: is(errBoom)},
		{name: "the outcome is not written", setup: func(f *fixture) { f.store.errs["SetTestPassed"] = errBoom }, want: is(errBoom)},
		{name: "the end was heard before", setup: func(f *fixture) { f.store.recorded = false }, want: is(nil)},
		{name: "the version has FAILED", setup: func(f *fixture) { f.store.v.State = version.StateFailed }, want: is(nil)},
		{name: "the failure is not written", setup: func(f *fixture) { f.store.errs["SetVersionState"] = errBoom }, want: is(errBoom)},
		{
			name: "a case with no ID fails", setup: func(f *fixture) { f.store.run.ID = "" }, want: is(nil),
			states: []version.State{version.StateFailed},
		},
		{
			name: "the cases are unread for skipping", setup: func(f *fixture) { f.store.errs["TestCases"] = errBoom },
			want: is(errBoom), states: []version.State{version.StateFailed},
		},
		{
			name: "the runs are unread for skipping", setup: func(f *fixture) { f.store.errs["TestRuns"] = errBoom },
			want: is(errBoom), states: []version.State{version.StateFailed},
		},
		{
			name: "the module is unread for skipping", setup: func(f *fixture) { f.modules.err = errBoom },
			want: is(errBoom), states: []version.State{version.StateFailed},
		},
		{
			name: "the skipped run is not created", setup: func(f *fixture) { f.creator.err = errBoom },
			want: is(errBoom), states: []version.State{version.StateFailed},
		},
		{
			name: "the runs are unread after a pass", state: kernel.RunStateFinished,
			setup: func(f *fixture) { f.store.errs["TestRuns"] = errBoom }, want: is(errBoom),
		},
		{
			name: "the cases are unread after a pass", state: kernel.RunStateFinished,
			setup: func(f *fixture) { f.store.errs["TestCases"] = errBoom }, want: is(errBoom),
		},
		{name: "a pass starts the case after it", state: kernel.RunStateFinished, setup: func(*fixture) {}, want: is(nil), created: 1},
		{
			name: "the last pass", state: kernel.RunStateFinished, setup: func(f *fixture) { f.store.v.TestCount = 1 },
			want: is(nil), states: []version.State{version.StateActive},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, e := endedFixture(t)
			if tc.state != "" {
				e.State = tc.state
			}
			tc.setup(f)
			if err := f.svc.Ended(t.Context(), e); !tc.want(err) {
				t.Fatalf("Ended = %v", err)
			}
			if !slices.Equal(f.store.states, tc.states) || len(f.creator.reqs) != tc.created {
				t.Errorf("states %v and %d runs created, want %v and %d", f.store.states, len(f.creator.reqs), tc.states, tc.created)
			}
		})
	}
	t.Run("a failure skips its dependants in order", func(t *testing.T) {
		f, e := endedFixture(t)
		if err := f.svc.Ended(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		note := "run %s from module vpc, which this module depends on, did not finish successfully or was skipped"
		if len(f.creator.reqs) != 2 ||
			f.creator.reqs[0].Title != "b" || f.creator.reqs[0].SkipNote != fmt.Sprintf(note, e.Run) ||
			f.creator.reqs[1].Title != "c" || f.creator.reqs[1].SkipNote != fmt.Sprintf(note, f.creator.ids[0]) {
			t.Errorf("created %+v", f.creator.reqs)
		}
		if !slices.Equal(f.store.states, []version.State{version.StateFailed}) || len(f.store.runs) != 4 {
			t.Errorf("states %v, %d runs recorded", f.store.states, len(f.store.runs))
		}
	})
	t.Run("a pass is recorded once", func(t *testing.T) {
		f, e := endedFixture(t)
		e.State = kernel.RunStateFinished
		if err := f.svc.Ended(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		if p := f.store.runs[0].Passed; p == nil || !*p || f.creator.reqs[0].Title != "b" {
			t.Errorf("a's outcome %v, started %+v", p, f.creator.reqs)
		}
	})
}
