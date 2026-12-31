package feedback

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// memoryTx begins transactions that write nothing.
type memoryTx struct{ pgx.Tx }

func (memoryTx) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return memoryTx{}, nil }
func (memoryTx) Commit(context.Context) error                           { return nil }
func (memoryTx) Rollback(context.Context) error                         { return nil }

// QueryRow answers an enqueue as one that adds no job.
func (memoryTx) QueryRow(context.Context, string, ...any) pgx.Row { return noRow{} }

type noRow struct{}

func (noRow) Scan(...any) error { return pgx.ErrNoRows }

// noRunWorld is a stack and a module whose no-run checks are committed.
// fail names the call that fails with cause, as "Get 2" for the second
// Get.
type noRunWorld struct {
	*checkTargetFacts
	mod     registryapi.Module
	src     registryapi.ModuleSource
	missing bool
	fail    string
	cause   error
	calls   map[string]int
	bound   []CheckBinding
	names   []string
}

func (w *noRunWorld) step(name string) error {
	w.calls[name]++
	if fmt.Sprintf("%s %d", name, w.calls[name]) == w.fail {
		return w.cause
	}
	return nil
}

// noRunModules is the registry that holds the module of a noRunWorld.
type noRunModules struct {
	registryapi.Modules
	w *noRunWorld
}

func (m noRunModules) Get(context.Context, kernel.AccountID, kernel.ULID) (registryapi.Module, error) {
	return m.w.mod, m.w.step("Get")
}

func (m noRunModules) Source(context.Context, kernel.AccountID, kernel.ULID) (registryapi.ModuleSource, error) {
	return m.w.src, m.w.step("Source")
}

func (w *noRunWorld) Hold(context.Context, kernel.AccountID, kernel.ULID) error {
	return w.step("Hold")
}

func (w *noRunWorld) Settings(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Settings, error) {
	return w.stack, w.step("Settings")
}

func (w *noRunWorld) Binding(context.Context, kernel.AccountID, string, *kernel.ULID) (port.Integration, bool, error) {
	return port.Integration{ID: w.binding, Provider: "GITHUB_ENTERPRISE", Checks: w.policy}, !w.missing, w.step("Binding")
}

func (w *noRunWorld) CheckHost(port.Settings) (string, error) {
	return "https://github.example/api/v3/app/1", w.step("CheckHost")
}

func (w *noRunWorld) ResolveCheckRepository(_ context.Context, b CheckBinding) (CheckBinding, error) {
	return b, w.step("Resolve")
}

func (w *noRunWorld) HoldCheckIntegration(context.Context, kernel.AccountID, kernel.ULID) (bool, error) {
	return true, w.step("HoldIntegration")
}

func (w *noRunWorld) CheckBinding(context.Context, kernel.AccountID, string) (CheckBinding, error) {
	if err := w.step("CheckBinding"); err != nil {
		return CheckBinding{}, err
	}
	return CheckBinding{}, ErrNoCheck
}

func (w *noRunWorld) BindCheck(_ context.Context, b CheckBinding) (CheckBinding, error) {
	if err := w.step("Bind"); err != nil {
		return b, err
	}
	w.bound = append(w.bound, b)
	return b, nil
}

// RequestCheck answers each request as one already made, so none is
// enqueued.
func (w *noRunWorld) RequestCheck(_ context.Context, r CheckRequest) (bool, error) {
	w.names = append(w.names, r.Name)
	return w.fail == "Reserve 1", w.step("Request")
}

func (w *noRunWorld) ReserveCheck(context.Context, CheckResource) error { return w.step("Reserve") }

func newNoRunWorld(t *testing.T) (*Service, *noRunWorld) {
	t.Helper()
	_, base, _ := checkTargetWorld(t)
	w := &noRunWorld{checkTargetFacts: base, calls: map[string]int{}, cause: errors.New("dependency unavailable")}
	w.mod = registryapi.Module{ID: kernel.NewULID(), Slug: "vpc"}
	w.src = registryapi.ModuleSource{Provider: "GITHUB_ENTERPRISE", Namespace: "acme", Repository: "terraform-aws-vpc"}
	s := New(queue.New(nil), nil).WithChecks(CheckDeps{
		Store: w, Facts: w, Histories: w, Stacks: w, Modules: noRunModules{w: w}, Integrations: w,
		Providers: map[string]CheckProviders{"GITHUB_ENTERPRISE": w},
	})
	return s, w
}

// refusal is a refused push of w's module.
func (w *noRunWorld) refusal() port.ModulePushFeedback {
	return port.ModulePushFeedback{
		Account: w.stack.Account, Delivery: kernel.NewULID(), Integration: w.binding, Module: w.mod.ID,
		Commit: strings.Repeat("a", 40), Reason: "banana is no version",
	}
}

