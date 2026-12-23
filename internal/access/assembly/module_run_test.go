package assembly

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
)

// moduleRun is the runs domain with one live module-owned run, whose
// token acts in its module's space and on no stack.
type moduleRun struct{ space kernel.ULID }

func (r moduleRun) RunAccess(context.Context, kernel.AccountID, kernel.ULID) (accessapi.RunAccess, error) {
	return accessapi.RunAccess{Space: r.space, Live: true}, nil
}

// TestAccAModuleRunsTokenReadsNoModuleThroughTheAPI checks that the
// in-run API token of a live module-owned run authenticates on the served
// API and holds no SPACE_READ on its module's space, so the API answers
// its own module and a stack of the module's ID as not found, while a
// token that does not verify is unauthenticated.
//
// ref: Spacelift as observed, 2026-12-19: "denied", null, and "unauthorized" for a bogus bearer
func TestAccAModuleRunsTokenReadsNoModuleThroughTheAPI(t *testing.T) {
	ctx := t.Context()
	db := sqltest.Open(t)
	p, err := kek.NewLocal(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	keys, err := crypt.Load(ctx, db.Primary(), p)
	if err != nil {
		t.Fatal(err)
	}
	d := mustNew(t, Deps{DB: db.Primary(), Keys: keys, Settings: DefaultSettings(), Audience: "http://iw.test/api/v1"})
	org, acct := kernel.NewOrganizationID(), kernel.NewAccountID()
	if _, err := db.Primary().Exec(ctx, `INSERT INTO organizations (id, slug, name) VALUES ($1, 'o', 'o')`, org); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Primary().Exec(ctx,
		`INSERT INTO accounts (organization_id, id, slug, name) VALUES ($1, $2, 'acme', 'o')`, org, acct); err != nil {
		t.Fatal(err)
	}
	space := acct.ULID
	d.BindRuns(moduleRun{space: space})
	tok, err := d.Tokens().InRunToken(ctx, accessapi.InRunRequest{
		Account: acct, Run: kernel.NewULID(), Slug: "terraform-aws-vpc",
	})
	if err != nil {
		t.Fatal(err)
	}
	var got kernel.Principal
	h := d.Authenticator().Middleware(func(*http.Request) accessapi.Access { return accessapi.Account })(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got, _ = kernel.PrincipalFrom(r.Context())
			w.WriteHeader(http.StatusNoContent)
		}))
	ask := func(bearer string) int {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/modules/terraform-aws-vpc", nil)
		r.Header.Set("Authorization", "Bearer "+bearer)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Code
	}
	if code := ask(tok.Raw); code != http.StatusNoContent {
		t.Fatalf("the module run's token answered %d, want it authenticated", code)
	}
	if got.Kind != kernel.PrincipalRun || !got.StackID.IsZero() || got.StackSpaceID != space {
		t.Fatalf("the module run's principal is %+v, want a run on no stack in the module's space", got)
	}
	read, err := d.Authorizer().Authorize(ctx, got, accessapi.ActionSpaceRead, space)
	if err != nil || read {
		t.Errorf("the module run's SPACE_READ on its module's space = %t, %v, want refused", read, err)
	}
	if code := ask("bogus"); code != http.StatusUnauthorized {
		t.Errorf("a bogus bearer answered %d, want 401", code)
	}
}
