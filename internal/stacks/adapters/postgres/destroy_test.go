package postgres_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	stackshttp "github.com/weaveplatform/infraweave/internal/stacks/adapters/http"
	"github.com/weaveplatform/infraweave/internal/stacks/adapters/postgres"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
)

// destroyer is a StackDestroyer that records the stacks it is asked to
// destroy and fails with err.
type destroyer struct {
	asked  []kernel.ULID
	logins []string
	err    error
}

func (d *destroyer) Destroy(_ context.Context, p kernel.Principal, id kernel.ULID) error {
	if d.err != nil {
		return d.err
	}
	d.asked = append(d.asked, id)
	d.logins = append(d.logins, p.Login)
	return nil
}

// TestAccServiceDeleteStack checks the delete another domain decides on:
// with destroy, the stack's destroy run is asked for as the deleter names
// it and the stack stays, deleting, which a second such delete leaves as
// it is and one without destroy refuses with ErrDeleting; without
// destroy, the stack and each guard's rows go at once. A protected stack
// and a missing one are refused.
func TestAccServiceDeleteStack(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	d := &destroyer{}
	f.svc.BindDestroyer(d)
	g := &guard{}
	f.svc.Guard(g)
	infra, err := f.svc.Create(ctx, f.admin, "", false, "", input("Infra"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteStack(ctx, f.acct, infra.ID, true, "schedule/one"); err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.Stack(ctx, f.acct, "infra"); err != nil || !got.Deleting ||
		!slices.Equal(d.logins, []string{"schedule/one"}) {
		t.Errorf("a destroying delete: %+v, %v, logins %v", got.Deleting, err, d.logins)
	}
	if err := f.svc.DeleteStack(ctx, f.acct, infra.ID, true, "schedule/two"); err != nil || len(d.asked) != 1 {
		t.Errorf("a second destroying delete = %v, asked %v", err, d.asked)
	}
	if err := f.svc.DeleteStack(ctx, f.acct, infra.ID, false, "schedule/three"); !errors.Is(err, stacksapi.ErrDeleting) {
		t.Errorf("a delete of a deleting stack = %v", err)
	}

	web, err := f.svc.Create(ctx, f.admin, "", false, "", input("Web"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteStack(ctx, f.acct, web.ID, false, "schedule/four"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Stack(ctx, f.acct, "web"); !errors.Is(err, stacksapi.ErrNotFound) ||
		len(g.deleted) != 1 || g.deleted[0].ID != web.ID {
		t.Errorf("a deleted stack reads %v; guards asked %v", err, g.deleted)
	}

	in := input("Kept")
	in.ProtectFromDeletion = new(true)
	kept, err := f.svc.Create(ctx, f.admin, "", false, "", in)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := errors.AsType[*kernel.Invalid](f.svc.DeleteStack(ctx, f.acct, kept.ID, false, "schedule/five")); !ok {
		t.Error("a protected stack is deleted")
	}
	if err := f.svc.DeleteStack(ctx, f.acct, kernel.NewULID(), false, "schedule/six"); !errors.Is(err, stacksapi.ErrNotFound) {
		t.Errorf("a missing stack's delete = %v", err)
	}
}

// TestAccServiceDestroy checks a delete with destroy: refused while no
// destroyer is bound and when the destroyer refuses, leaving the stack as
// it was; otherwise the stack stays, deleting, at its version, and
// answers as it is to another such delete without a second run, while a
// delete without destroy is refused with ErrDeleting. Destroyed keeps a
// stack whose run did not finish, no longer deleting, deletes one whose
// run finished, with each guard's rows, and disables a stack that is not
// deleting when its run finished, as a write does, once. A protected
// stack refuses both forms.
func TestAccServiceDestroy(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	st, err := f.svc.Create(ctx, f.admin, "", false, "", input("Infra"))
	if err != nil {
		t.Fatal(err)
	}
	deleting := func(want bool) {
		t.Helper()
		got, err := f.svc.Stack(ctx, f.acct, "infra")
		if err != nil || got.Deleting != want || got.Version != st.Version {
			t.Errorf("the stack reads %v at version %d, %v; want deleting %v at %d",
				got.Deleting, got.Version, err, want, st.Version)
		}
	}

	_, err = f.svc.Delete(ctx, f.admin, "infra", kernel.Expect{}, true)
	if u, ok := errors.AsType[*stacksapi.Undestroyable](err); !ok ||
		u.Detail != "This server creates no destroy runs." {
		t.Errorf("a destroy with no destroyer bound = %v", err)
	}
	d := &destroyer{err: &stacksapi.Undestroyable{Detail: "The stack is disabled."}}
	f.svc.BindDestroyer(d)
	if _, err := f.svc.Delete(
		ctx,
		f.admin,
		"infra",
		kernel.Expect{},
		true,
	); !errors.Is(
		err,
		d.err,
	) {
		t.Errorf("a destroy the destroyer refuses = %v", err)
	}
	deleting(false)

	d.err = nil
	got, err := f.svc.Delete(ctx, f.admin, "infra", kernel.ExpectVersions(st.Version), true)
	if err != nil || !got.Deleting || got.Version != st.Version ||
		!slices.Equal(d.asked, []kernel.ULID{st.ID}) {
		t.Errorf("Delete with destroy = %+v, %v; asked %v", got, err, d.asked)
	}
	deleting(true)
	if got, err := f.svc.Delete(ctx, f.admin, "infra", kernel.Expect{}, true); err != nil ||
		!got.Deleting || len(d.asked) != 1 {
		t.Errorf("a second destroy = %+v, %v; asked %v", got.Deleting, err, d.asked)
	}
	if _, err := f.svc.Delete(ctx, f.admin, "infra", kernel.Expect{}, false); !errors.Is(err,
		stack.ErrDeleting) {
		t.Errorf("a delete of a deleting stack = %v", err)
	}

	if err := f.svc.Destroyed(ctx, f.acct, st.ID, false); err != nil {
		t.Fatal(err)
	}
	deleting(false)
	if err := f.svc.Destroyed(ctx, f.acct, st.ID, false); err != nil {
		t.Fatal(err)
	}
	deleting(false)
	for range 2 {
		if err := f.svc.Destroyed(ctx, f.acct, st.ID, true); err != nil {
			t.Fatal(err)
		}
		got, err := f.svc.Stack(ctx, f.acct, "infra")
		if err != nil || got.Deleting || !got.Disabled || got.Version != st.Version+1 {
			t.Errorf("a stack whose destroy run finished reads deleting %v, disabled %v "+
				"at version %d, %v", got.Deleting, got.Disabled, got.Version, err)
		}
	}
	if c := f.changes(t, st.ID); !slices.Equal(c, []string{
		stacksapi.ChangeCreated, stacksapi.ChangeDisabled,
	}) {
		t.Errorf("changes %v", c)
	}
	st.Version++

	g := &guard{}
	f.svc.Guard(g)
	if _, err := f.svc.Delete(ctx, f.admin, "infra", kernel.Expect{}, true); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Destroyed(ctx, f.acct, st.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Stack(ctx, f.acct, "infra"); !errors.Is(err, stacksapi.ErrNotFound) {
		t.Errorf("a stack whose destroy run finished reads %v", err)
	}
	if len(g.deleted) != 1 || g.deleted[0].ID != st.ID {
		t.Errorf("Deleting was asked %v", g.deleted)
	}
	if err := f.svc.Destroyed(ctx, f.acct, st.ID, true); !errors.Is(err, stacksapi.ErrNotFound) {
		t.Errorf("Destroyed of a deleted stack = %v", err)
	}

	in := input("Kept")
	in.ProtectFromDeletion = new(true)
	if _, err := f.svc.Create(ctx, f.admin, "", false, "", in); err != nil {
		t.Fatal(err)
	}
	for _, destroy := range []bool{false, true} {
		_, err := f.svc.Delete(ctx, f.admin, "kept", kernel.Expect{}, destroy)
		if _, ok := errors.AsType[*kernel.Invalid](err); !ok {
			t.Errorf("a delete of a protected stack with destroy %v = %v", destroy, err)
		}
	}
	if err := postgres.New(f.db).SetDeleting(ctx, f.acct, kernel.NewULID(), true); !errors.Is(err,
		stacksapi.ErrNotFound) {
		t.Errorf("SetDeleting of a missing stack = %v", err)
	}
}

// TestAccHandlerDestroy checks stackDelete with destroyResources: it
// answers the stack deleting and not deleted, a delete without it is then
// 409 invalid-state, and a destroy run the runs domain refuses is 409
// invalid-state with its detail, or resource-locked naming the holder of
// the lock that refuses it.
func TestAccHandlerDestroy(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	s := stackshttp.New(f.svc, f.graph, f.authz, f.spaces, f.catalog)
	admin := kernel.WithPrincipal(ctx, f.admin)
	if _, err := f.svc.Create(ctx, f.admin, "", false, "", input("Infra")); err != nil {
		t.Fatal(err)
	}
	d := &destroyer{err: &stacksapi.Undestroyable{Detail: "The stack is disabled."}}
	f.svc.BindDestroyer(d)
	destroy := api.StackDeleteRequestObject{
		StackId: "infra", Params: api.StackDeleteParams{DestroyResources: new(true)},
	}
	_, err := s.StackDelete(admin, destroy)
	if !isProblem(err, problem.InvalidState) ||
		problemOf(t, err).Detail != "The stack is disabled." {
		t.Errorf("a refused destroy = %v", err)
	}

	d.err = &stacksapi.Undestroyable{Detail: "The stack is locked by bob.", LockedBy: "bob"}
	_, err = s.StackDelete(admin, destroy)
	if !isProblem(err, problem.ResourceLocked) || problemOf(t, err).LockedBy != "bob" {
		t.Errorf("a destroy another caller's lock refuses = %v", err)
	}

	d.err = nil
	answer, err := s.StackDelete(admin, destroy)
	if err != nil {
		t.Fatal(err)
	}
	if v := answer.(api.StackDelete200JSONResponse).Body; v.Deleted || !v.Deleting {
		t.Errorf("a destroy answers %+v", v)
	}
	read, err := s.Stack(admin, api.StackRequestObject{StackId: "infra"})
	if err != nil || !read.(api.Stack200JSONResponse).Body.Deleting {
		t.Errorf("the deleting stack reads %+v, %v", read, err)
	}
	_, err = s.StackDelete(admin, api.StackDeleteRequestObject{StackId: "infra"})
	if !isProblem(err, problem.InvalidState) {
		t.Errorf("a delete of a deleting stack = %v", err)
	}
}
