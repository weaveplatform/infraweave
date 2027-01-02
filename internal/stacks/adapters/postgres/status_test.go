package postgres_test

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	stackshttp "github.com/weaveplatform/infraweave/internal/stacks/adapters/http"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// status is the runs domain's answer of the run blocking each stack,
// each stack's outputs, the run that found each drifted and the stacks that
// need an approval, failing with err, or with driftErr or waitErr for one
// of the last two alone.
type status struct {
	blockers map[kernel.ULID]stacksapi.Blocker
	outputs  map[kernel.ULID][]stacksapi.Output
	drifted  map[kernel.ULID]kernel.ULID
	err      error
	driftErr error
	waiting  map[kernel.ULID]bool
	waitErr  error
	records  map[kernel.ULID]stacksapi.RunRecord
	recErr   error
}

func (status) RunStack(context.Context, kernel.AccountID, kernel.ULID) (kernel.ULID, error) {
	return kernel.ULID{}, stacksapi.ErrNotFound
}

func (s status) Blockers(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.Blocker, error) {
	return s.blockers, s.err
}

func (s status) Drifted(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]kernel.ULID, error) {
	return s.drifted, errors.Join(s.err, s.driftErr)
}

func (s status) NeedApproval(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]bool, error) {
	return s.waiting, errors.Join(s.err, s.waitErr)
}

func (s status) RunRecords(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.RunRecord, error) {
	return s.records, errors.Join(s.err, s.recErr)
}

func (s status) Outputs(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]stacksapi.Output, error) {
	return s.outputs, s.err
}

// TestAccHandlersStatus checks that a stack's view shows its state and
// blocked from the projection, NONE and unblocked with no run, its
// blocker from the bound status, none before one is bound, the blocker's
// delta while the runs domain answers one, its outputs with no value for
// a sensitive one, isDrifted and driftDetectedBy only while the runs
// domain names the run that found it drifted, needsApproval while the runs
// domain says so, and that it fails when the runs domain does.
func TestAccHandlersStatus(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	s := stackshttp.New(f.svc, f.graph, f.authz, f.spaces, f.catalog)
	handed := s
	admin := kernel.WithPrincipal(ctx, f.admin)
	infra, err := f.svc.Create(ctx, f.admin, "", false, "", input("Infra"))
	if err != nil {
		t.Fatal(err)
	}
	read := func() (api.Stack, error) {
		got, err := handed.Stack(admin, api.StackRequestObject{StackId: "infra"})
		if err != nil {
			return api.Stack{}, err
		}
		return got.(api.Stack200JSONResponse).Body, nil
	}
	v, err := read()
	if err != nil || v.State != api.StackStateNONE || !v.StateIsTerminal || v.Blocked ||
		v.Blocker != nil || v.IsDrifted || v.DriftDetectedBy != nil {
		t.Errorf("a stack with no run: %s, terminal %v, blocked %v, blocker %v, %v",
			v.State, v.StateIsTerminal, v.Blocked, v.Blocker, err)
	}

	run := kernel.NewULID()
	if err := f.svc.SetRunState(
		ctx, f.acct, infra.ID, kernel.StackState(kernel.RunStateApplying), true,
	); err != nil {
		t.Fatal(err)
	}
	s.SetStackStatus(status{blockers: map[kernel.ULID]stacksapi.Blocker{infra.ID: {Run: run}}})
	v, err = read()
	if err != nil || v.State != api.StackStateAPPLYING || v.StateIsTerminal || !v.Blocked ||
		v.Blocker == nil || v.Blocker.Id != run.String() || v.Delta != nil {
		t.Errorf("a stack an applying run blocks: %s, terminal %v, blocked %v, blocker %v, "+
			"delta %v, %v", v.State, v.StateIsTerminal, v.Blocked, v.Blocker, v.Delta, err)
	}

	s.SetStackStatus(status{blockers: map[kernel.ULID]stacksapi.Blocker{infra.ID: {
		Run: run, Delta: &kernel.PlanDelta{
			Add: 3, Change: 1, Delete: 2, Import: 1, Move: 1, Forget: 1, Resources: math.MaxInt64,
			Outputs: true,
		},
	}}})
	v, err = read()
	want := api.Delta{
		AddCount: 3, ChangeCount: 1, DeleteCount: 2, ImportCount: 1, MoveCount: 1, ForgetCount: 1,
		Resources: math.MaxInt32,
	}
	if err != nil || v.Delta == nil || *v.Delta != want {
		t.Errorf("the delta of a stack an unconfirmed run blocks = %+v, %v", v.Delta, err)
	}

	s.SetStackStatus(status{outputs: map[kernel.ULID][]stacksapi.Output{infra.ID: {
		{Name: "name", Description: "The server's name", Value: []byte(`"web"`)},
		{Name: "password", Sensitive: true, Value: []byte(`"hunter2"`)},
	}}})
	v, err = read()
	if err != nil || len(v.Outputs) != 2 ||
		v.Outputs[0].Id != "name" || v.Outputs[0].Sensitive ||
		v.Outputs[0].Description == nil || *v.Outputs[0].Description != "The server's name" ||
		v.Outputs[0].Value == nil || *v.Outputs[0].Value != `"web"` ||
		v.Outputs[1].Id != "password" || !v.Outputs[1].Sensitive ||
		v.Outputs[1].Description != nil || v.Outputs[1].Value != nil {
		t.Errorf("a stack's outputs = %+v, %v", v.Outputs, err)
	}

	s.SetStackStatus(status{drifted: map[kernel.ULID]kernel.ULID{infra.ID: run}})
	v, err = read()
	if err != nil || !v.IsDrifted || v.DriftDetectedBy == nil ||
		*v.DriftDetectedBy != run.String() {
		t.Errorf("a drifted stack: isDrifted %v, driftDetectedBy %v, %v", v.IsDrifted,
			v.DriftDetectedBy, err)
	}
	s.SetStackStatus(status{drifted: map[kernel.ULID]kernel.ULID{kernel.NewULID(): run}})
	v, err = read()
	if err != nil || v.IsDrifted || v.DriftDetectedBy != nil {
		t.Errorf("a stack beside a drifted one: isDrifted %v, driftDetectedBy %v, %v",
			v.IsDrifted, v.DriftDetectedBy, err)
	}

	if v.NeedsApproval {
		t.Error("a stack no run of which waits for an approval needs one")
	}
	s.SetStackStatus(status{waiting: map[kernel.ULID]bool{infra.ID: true}})
	if v, err = read(); err != nil || !v.NeedsApproval {
		t.Errorf("a stack whose run waits for an approval: needsApproval %v, %v", v.NeedsApproval, err)
	}

	if v.Ulid != infra.ID.String() || v.StateSetAt != nil || v.StateSetBy != nil || v.LastApplyAt != nil ||
		v.DestroyedByRun != nil || v.FailedDestroyRun != nil {
		t.Errorf("a stack no run changed the state of: %+v", v)
	}
	at, applied, destroy := time.Unix(1_800_000_003, 0), time.Unix(1_800_000_000, 0), kernel.NewULID()
	s.SetStackStatus(status{records: map[kernel.ULID]stacksapi.RunRecord{infra.ID: {
		StateSetAt: &at, StateSetBy: &run, LastApplyAt: &applied, FailedDestroy: &run, Destroyed: &destroy,
	}}})
	if v, err = read(); err != nil || *v.StateSetAt != 1_800_000_003 || *v.StateSetBy != run.String() ||
		*v.LastApplyAt != 1_800_000_000 || v.FailedDestroyRun.Id != run.String() || v.DestroyedByRun != nil {
		t.Errorf("an enabled stack its runs changed: %+v, %v", v, err)
	}
	if _, err := f.svc.SetDisabled(ctx, f.admin, "infra", true); err != nil {
		t.Fatal(err)
	}
	if v, err = read(); err != nil || v.DestroyedByRun == nil || v.DestroyedByRun.Id != destroy.String() {
		t.Errorf("a destroyed stack: destroyedByRun %+v, %v", v.DestroyedByRun, err)
	}

	down := errors.New("runs down")
	s.SetStackStatus(status{recErr: down})
	if _, err := read(); !errors.Is(err, down) {
		t.Errorf("a view whose run records fail = %v", err)
	}
	s.SetStackStatus(status{waitErr: down})
	if _, err := read(); !errors.Is(err, down) {
		t.Errorf("a view whose approvals fail = %v", err)
	}
	s.SetStackStatus(status{driftErr: down})
	if _, err := read(); !errors.Is(err, down) {
		t.Errorf("a view whose drift fails = %v", err)
	}
	s.SetStackStatus(status{err: down})
	if _, err := read(); !errors.Is(err, down) {
		t.Errorf("a view whose blocker fails = %v", err)
	}
}

