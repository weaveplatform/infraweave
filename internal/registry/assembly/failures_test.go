package assembly

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
)

// TestUnitPortsReportAnUnreachableStore checks that each port the domain
// hands others fails with the store's error when the database does not
// answer, never as a module or a version that does not exist, which its
// caller would act on.
func TestUnitPortsReportAnUnreachableStore(t *testing.T) {
	db, err := pgxpool.New(t.Context(), "postgres://127.0.0.1:1/none")
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	access := oneSpace{team: kernel.NewULID()}
	d := New(Deps{DB: db, Spaces: access, Authz: access, Pools: anyPool{}})
	d.BindSources(&trackedSources{})
	ctx, acct, id := t.Context(), kernel.NewAccountID(), kernel.NewULID()
	m := d.Modules()
	owners := d.ModuleOwners()
	result := func(_ any, err error) error { return err }
	for name, call := range map[string]func() error{
		"Get":                func() error { return result(m.Get(ctx, acct, id)) },
		"BySlug":             func() error { return result(m.BySlug(ctx, acct, "vpc")) },
		"Source":             func() error { return result(m.Source(ctx, acct, id)) },
		"UsersOfIntegration": func() error { return result(m.UsersOfIntegration(ctx, acct, id, nil)) },
		"ByRepository":       func() error { return result(m.ByRepository(ctx, acct, id, nil, "acme", "vpc")) },
		"DetachVCS":          func() error { return m.DetachVCS(ctx, acct, id) },
		"PushFacts":          func() error { return result(m.PushFacts(ctx, acct, id)) },
		"CommitTests":        func() error { return result(m.CommitTests(ctx, acct, []kernel.ULID{id}, "head")) },
		"DeleteVersion":      func() error { return result(m.DeleteVersion(ctx, by(acct, "alice"), id, id)) },
		"TriggerVersion":     func() error { return result(m.TriggerVersion(ctx, by(acct, "alice"), id, id)) },
		"Pushed":             func() error { return m.Pushed(ctx, registryapi.Push{Account: acct, Module: id}) },
		"CreateVersion": func() error {
			return result(m.CreateVersion(ctx, registryapi.NewVersion{Account: acct, Module: id}))
		},
		"ProposeWorkspace":     func() error { return result(m.ProposeWorkspace(ctx, by(acct, "alice"), id, id.String(), nil, "alice")) },
		"ModuleOwners.BySlug":  func() error { return result(owners.BySlug(ctx, acct, "vpc")) },
		"ModuleOwners.Request": func() error { _, _, err := owners.Request(ctx, acct, id); return err },
		"PoolModules.OfPools": func() error {
			return result(d.PoolModules().OfPools(ctx, acct, []kernel.ULID{id}))
		},
		"ModuleStars.SetStar": func() error {
			return result(d.ModuleStars().SetStar(ctx, kernel.Principal{AccountID: acct, Login: "alice", Source: "api", Identity: "admin"}, "vpc", true))
		},
		"Purge": func() error { return d.Purge(ctx, acct) },
	} {
		err := call()
		if err == nil || errors.Is(err, registryapi.ErrNotFound) || errors.Is(err, registryapi.ErrNoVersion) {
			t.Errorf("%s with the store unreachable = %v, want the store's error", name, err)
		}
	}
}

// TestUnitFetchClientFollowsHTTPSRedirectsOnly checks that a tarball
// fetch refuses a redirect to http, which would carry the tarball in the
// clear, and one that never ends, and that a CA file that is not there
// fails the client, naming its key.
func TestUnitFetchClientFollowsHTTPSRedirectsOnly(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		to := "https://" + r.Host + "/loop"
		if r.URL.Path == "/plain" {
			to = "http://" + r.Host + "/module.tar.gz"
		}
		http.Redirect(w, r, to, http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	client, err := FetchClient(DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	client.Transport = srv.Client().Transport
	for path, want := range map[string]error{"/plain": errInsecureRedirect, "/loop": errRedirectLoop} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if res != nil {
			_ = res.Body.Close()
		}
		if _, ok := errors.AsType[*url.Error](err); !ok || !errors.Is(err, want) {
			t.Errorf("GET %s = %v, want %v", path, err, want)
		}
	}
	settings := DefaultSettings()
	settings.Modules.CAFile = filepath.Join(t.TempDir(), "absent.pem")
	if _, err := FetchClient(settings); !errors.Is(err, ErrConfig) {
		t.Errorf("FetchClient of an absent CA file = %v, want ErrConfig", err)
	}
}
