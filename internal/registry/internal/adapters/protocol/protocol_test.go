package protocol

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

var errDown = errors.New("down")

// fakes is every neighbour of the handler, each failing with its err.
type fakes struct {
	accessapi.Authorizer
	module                                            port.Module
	slugErr, moduleErr, authzErr, listErr, versionErr error
	markErr, signErr, runErr, featureErr              error
	read                                              bool
	versions                                          []version.Version
	run                                               accessapi.RunAccess
}

func (f *fakes) Find(context.Context, string) (accessapi.OwnerAccount, error) {
	return accessapi.OwnerAccount{ID: f.module.Account}, f.slugErr
}

func (f *fakes) BySlug(context.Context, kernel.AccountID, string, port.Lock) (port.Module, error) {
	return f.module, f.moduleErr
}

func (f *fakes) ActiveVersion(context.Context, kernel.AccountID, kernel.ULID, string) (version.Version, error) {
	return version.Version{ArchiveKey: "a/b/c.tar.gz"}, f.versionErr
}

func (f *fakes) ListedVersions(context.Context, kernel.AccountID, kernel.ULID) ([]version.Version, error) {
	return f.versions, f.listErr
}

func (f *fakes) MarkPulled(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID, time.Time) error {
	return f.markErr
}

func (f *fakes) Authorize(context.Context, kernel.Principal, accessapi.Action, kernel.ULID) (bool, error) {
	return f.read, f.authzErr
}

func (f *fakes) Reads(context.Context, kernel.Principal, port.Module) (bool, error) {
	return f.read, f.authzErr
}

func (f *fakes) SignGetFor(_ context.Context, _ objectstore.Name, _ string, ttl time.Duration) (objectstore.Signed, error) {
	return objectstore.Signed{URL: "https://store.test/c.tar.gz?ttl=" + ttl.String()}, f.signErr
}

func (f *fakes) RunAccess(context.Context, kernel.AccountID, kernel.ULID) (accessapi.RunAccess, error) {
	return f.run, f.runErr
}

func (f *fakes) AllowAccount(context.Context, kernel.OrganizationID, kernel.AccountID, string) error {
	return f.featureErr
}