// rollbacks is the state domain's answer of which stacks are rolled
// back, failing with err.
type rollbacks struct {
	back map[kernel.ULID]bool
	err  error
}

func (r rollbacks) RolledBack(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]bool, error) {
	return r.back, r.err
}

// TestAccHandlersStateRollback checks that a stack's view, alone and in
// a list, answers isStateRollback from the bound reader, false before
// one is bound and for a stack it leaves out, and that it fails when the
// state domain does.
//
// ref: decision 0010 § "Rollback, searches and retention"
func TestAccHandlersStateRollback(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	s := stackshttp.New(f.svc, f.graph, f.authz, f.spaces, f.catalog)
	handed := s
	admin := kernel.WithPrincipal(ctx, f.admin)
	infra, err := f.svc.Create(ctx, f.admin, "", false, "", input("Infra"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(ctx, f.admin, "", false, "", input("Web")); err != nil {
		t.Fatal(err)
	}
	read := func() (api.Stack, error) {
		got, err := handed.Stack(admin, api.StackRequestObject{StackId: "infra"})
		if err != nil {
			return api.Stack{}, err
		}
		return got.(api.Stack200JSONResponse).Body, nil
	}
	if v, err := read(); err != nil || v.IsStateRollback {
		t.Errorf("a stack with no reader bound: isStateRollback %v, %v", v.IsStateRollback, err)
	}
	s.BindStateRollbacks(rollbacks{back: map[kernel.ULID]bool{infra.ID: true}})
	if v, err := read(); err != nil || !v.IsStateRollback {
		t.Errorf("a rolled-back stack: isStateRollback %v, %v", v.IsStateRollback, err)
	}
	res, err := handed.Stacks(admin, api.StacksRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, v := range res.(api.Stacks200JSONResponse).Body.Items {
		got[v.Id] = v.IsStateRollback
	}
	if len(got) != 2 || !got["infra"] || got["web"] {
		t.Errorf("a list's isStateRollback = %v", got)
	}
	down := errors.New("state down")
	s.BindStateRollbacks(rollbacks{err: down})
	if _, err := read(); !errors.Is(err, down) {
		t.Errorf("a view whose rollback read fails = %v", err)
	}
}