// inTx runs report in a transaction.
func inTx(t *testing.T, report func(context.Context) error) error {
	t.Helper()
	return tx.Do(t.Context(), memoryTx{}, tx.Options{}, report)
}

// TestUnitRefusedModulePushCheck checks that a refused push binds one
// failed check to the module and the commit, named for the module even
// where the integration reports aggregates alone.
func TestUnitRefusedModulePushCheck(t *testing.T) {
	s, w := newNoRunWorld(t)
	w.policy.Mode = "AGGREGATED"
	in := w.refusal()
	if err := inTx(t, func(ctx context.Context) error { return s.ReportModulePush(ctx, in) }); err != nil {
		t.Fatal(err)
	}
	if len(w.bound) != 1 || len(w.names) != 1 {
		t.Fatalf("bound %+v as %v, want one check", w.bound, w.names)
	}
	b := w.bound[0]
	if !b.Module || b.Stack != in.Module || b.Commit != in.Commit || b.Push == nil || !b.Push.Failed || b.Push.Reason != in.Reason || !strings.Contains(w.names[0], "vpc") {
		t.Errorf("bound %+v as %s", b, w.names[0])
	}
}

// TestUnitRefusedModulePushCheckRefusals checks that a refusal reported
// outside a transaction or without what names its commit fails, and that
// a module that reports to no integration reports nothing.
func TestUnitRefusedModulePushCheckRefusals(t *testing.T) {
	s, w := newNoRunWorld(t)
	if err := s.ReportModulePush(t.Context(), w.refusal()); !errors.Is(err, queue.ErrNoTransaction) {
		t.Errorf("a report outside a transaction = %v", err)
	}
	for name, tc := range map[string]struct {
		change func(s *Service, w *noRunWorld, in *port.ModulePushFeedback)
		want   error
	}{
		"no reason": {func(_ *Service, _ *noRunWorld, in *port.ModulePushFeedback) { in.Reason = "" }, ErrCheckReport},
		"no commit": {func(_ *Service, _ *noRunWorld, in *port.ModulePushFeedback) { in.Commit = "main" }, ErrCheckReport},
		"another integration": {func(_ *Service, _ *noRunWorld, in *port.ModulePushFeedback) {
			in.Integration = kernel.NewULID()
		}, ErrCheckReport},
		"no registry": {func(s *Service, _ *noRunWorld, _ *port.ModulePushFeedback) { s.checks.Modules = nil }, nil},
		"the module is gone": {func(_ *Service, w *noRunWorld, _ *port.ModulePushFeedback) {
			w.fail, w.cause = "Get 1", registryapi.ErrNotFound
		}, nil},
		"its source is gone": {func(_ *Service, w *noRunWorld, _ *port.ModulePushFeedback) {
			w.fail, w.cause = "Source 1", registryapi.ErrNotFound
		}, nil},
		"it is detached": {func(_ *Service, w *noRunWorld, _ *port.ModulePushFeedback) { w.src.Detached = true }, nil},
		"it is raw Git":  {func(_ *Service, w *noRunWorld, _ *port.ModulePushFeedback) { w.src.Provider = "GIT" }, nil},
		"no integration": {func(_ *Service, w *noRunWorld, _ *port.ModulePushFeedback) { w.missing = true }, nil},
		"it goes while queued": {func(_ *Service, w *noRunWorld, _ *port.ModulePushFeedback) {
			w.fail, w.cause = "Get 2", registryapi.ErrNotFound
		}, nil},
		"it goes before binding": {func(_ *Service, w *noRunWorld, _ *port.ModulePushFeedback) {
			w.fail, w.cause = "Get 3", registryapi.ErrNotFound
		}, nil},
		"the integration goes": {func(_ *Service, w *noRunWorld, _ *port.ModulePushFeedback) { w.fail, w.cause = "Bind 1", ErrNoCheck }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s, w := newNoRunWorld(t)
			in := w.refusal()
			tc.change(s, w, &in)
			err := inTx(t, func(ctx context.Context) error { return s.ReportModulePush(ctx, in) })
			if !errors.Is(err, tc.want) || len(w.bound) != 0 {
				t.Errorf("ReportModulePush = %v, bound %+v; want %v and none", err, w.bound, tc.want)
			}
		})
	}
}