func (f *fakes) serve(t *testing.T, p *kernel.Principal, path string, signer bool) *httptest.ResponseRecorder {
	t.Helper()
	d := Deps{Store: f, Accounts: f, Rule: f, Features: f, URLTTL: time.Minute}
	if signer {
		d.Signer = f
	}
	h := New(d)
	h.BindRuns(f)
	r := chi.NewRouter()
	h.Routes(r)
	ctx := t.Context()
	if p != nil {
		ctx = kernel.WithPrincipal(ctx, *p)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
	return rec
}

// TestUnitProtocolAnswersEachFault checks what the protocol answers when
// a neighbour fails or refuses: 503 with Retry-After for a store, the
// access domain, the signer or the runs domain that cannot be read, 403
// in plain text for a feature outside the tier, and not found for an
// object the store no longer holds.
func TestUnitProtocolAnswersEachFault(t *testing.T) {
	user := &kernel.Principal{Kind: kernel.PrincipalUser, AccountID: kernel.NewAccountID(), Source: "api", Identity: "admin"}
	run := &kernel.Principal{Kind: kernel.PrincipalRun, AccountID: kernel.NewAccountID()}
	space := kernel.NewULID()
	const versions, download = Base + "acme/vpc/aws/versions", Base + "acme/vpc/aws/1.0.0/download"
	for _, c := range []struct {
		name   string
		f      fakes
		p      *kernel.Principal
		path   string
		signer bool
		status int
		body   string
	}{
		{"an unreadable slug", fakes{slugErr: errDown}, user, versions, true, 503, "service unavailable"},
		{"an unreadable module", fakes{moduleErr: errDown}, user, download, true, 503, "service unavailable"},
		{"an unreadable authorization", fakes{authzErr: errDown}, user, versions, true, 503, "service unavailable"},
		{"an unreadable list", fakes{read: true, listErr: errDown}, user, versions, true, 503, "service unavailable"},
		{"an unreadable version", fakes{read: true, versionErr: errDown}, user, download, true, 503, "service unavailable"},
		{"no signer", fakes{read: true}, user, download, false, 503, "service unavailable"},
		{"a refused signature", fakes{read: true, signErr: errDown}, user, download, true, 503, "service unavailable"},
		{"an archive no longer held", fakes{read: true, signErr: objectstore.ErrNotFound}, user, download, true, 404, "404 page not found"},
		{"an unrecorded pull", fakes{read: true, markErr: errDown}, user, download, true, 503, "service unavailable"},
		{"an unreadable run", fakes{module: port.Module{Account: run.AccountID}, runErr: errDown}, run, versions, true, 503, "service unavailable"},
		{"an unknown run", fakes{module: port.Module{Account: run.AccountID}, runErr: accessapi.ErrNoSubject}, run, download, true, 404, "404 page not found"},
		{"another space's run", fakes{module: port.Module{Account: run.AccountID, Space: space}, run: accessapi.RunAccess{Space: kernel.NewULID(), Live: true}}, run, download, true, 404, "404 page not found"},
		{"a module's live run", fakes{module: port.Module{Account: run.AccountID, Space: space}, run: accessapi.RunAccess{Space: space, Live: true}}, run, download, true, 204, ""},
		{"another account's run", fakes{module: port.Module{Space: space}, run: accessapi.RunAccess{Space: space, Live: true}}, run, download, true, 404, "404 page not found"},
		{"an unknown namespace", fakes{slugErr: accessapi.ErrNoAccount}, user, download, true, 404, "404 page not found"},
		{"a tier without modules", fakes{featureErr: &featuresapi.Refusal{Feature: Feature}}, user, versions, true, 403, "feature not in tier"},
		{"unreadable features", fakes{featureErr: errDown}, user, download, true, 503, "service unavailable"},
		{"an anonymous caller", fakes{featureErr: errDown}, nil, versions, true, 200, `{"modules":[{"source":"acme/vpc/aws","versions":[]}]}`},
		{"another path", fakes{}, nil, Base + "acme", true, 404, `{"errors":[{"message":"not found"}]}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := c.f.serve(t, c.p, c.path, c.signer)
			if got := strings.TrimSpace(rec.Body.String()); rec.Code != c.status || got != c.body {
				t.Errorf("answered %d %q, want %d %q", rec.Code, got, c.status, c.body)
			}
			if c.status == 503 && rec.Header().Get("Retry-After") == "" {
				t.Error("a 503 carries no Retry-After")
			}
			if got := rec.Header().Get("Content-Type"); c.status == 404 && got != "text/plain; charset=utf-8" {
				t.Errorf("a 404 is labelled %q, want plain text", got)
			}
		})
	}
}

// TestUnitProtocolListsMetadata checks that a listed version carries the
// providers of its root and of each submodule, the root's path empty,
// and a version with no metadata yet lists no providers.
func TestUnitProtocolListsMetadata(t *testing.T) {
	md := &modulemetadata.Metadata{
		Root: modulemetadata.ModuleMetadata{Path: ".", ProviderDependencies: []modulemetadata.ModuleProviderDependency{
			{Name: "aws", Namespace: "hashicorp", Source: "hashicorp/aws", Version: ">= 5.0"},
		}},
		Submodules: []modulemetadata.ModuleMetadata{{Path: "modules/x"}},
	}
	f := fakes{read: true, versions: []version.Version{
		{Number: version.Number{Major: 1}, Metadata: md}, {Number: version.Number{Major: 2}},
	}}
	rec := f.serve(t, &kernel.Principal{Kind: kernel.PrincipalUser, AccountID: kernel.NewAccountID(), Source: "api", Identity: "admin"},
		Base+"acme/vpc/aws/versions", true)
	want := `{"modules":[{"source":"acme/vpc/aws","versions":[` +
		`{"root":{"dependencies":[],"path":"","providers":[{"name":"aws","namespace":"hashicorp","source":"hashicorp/aws","version":">= 5.0"}]},` +
		`"submodules":[{"dependencies":[],"path":"modules/x","providers":[]}],"version":"1.0.0"},` +
		`{"root":{"dependencies":[],"path":"","providers":[]},"submodules":[],"version":"2.0.0"}]}]}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("versions answered %s, want %s", got, want)
	}
}
