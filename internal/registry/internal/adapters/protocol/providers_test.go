package protocol

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/provider"
)

// catalogue is one provider with one release, failing each read with its
// err, beside the neighbours it shares with the module protocol.
type catalogue struct {
	fakes
	provider                                    port.Provider
	reads                                       bool
	providerErr, readsErr, publishedErr, pkgErr error
}

func (c *catalogue) Provider(context.Context, kernel.AccountID, string) (port.Provider, error) {
	return c.provider, c.providerErr
}

func (c *catalogue) Published(context.Context, kernel.AccountID, string) ([]provider.Release, error) {
	return []provider.Release{{Version: port.ProviderVersion{Number: "1.0.0"}}}, c.publishedErr
}

func (c *catalogue) Package(context.Context, kernel.AccountID, string, string, string, string) (provider.Package, error) {
	return provider.Package{Filename: "widgets.zip"}, c.pkgErr
}

func (c *catalogue) Reads(context.Context, kernel.Principal, port.Provider) (bool, error) {
	return c.reads, c.readsErr
}

func (c *catalogue) serve(t *testing.T, p *kernel.Principal, path string) *httptest.ResponseRecorder {
	t.Helper()
	h := New(Deps{Accounts: &c.fakes, Features: &c.fakes, Providers: c, Signer: &c.fakes, URLTTL: time.Minute})
	h.BindRuns(&c.fakes)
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

// TestUnitProviderProtocolAnswers checks whom the provider protocol
// serves, and what it answers when a neighbour refuses or fails: 401 to a
// caller with no credential, not found to one who may not read, 403 in
// plain text for a feature outside the tier and 503 with Retry-After for
// a store that cannot be read.
//
// ref: decision 0014 § "Authentication and authorization", § "Features"
func TestUnitProviderProtocolAnswers(t *testing.T) {
	acct, space := kernel.NewAccountID(), kernel.NewULID()
	user := &kernel.Principal{Kind: kernel.PrincipalUser, AccountID: acct, Source: "api", Identity: "admin"}
	stranger := &kernel.Principal{Kind: kernel.PrincipalUser, AccountID: kernel.NewAccountID(), Source: "api", Identity: "admin"}
	run := &kernel.Principal{Kind: kernel.PrincipalRun, AccountID: acct}
	stackRun := &kernel.Principal{Kind: kernel.PrincipalRun, AccountID: acct, StackID: kernel.NewULID()}
	widgets := port.Provider{Account: acct, Type: "widgets", Space: space}
	public := widgets
	public.Public = true
	live := fakes{run: accessapi.RunAccess{Space: space, Live: true}}
	const versions, download = ProvidersBase + "acme/widgets/versions", ProvidersBase + "acme/widgets/1.0.0/download/linux/amd64"
	const (
		list    = `{"versions":[{"version":"1.0.0","protocols":[],"platforms":[]}]}`
		busy    = "service unavailable"
		unknown = "not found"
	)
	for _, c := range []struct {
		name   string
		c      catalogue
		p      *kernel.Principal
		path   string
		status int
		body   string
	}{
		{"a reader", catalogue{provider: widgets, reads: true}, user, versions, 200, list},
		{"no credential", catalogue{provider: widgets, reads: true}, nil, versions, 401, "unauthorized"},
		{"no credential for an unknown provider", catalogue{providerErr: port.ErrNotFound}, nil, download, 401, "unauthorized"},
		{"no credential for an unknown namespace", catalogue{fakes: fakes{slugErr: accessapi.ErrNoAccount}}, nil, versions, 401, "unauthorized"},
		{"no credential for a public provider", catalogue{provider: public}, nil, versions, 200, list},
		{"another account's caller of a public provider", catalogue{provider: public}, stranger, versions, 200, list},
		{"another account's caller", catalogue{provider: widgets, reads: true}, stranger, versions, 404, unknown},
		{"a caller of no access", catalogue{provider: widgets}, user, download, 404, unknown},
		{"an unknown provider", catalogue{providerErr: port.ErrNotFound}, user, versions, 404, unknown},
		{"an unknown namespace", catalogue{fakes: fakes{slugErr: accessapi.ErrNoAccount}}, user, versions, 404, unknown},
		{"a live run of a module of the space", catalogue{fakes: live, provider: widgets}, run, versions, 200, list},
		{"a stack's run of no access", catalogue{fakes: live, provider: widgets}, stackRun, versions, 404, unknown},
		{"an unreadable run", catalogue{fakes: fakes{runErr: errDown}, provider: widgets}, run, versions, 503, busy},
		{"an unreadable namespace", catalogue{fakes: fakes{slugErr: errDown}}, nil, versions, 503, busy},
		{"an unreadable provider", catalogue{providerErr: errDown}, user, versions, 503, busy},
		{"an unreadable authorization", catalogue{provider: widgets, readsErr: errDown}, user, versions, 503, busy},
		{"an unreadable list", catalogue{provider: widgets, reads: true, publishedErr: errDown}, user, versions, 503, busy},
		{"an unknown package", catalogue{provider: widgets, reads: true, pkgErr: port.ErrNotFound}, user, download, 404, unknown},
		{"an unregistered platform", catalogue{provider: widgets, reads: true, pkgErr: provider.ErrPlatform}, user, download, 404, "platform not supported"},
		{"an unreadable package", catalogue{provider: widgets, reads: true, pkgErr: errDown}, user, download, 503, busy},
		{"a file no longer held", catalogue{fakes: fakes{signErr: objectstore.ErrNotFound}, provider: widgets, reads: true}, user, download, 404, unknown},
		{"a refused signature", catalogue{fakes: fakes{signErr: errDown}, provider: widgets, reads: true}, user, download, 503, busy},
		{
			"a tier without providers",
			catalogue{fakes: fakes{featureErr: &featuresapi.Refusal{Feature: ProvidersFeature}}},
			user, versions, 403, "feature not in tier",
		},
		{"another path", catalogue{}, nil, ProvidersBase + "acme/widgets", 404, `{"errors":[{"message":"not found"}]}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := c.c.serve(t, c.p, c.path)
			if got := strings.TrimSpace(rec.Body.String()); rec.Code != c.status || got != c.body {
				t.Errorf("answered %d %q, want %d %q", rec.Code, got, c.status, c.body)
			}
			media := "text/plain; charset=utf-8"
			if c.status == http.StatusOK {
				media = "application/json"
			}
			if got := rec.Header().Get("Content-Type"); got != media {
				t.Errorf("answered as %q, want %q", got, media)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != "" {
				t.Errorf("the answer challenges with %q", got)
			}
			if (c.status == http.StatusServiceUnavailable) != (rec.Header().Get("Retry-After") != "") {
				t.Errorf("a %d carries Retry-After %q", c.status, rec.Header().Get("Retry-After"))
			}
		})
	}
}
