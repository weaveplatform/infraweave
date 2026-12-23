package assembly

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// heardModules is a runsapi.RunModules that keeps what it hears, in the
// transaction it is called in, and fails with err.
type heardModules struct {
	resolved []resolvedCall
	ended    []endedCall
	err      error
}

// endedCall is one call of Ended.
type endedCall struct {
	run      kernel.ULID
	finished bool
}

// resolvedCall is one call of Resolved.
type resolvedCall struct {
	acct    kernel.AccountID
	stack   kernel.ULID
	run     kernel.ULID
	modules []runsapi.ResolvedModule
}

var errNoTx = errors.New("no transaction")

func (h *heardModules) Resolved(ctx context.Context, acct kernel.AccountID, stack, run kernel.ULID, modules []runsapi.ResolvedModule) error {
	if !tx.In(ctx) {
		return errNoTx
	}
	h.resolved = append(h.resolved, resolvedCall{acct, stack, run, modules})
	return h.err
}

func (h *heardModules) Ended(ctx context.Context, _ kernel.AccountID, _, run kernel.ULID, finished bool) error {
	if !tx.In(ctx) {
		return errNoTx
	}
	h.ended = append(h.ended, endedCall{run, finished})
	return h.err
}

func bindModules(h *heardModules) func(*Domain) {
	return func(d *Domain) { d.BindModules(h) }
}

// TestAccAReportCarriesModulesOnlyWhenInitializationSucceeded checks which
// reports may carry the registry modules an initialization resolved, and
// that a stack's run's are recorded in the report's transaction, an empty
// list too, while a report without a list and a module's run record none.
func TestAccAReportCarriesModulesOnlyWhenInitializationSucceeded(t *testing.T) {
	w := newTestRuns(t)
	vpc := []workersapi.ResolvedModule{{Source: "registry.example/acme/vpc/aws", Version: "1.0.0"}}
	succeeded := func(s workersapi.Step, modules []workersapi.ResolvedModule) workersapi.Report {
		return workersapi.Report{
			StateVersion: s.StateVersion, State: kernel.RunStateInitializing, Event: workersapi.ReportSucceeded,
			Modules: modules,
		}
	}

	t.Run("no other report", func(t *testing.T) {
		run, _, s := w.initializing(t)
		failed := succeeded(s, vpc)
		failed.Event = workersapi.ReportFailed
		if _, err := w.report(t, run, failed); !errors.Is(err, workersapi.ErrModulesRefused) {
			t.Errorf("a failed initialization's report with modules = %v, want ErrModulesRefused", err)
		}
		s = w.mustReport(t, run, succeeded(s, nil))
		if _, err := w.report(t, run, workersapi.Report{
			StateVersion: s.StateVersion, State: kernel.RunStatePlanning, Event: workersapi.ReportSucceeded,
			Delta: &kernel.PlanDelta{}, Modules: []workersapi.ResolvedModule{},
		}); !errors.Is(err, workersapi.ErrModulesRefused) {
			t.Errorf("a planning report with modules = %v, want ErrModulesRefused", err)
		}
	})

	t.Run("a module's run records none", func(t *testing.T) {
		heard := &heardModules{}
		w.domain.BindModules(heard)
		run, _, s := w.initializing(t)
		w.mustReport(t, run, succeeded(s, vpc))
		if len(heard.resolved) != 0 {
			t.Errorf("a module's run recorded %+v", heard.resolved)
		}
	})

	t.Run("a proposed run records none", func(t *testing.T) {
		heard := &heardModules{}
		run, _, s := w.stackRunInitializing(t, kernel.RunTypeProposed, bindModules(heard))
		w.mustReport(t, run, succeeded(s, vpc))
		if len(heard.resolved) != 0 {
			t.Errorf("a proposed run recorded %+v", heard.resolved)
		}
	})

	for name, c := range map[string]struct {
		modules []workersapi.ResolvedModule
		want    []runsapi.ResolvedModule
	}{
		"with entries":    {vpc, []runsapi.ResolvedModule{{Source: "registry.example/acme/vpc/aws", Version: "1.0.0"}}},
		"without entries": {[]workersapi.ResolvedModule{}, []runsapi.ResolvedModule{}},
	} {
		t.Run(name, func(t *testing.T) {
			heard := &heardModules{}
			run, stack, s := w.stackInitializing(t, bindModules(heard))
			w.mustReport(t, run, succeeded(s, c.modules))
			if len(heard.resolved) != 1 {
				t.Fatalf("heard %+v, want one call", heard.resolved)
			}
			got := heard.resolved[0]
			if got.acct != w.acct || got.stack != stack || got.run != run || !slices.Equal(got.modules, c.want) {
				t.Errorf("heard %+v, want run %s of stack %s with %+v", got, run, stack, c.want)
			}
		})
	}

	t.Run("the run's end is told", func(t *testing.T) {
		heard := &heardModules{}
		run, _, s := w.stackInitializing(t, bindModules(heard))
		s = w.mustReport(t, run, succeeded(s, vpc))
		w.mustReport(t, run, workersapi.Report{
			StateVersion: s.StateVersion, State: kernel.RunStatePlanning, Event: workersapi.ReportFailed,
		})
		if !slices.Equal(heard.ended, []endedCall{{run, false}}) {
			t.Errorf("heard the ends %+v, want run %s, not finished", heard.ended, run)
		}
	})

	t.Run("no list", func(t *testing.T) {
		heard := &heardModules{}
		run, _, s := w.stackInitializing(t, bindModules(heard))
		w.mustReport(t, run, succeeded(s, nil))
		if len(heard.resolved) != 0 {
			t.Errorf("a report without a list recorded %+v", heard.resolved)
		}
	})

	t.Run("a record that fails keeps the run where it was", func(t *testing.T) {
		heard := &heardModules{err: errNoObject}
		run, _, s := w.stackInitializing(t, bindModules(heard))
		if _, err := w.report(t, run, succeeded(s, vpc)); !errors.Is(err, errNoObject) {
			t.Fatalf("the report = %v, want the record's failure", err)
		}
		heard.err = nil
		if s = w.mustReport(t, run, succeeded(s, vpc)); s.State != kernel.RunStatePlanning {
			t.Errorf("the report sent again answered %+v, want PLANNING", s)
		}
	})
}
