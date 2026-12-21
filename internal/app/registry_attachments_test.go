package app

import (
	"context"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

// TestAccRegistryAttachmentGuards checks a module's context attachments
// as the server wires them: a forced context delete and a module's
// attach, started together in either order, never leave an attachment
// to a deleted context, and an unforced delete refuses a context
// attached to a module by hand.
func TestAccRegistryAttachmentGuards(t *testing.T) {
	ctx := t.Context()
	w, urls := newGitRepositoriesWorld(t, "terraform-aws-vpc")
	d, q, acct := w.d, w.q, w.acct
	if _, err := d.Registry.API().ModuleCreate(w.admin, api.ModuleCreateRequestObject{
		Body: &api.ModuleCreateInput{
			Provider: new(api.VCSProviderGIT), Repository: "terraform-aws-vpc", RepositoryURL: new(urls["terraform-aws-vpc"]),
			UpdateInput: api.ModuleUpdateInput{Branch: "main", Space: new("kept")},
		},
	}); err != nil {
		t.Fatal(err)
	}
	create := func() {
		t.Helper()
		if _, err := d.Configuration.API().ContextCreateV2(w.admin, api.ContextCreateV2RequestObject{
			Body: &api.ContextInput{Name: "Shared", Space: new("kept")},
		}); err != nil {
			t.Fatal(err)
		}
	}
	attach := func(ctx context.Context) error {
		r, err := d.Configuration.API().ContextAttach(ctx, api.ContextAttachRequestObject{
			StackId: "terraform-aws-vpc", ContextId: "shared", Body: &api.ContextAttachRequest{},
		})
		if err == nil {
			if _, ok := r.(api.ContextAttach200JSONResponse); !ok {
				t.Errorf("the attach answered %T", r)
			}
		}
		return err
	}
	remove := func(force bool) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := d.Configuration.API().ContextDelete(ctx, api.ContextDeleteRequestObject{
				ContextId: "shared", Params: api.ContextDeleteParams{Force: new(force)},
			})
			return err
		}
	}
	dangling := func() int {
		t.Helper()
		var n int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM module_context_attachments a
			WHERE a.account_id = $1 AND NOT EXISTS (SELECT FROM contexts c
				WHERE c.account_id = a.account_id AND c.id = a.context_id)`, acct).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	create()
	if a, r := idRace(t, w, attach, remove(true)); a != nil || r != nil {
		t.Errorf("an attach, then a forced delete: attach = %v, delete = %v", a, r)
	}
	if n := dangling(); n != 0 {
		t.Errorf("after an attach and a forced delete, %d attachments name a deleted context", n)
	}

	create()
	if r, a := idRace(t, w, remove(true), attach); r != nil || a == nil {
		t.Errorf("a forced delete, then an attach: delete = %v, attach = %v", r, a)
	}
	if n := dangling(); n != 0 {
		t.Errorf("after a forced delete and an attach, %d attachments name a deleted context", n)
	}

	create()
	if err := attach(w.admin); err != nil {
		t.Fatal(err)
	}
	if err := remove(false)(w.admin); err == nil {
		t.Error("an unforced delete removed a context attached to a module by hand")
	}
}
