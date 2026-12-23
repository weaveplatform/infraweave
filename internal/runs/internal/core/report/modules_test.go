package report_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// modules is a runsapi.RunModules that keeps the runs it hears applied
// and fails with err.
type modules struct {
	applied []kernel.ULID
	err     error
}

func (m *modules) Resolved(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID, []runsapi.ResolvedModule) error {
	return m.err
}

func (m *modules) Applied(_ context.Context, _ kernel.AccountID, _, run kernel.ULID) error {
	m.applied = append(m.applied, run)
	return m.err
}

// TestUnitReportTellsWhichRunApplied checks that a tracked run's
// succeeded apply is told to the domain that owns modules, whose failure
// fails the report, and that a failed apply is not.
func TestUnitReportTellsWhichRunApplied(t *testing.T) {
	t.Parallel()
	down := errors.New("down")
	for _, c := range []struct {
		name  string
		event workersapi.ReportEvent
		err   error
		told  bool
	}{
		{"a succeeded apply", workersapi.ReportSucceeded, nil, true},
		{"a record that fails", workersapi.ReportSucceeded, down, true},
		{"a failed apply", workersapi.ReportFailed, nil, false},
	} {
		w := newWorld(kernel.RunTypeTracked, kernel.RunStateApplying)
		w.applied(`{}`)
		heard := &modules{err: c.err}
		w.svc.BindModules(heard)
		if _, err := w.report(t, 2, kernel.RunStateApplying, c.event); !errors.Is(err, c.err) {
			t.Errorf("%s: the report = %v, want %v", c.name, err, c.err)
		}
		if slices.Contains(heard.applied, w.s.run.ID) != c.told {
			t.Errorf("%s: told %v of the run %s", c.name, heard.applied, w.s.run.ID)
		}
	}
}
