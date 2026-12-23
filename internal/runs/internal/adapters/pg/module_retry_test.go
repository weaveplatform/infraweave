package pg_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// testRuns is a registry of one module, terraform-aws-vpc, whose runs in
// versions test a version, and which records or refuses each retry.
type testRuns struct {
	runsapi.ModuleOwners
	module   runsapi.Module
	versions map[kernel.ULID]kernel.ULID
	readErr  error
	refusal  error
	retried  [][2]kernel.ULID
}

func (r *testRuns) BySlug(_ context.Context, _ kernel.AccountID, slug string) (runsapi.ModuleRef, error) {
	if slug != r.module.Slug {
		return runsapi.ModuleRef{}, runsapi.ErrNoModule
	}
	return runsapi.ModuleRef{ID: r.module.ID, Space: r.module.Space}, nil
}

func (r *testRuns) VersionsOf(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]kernel.ULID, error) {
	return r.versions, r.readErr
}

func (r *testRuns) Retried(_ context.Context, _ kernel.AccountID, from, to kernel.ULID) error {
	if r.refusal != nil {
		return r.refusal
	}
	r.retried = append(r.retried, [2]kernel.ULID{from, to})
	return nil
}

// TestAccModuleTestRetry checks that a module's test run that tests no
// version is retried as a new run of its title, commit, settings and
// environment, which the registry puts in its place, and that a version's,
// a run the registry does not take and a disabled module's leave no run.
//
// ref: Spacelift as observed, 2026-12-19
func TestAccModuleTestRetry(t *testing.T) {
	w := newWorld(t)
	a := w.access()
	a.held = holding(accessapi.ActionRunRetry)
	reg := &testRuns{module: vpcModule(w, w.stacks.settings[w.stack].Space, nil), versions: map[kernel.ULID]kernel.ULID{}}
	c, views := w.controllerAndViews(a)
	c.BindModuleOwners(reg)
	views.BindVersionRuns(reg)

	in := w.moduleRequest(reg.module, kernel.RunTypeTesting)
	in.Title, in.ExpectFailure = "plain", new(true)
	in.RuntimeConfig = []byte(`{"yaml":"before_plan: []"}`)
	var failed lifecycle.Run
	if err := w.in(t, func(ctx context.Context) error {
		var err error
		failed, _, err = w.lc.Create(ctx, lifecycle.NewRun{
			Account: w.acct, Type: in.Type, Module: in.Module, Title: in.Title, ExpectFailure: in.ExpectFailure,
			Commit: stacksapi.Commit(in.Commit), RuntimeConfig: in.RuntimeConfig, ConfigElements: in.ConfigElements,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	failed = w.canceled(t, failed)
	retry := func() (read.View, error) {
		return c.Retry(t.Context(), w.alice(), reg.module.Slug, failed.ID.String())
	}
	if _, err := retry(); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("Retry with no registry bound = %v", err)
	}
	c.BindTestRetries(reg)
	v, err := retry()
	if err != nil {
		t.Fatalf("Retry = %v", err)
	}
	got := v.Run
	if got.ID == failed.ID || got.Type != kernel.RunTypeTesting || got.State != kernel.RunStateQueued || got.Title != "plain" ||
		got.Commit.Hash != failed.Commit.Hash || got.Commit.Branch != failed.Commit.Branch || got.Module == nil ||
		got.ExpectFailure == nil || !*got.ExpectFailure || note(v) != "retry of "+failed.ID.String() {
		t.Errorf("Retry = %+v", got)
	}
	env, err := w.store.ConfigElements(t.Context(), got)
	if err != nil || len(env) != 1 || env[0].Name != "REGION" || string(env[0].Value) != "eu-west-1" {
		t.Errorf("the retry's environment = %+v, %v", env, err)
	}
	if want := [][2]kernel.ULID{{failed.ID, got.ID}}; !slices.Equal(reg.retried, want) {
		t.Errorf("the registry heard %v, want %v", reg.retried, want)
	}

	before := w.countRuns(t)
	for name, tc := range map[string]struct {
		set   func()
		needs string
	}{
		"a version's run":   {func() { reg.versions[failed.ID] = kernel.NewULID() }, read.NeedsRetryVersion},
		"a disabled module": {func() { reg.refusal = runsapi.ErrModuleDisabled }, "a retry needs a module that is not disabled"},
		"a run of no change": {
			func() { reg.refusal = runsapi.ErrNotProposedTest }, "a retry needs a test run of a proposed change",
		},
	} {
		reg.versions, reg.refusal = map[kernel.ULID]kernel.ULID{}, nil
		tc.set()
		_, err := retry()
		refusedFor(t, "Retry of "+name, err, tc.needs)
	}
	for name, set := range map[string]func(){
		"the version read": func() { reg.readErr = errInjected },
		"the record":       func() { reg.refusal = errInjected },
	} {
		reg.versions, reg.refusal, reg.readErr = map[kernel.ULID]kernel.ULID{}, nil, nil
		set()
		if _, err := retry(); !errors.Is(err, errInjected) {
			t.Errorf("Retry failing %s = %v", name, err)
		}
	}
	if after := w.countRuns(t); after != before {
		t.Errorf("the refused retries left %d runs", after-before)
	}
}

// countRuns counts the account's runs.
func (w *world) countRuns(t *testing.T) int {
	t.Helper()
	var n int
	if err := w.db.QueryRow(t.Context(), `SELECT count(*) FROM runs WHERE account_id = $1`, w.acct).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