// TestUnitNoRunCheckFailures checks that a refused module push, a stack's
// push decision and a capped run each fail with whichever read or write
// fails, so the transaction that commits their cause retries.
func TestUnitNoRunCheckFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		steps  []string
		report func(ctx context.Context, s *Service, w *noRunWorld) error
	}{
		"module": {
			[]string{
				"Get 1", "Source 1", "Binding 1", "Resolve 1", "HoldIntegration 1", "Get 2", "CheckBinding 1", "Get 3", "Source 2", "Binding 2",
				"Bind 1", "Request 1", "Reserve 1",
			},
			func(ctx context.Context, s *Service, w *noRunWorld) error {
				return s.ReportModulePush(ctx, w.refusal())
			},
		},
		"stack": {
			[]string{
				"Settings 1", "Binding 1", "Resolve 1", "Settings 2", "Binding 2", "HoldIntegration 1", "Hold 1", "CheckBinding 1", "Settings 3",
				"Binding 3", "Resolve 2", "Bind 1", "Request 1", "Reserve 1",
			},
			func(ctx context.Context, s *Service, w *noRunWorld) error {
				return s.ReportPush(ctx, port.PushFeedback{
					Account: w.stack.Account, Stack: w.stack.ID, Delivery: kernel.NewULID(), Integration: w.binding,
					Commit: strings.Repeat("a", 40), Type: kernel.RunTypeProposed, Failed: true,
				})
			},
		},
		"capped run": {
			[]string{"Settings 1", "HoldIntegration 1", "Bind 1"},
			func(ctx context.Context, s *Service, w *noRunWorld) error {
				return s.Capped(ctx, w.stack.Account, w.binding, w.stack.ID, strings.Repeat("a", 40), kernel.RunTypeProposed, 3)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, w := newNoRunWorld(t)
			if err := inTx(t, func(ctx context.Context) error { return tc.report(ctx, s, w) }); err != nil || len(w.bound) != 1 {
				t.Fatalf("the report = %v, bound %+v; want one check", err, w.bound)
			}
			for _, step := range tc.steps {
				s, w := newNoRunWorld(t)
				w.fail = step
				if err := inTx(t, func(ctx context.Context) error { return tc.report(ctx, s, w) }); !errors.Is(err, w.cause) {
					t.Errorf("the report with %s failing = %v, want its error", step, err)
				}
			}
		})
	}
}

// TestUnitModuleCheckSourceMoved checks that a module whose source moves
// between a check's selection and its binding binds nothing and is
// selected again, and that a host its provider does not build names no
// provider input.
func TestUnitModuleCheckSourceMoved(t *testing.T) {
	s, w := newNoRunWorld(t)
	b, err := s.selectCheck(t.Context(), w.stack.Account, runsapi.CheckRun{Module: w.mod.ID, Type: kernel.RunTypeTesting, CommitSHA: strings.Repeat("a", 40)})
	if err != nil {
		t.Fatal(err)
	}
	w.src.Repository = "renamed"
	if _, err := s.refreshCheckSource(t.Context(), b); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("a renamed repository = %v, want a fresh selection", err)
	}
	s, w = newNoRunWorld(t)
	w.fail = "CheckHost 1"
	if err := inTx(t, func(ctx context.Context) error { return s.ReportModulePush(ctx, w.refusal()) }); !errors.Is(err, ErrCheckReport) || !errors.Is(err, w.cause) {
		t.Errorf("a host the provider does not build = %v, want its cause", err)
	}
}

// commitModules answers the modules of a repository and their test runs.
type commitModules struct {
	registryapi.Modules
	tests             []registryapi.CommitTest
	readErr, testsErr error
}

func (m commitModules) ByRepository(context.Context, kernel.AccountID, kernel.ULID, []string, string, string) ([]registryapi.Module, error) {
	return []registryapi.Module{{ID: kernel.NewULID(), Slug: "vpc"}}, m.readErr
}

func (m commitModules) CommitTests(context.Context, kernel.AccountID, []kernel.ULID, string) ([]registryapi.CommitTest, error) {
	return m.tests, m.testsErr
}

// TestUnitModulesAggregateReads checks that the modules aggregate fails
// when a module, its test runs or a run's facts are unread, and leaves
// out a run that no longer exists.
func TestUnitModulesAggregateReads(t *testing.T) {
	tests := []registryapi.CommitTest{{Name: "default", Run: kernel.NewULID()}}
	for name, tc := range map[string]struct {
		modules commitModules
		runErr  error
		want    error
	}{
		"the modules are unread":   {commitModules{readErr: ErrCheckReport}, nil, ErrCheckReport},
		"the test runs are unread": {commitModules{testsErr: ErrCheckReport}, nil, ErrCheckReport},
		"a run is unread":          {commitModules{tests: tests}, ErrCheckReport, ErrCheckReport},
		"a run is gone":            {commitModules{tests: tests}, runsapi.ErrCheckRunNotFound, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := newAggregateWorld(t)
			s.checks.Modules, f.runError = tc.modules, tc.runErr
			if _, _, _, found, err := s.aggregateReport(t.Context(), f.kept, "infraweave/modules"); !errors.Is(err, tc.want) || found {
				t.Errorf("the aggregate = %v, found %t; want %v and no report", err, found, tc.want)
			}
		})
	}
}
