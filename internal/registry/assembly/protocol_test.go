package assembly

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	objectfs "github.com/weaveplatform/infraweave/internal/platform/objectstore/fs"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
)

// twoSpaces are the access domain's spaces team and other of one account
// named acme, whose authorizer lets a user read both and grants a run's
// principal nothing, as the access domain grants a module-owned run.
type twoSpaces struct {
	accessapi.Spaces
	accessapi.Authorizer
	team, other kernel.ULID
}

func (s twoSpaces) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	switch slug {
	case "team":
		return s.team, nil
	case "other":
		return s.other, nil
	}
	return kernel.ULID{}, accessapi.ErrNoSpace
}

func (twoSpaces) Hold(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

func (twoSpaces) Authorize(_ context.Context, p kernel.Principal, _ accessapi.Action, _ kernel.ULID) (bool, error) {
	return p.Kind != kernel.PrincipalRun, nil
}

func (twoSpaces) Slug(context.Context, kernel.AccountID) (string, error) { return "acme", nil }

// acme is the account the namespace acme names.
type acme kernel.AccountID

func (a acme) Find(_ context.Context, slug string) (accessapi.OwnerAccount, error) {
	if slug != "acme" {
		return accessapi.OwnerAccount{}, accessapi.ErrNoAccount
	}
	return accessapi.OwnerAccount{ID: kernel.AccountID(a)}, nil
}

// runAccesses answers each run's access as the runs domain does for a
// module-owned run: its module's space, no stack, and whether it is live.
type runAccesses map[kernel.ULID]accessapi.RunAccess

func (r runAccesses) RunAccess(_ context.Context, _ kernel.AccountID, run kernel.ULID) (accessapi.RunAccess, error) {
	a, ok := r[run]
	if !ok {
		return accessapi.RunAccess{}, accessapi.ErrNoSubject
	}
	return a, nil
}

// TestAccAModuleRunsTokenListsItsModulesVersions checks the registry
// protocol for the principal of a module-owned run: while the run is live
// it lists and downloads the ACTIVE versions of modules in its own space,
// and of a module in another space, or once the run is not live, it lists
// none and downloads none.
//
// ref: Spacelift as observed, 2026-12-19: a module's test run in PLANNING, APPLYING and DESTROYING
func TestAccAModuleRunsTokenListsItsModulesVersions(t *testing.T) {
	ctx := t.Context()
	db, err := pgxpool.New(ctx, sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	provider, err := kek.NewLocal(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	keys, err := crypt.Load(ctx, db, provider)
	if err != nil {
		t.Fatal(err)
	}
	c := objectstore.Defaults()
	c.Driver, c.FS.Root, c.FS.URL = objectstore.DriverFS, t.TempDir(), "http://infraweave.test"
	raw, err := objectstore.New(c, func(string) (objectstore.Bucket, error) { return objectfs.New(c.FS, keys) })
	if err != nil {
		t.Fatal(err)
	}
	q := queue.New(db)
	access := twoSpaces{team: kernel.NewULID(), other: kernel.NewULID()}
	acct := kernel.AccountID{ULID: kernel.NewULID()}
	d := New(Deps{
		DB: db, Spaces: access, Authz: access, Accounts: access, Owners: acme(acct), Pools: anyPool{},
		Objects: blobs.New(db, q, objectstore.WriterOnly(raw), keys, c), Queue: q, Settings: DefaultSettings(),
		Events: testEvents(t, db), CheckFacts: runFacts{}, PolicySpaces: spaceFacts{}, Triggers: &releaseTriggers{},
	})
	modules, root := map[string]kernel.ULID{}, "network"
	for repo, space := range map[string]string{"terraform-aws-vpc": "team", "terraform-aws-dns": "other"} {
		m, err := d.svc.Create(ctx, kernel.Principal{AccountID: acct, Source: "api", Identity: "admin"}, module.CreateInput{
			Provider: "GIT", Repository: repo, Settings: module.Settings{Branch: "main", Space: space, ProjectRoot: &root},
		})
		if err != nil {
			t.Fatal(err)
		}
		modules[repo] = m.ID
	}
	d.BindSources(&sources{files: fstest.MapFS{"network/main.tf": {Data: []byte("terraform {}\n")}}})
	for repo, id := range modules {
		m := struct{ ID kernel.ULID }{ID: id}
		if _, err := d.Modules().CreateVersion(ctx, registryapi.NewVersion{
			Account: acct, Module: m.ID, Number: "1.0.0",
		}); err != nil {
			t.Fatal(err)
		}
		h := archiveHarness{db: db, d: d, q: q, acct: acct, module: m.ID}
		r := h.archiveJob(t)
		if err := r.Handler(ctx, h.claim(t, r)); err != nil {
			t.Fatalf("the archive job of %s = %v", repo, err)
		}
	}
	live, ended := kernel.NewULID(), kernel.NewULID()
	d.BindRuns(runAccesses{
		live:  {Space: access.team, Live: true},
		ended: {Space: access.team, Live: false},
	})
	router := chi.NewRouter()
	d.Routes(router)
	ask := func(run kernel.ULID, path string) *httptest.ResponseRecorder {
		p := kernel.Principal{Kind: kernel.PrincipalRun, AccountID: acct, ActorID: run, StackSpaceID: access.team}
		r := httptest.NewRequestWithContext(kernel.WithPrincipal(ctx, p), http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		return rec
	}
	versions := func(run kernel.ULID, name string) []string {
		rec := ask(run, ModulesBase+"acme/"+name+"/aws/versions")
		var doc struct {
			Modules []struct {
				Versions []struct {
					Version string `json:"version"`
				} `json:"versions"`
			} `json:"modules"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &doc) != nil || len(doc.Modules) != 1 {
			t.Fatalf("versions of %s answered %d %s", name, rec.Code, rec.Body)
		}
		out := make([]string, 0, len(doc.Modules[0].Versions))
		for _, v := range doc.Modules[0].Versions {
			out = append(out, v.Version)
		}
		return out
	}
	if got := versions(live, "vpc"); len(got) != 1 || got[0] != "1.0.0" {
		t.Errorf("the live run lists %v of its module, want [1.0.0]", got)
	}
	if rec := ask(live, ModulesBase+"acme/vpc/aws/1.0.0/download"); rec.Code != http.StatusNoContent ||
		rec.Header().Get("X-Terraform-Get") == "" {
		t.Errorf("the live run's download of its module answered %d %q", rec.Code, rec.Header().Get("X-Terraform-Get"))
	}
	if got := versions(live, "dns"); len(got) != 0 {
		t.Errorf("the live run lists %v of a module of another space, want none", got)
	}
	if rec := ask(live, ModulesBase+"acme/dns/aws/1.0.0/download"); rec.Code != http.StatusNotFound {
		t.Errorf("the live run's download of a module of another space answered %d, want 404", rec.Code)
	}
	if got := versions(ended, "vpc"); len(got) != 0 {
		t.Errorf("a run that is not live lists %v, want none", got)
	}
	if rec := ask(ended, ModulesBase+"acme/vpc/aws/1.0.0/download"); rec.Code != http.StatusNotFound {
		t.Errorf("the download of a run that is not live answered %d, want 404", rec.Code)
	}
}
