package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/registry/adapters/protocol/filetoken"
	"github.com/weaveplatform/infraweave/internal/registry/core/port"
)

// proxied is every neighbour of a handler in proxy mode, each failing
// with its err, over a store that holds the archive a/b/c.tar.gz.
type proxied struct {
	fakes
	notLive          bool
	liveErr, openErr error
	keyErr           error
	noKeys, noFiles  bool
	body             string
	opened           []string
}

func (p *proxied) Live(context.Context, objectstore.Name, string) (bool, error) {
	return !p.notLive, p.liveErr
}

func (p *proxied) Open(_ context.Context, store objectstore.Name, key string) (io.ReadCloser, error) {
	p.opened = append(p.opened, string(store)+"/"+key)
	if p.openErr != nil {
		return nil, p.openErr
	}
	return io.NopCloser(strings.NewReader(p.body)), nil
}

func (p *proxied) DeriveKey(purpose string) ([]byte, uint32, error) {
	if p.keyErr != nil {
		return nil, 0, p.keyErr
	}
	return []byte("one/" + purpose), 1, nil
}

func (p *proxied) DerivedKey(purpose string, id uint32) ([]byte, error) {
	if id != 1 {
		return nil, errors.New("unknown data key")
	}
	return []byte("one/" + purpose), nil
}

// serve answers GET path in mode, with the public URL a trailing slash
// leaves out.
func (p *proxied) serve(t *testing.T, mode, path string) *httptest.ResponseRecorder {
	t.Helper()
	d := Deps{
		Store: p, Accounts: p, Rule: p, Features: p, Signer: p, URLTTL: time.Minute, Mode: mode,
		PublicURL: "https://registry.test/",
	}
	if !p.noKeys {
		d.Keys = p
	}
	if !p.noFiles {
		d.Files = p
	}
	h := New(d)
	r := chi.NewRouter()
	h.Routes(r)
	ctx := kernel.WithPrincipal(t.Context(), kernel.Principal{Kind: kernel.PrincipalUser, AccountID: kernel.NewAccountID(), Source: "api", Identity: "admin"})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
	return rec
}

// token seals a token for key under the fake's keys, expiring in d.
func (p *proxied) token(t *testing.T, key string, d time.Duration) string {
	t.Helper()
	token, err := filetoken.SealFile(p, objectstore.Modules, key, time.Now().Add(d))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

const downloadPath = Base + "acme/vpc/aws/1.0.0/download"

// TestUnitProtocolDownloadInProxyMode checks that a download in proxy
// mode answers the server's own file URL, the token followed by the key's
// last segment, and what it answers when the keys, the store or the
// archive fail.
func TestUnitProtocolDownloadInProxyMode(t *testing.T) {
	p := &proxied{fakes: fakes{read: true}}
	rec := p.serve(t, Proxy, downloadPath)
	got := rec.Header().Get("X-Terraform-Get")
	const prefix = "https://registry.test/registry/files/"
	if rec.Code != http.StatusNoContent || !strings.HasPrefix(got, prefix) || !strings.HasSuffix(got, "/c.tar.gz") {
		t.Fatalf("answered %d with X-Terraform-Get %q", rec.Code, got)
	}
	token, name, _ := strings.Cut(strings.TrimPrefix(got, prefix), "/")
	f, err := filetoken.OpenFile(p, time.Now(), token)
	if err != nil || f.Store != objectstore.Modules || f.Key != "a/b/c.tar.gz" || name != "c.tar.gz" {
		t.Errorf("the URL's token opens to %+v, %v, with the name %q", f, err, name)
	}
	if left := time.Until(f.Expires); left < 50*time.Second || left > time.Minute {
		t.Errorf("the token expires in %s, want the URL lifetime of a minute", left)
	}

	for _, c := range []struct {
		name   string
		p      *proxied
		status int
	}{
		{"no keys", &proxied{fakes: fakes{read: true}, noKeys: true}, 503},
		{"no files", &proxied{fakes: fakes{read: true}, noFiles: true}, 503},
		{"an unreadable liveness", &proxied{fakes: fakes{read: true}, liveErr: errDown}, 503},
		{"an archive no longer held", &proxied{fakes: fakes{read: true}, notLive: true}, 404},
		{"keys that cannot sign", &proxied{fakes: fakes{read: true}, keyErr: errDown}, 503},
	} {
		t.Run(c.name, func(t *testing.T) {
			if rec := c.p.serve(t, Proxy, downloadPath); rec.Code != c.status || rec.Header().Get("X-Terraform-Get") != "" {
				t.Errorf("answered %d with X-Terraform-Get %q, want %d with none", rec.Code,
					rec.Header().Get("X-Terraform-Get"), c.status)
			}
		})
	}
}

// TestUnitProviderFileURLsLiveTheirOwnLifetime checks that the three file
// URLs of a provider's package live the providers' lifetime in either
// mode, while a module version's download lives the modules', so a
// shorter provider link never shortens a module's.
//
// ref: decision 0014 § "Signed file URLs"; C389
func TestUnitProviderFileURLsLiveTheirOwnLifetime(t *testing.T) {
	const module, link = 10 * time.Minute, time.Minute
	for _, mode := range []string{Presigned, Proxy} {
		p := &proxied{fakes: fakes{read: true}}
		c := &catalogue{provider: port.Provider{Type: "widgets", Public: true}}
		h := New(Deps{
			Store: p, Accounts: p, Rule: p, Features: p, Signer: p, Files: p, Keys: p, Providers: c, Mode: mode,
			URLTTL: module, ProviderURLTTL: link, PublicURL: "https://registry.test",
		})
		r := chi.NewRouter()
		h.Routes(r)
		get := func(path string) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			ctx := kernel.WithPrincipal(t.Context(), kernel.Principal{Kind: kernel.PrincipalUser, AccountID: kernel.NewAccountID(), Source: "api", Identity: "admin"})
			r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
			return rec
		}
		lives := func(of, u string, want time.Duration) {
			t.Helper()
			if mode == Presigned {
				if !strings.HasSuffix(u, "?ttl="+want.String()) {
					t.Errorf("%s: %s is %q, want one that lives %s", mode, of, u, want)
				}
				return
			}
			token, _, _ := strings.Cut(strings.TrimPrefix(u, "https://registry.test/registry/files/"), "/")
			f, err := filetoken.OpenFile(p, time.Now(), token)
			if left := time.Until(f.Expires); err != nil || left > want || left < want-10*time.Second {
				t.Errorf("%s: %s lives %s, %v; want %s", mode, of, left, err, want)
			}
		}
		lives("the module's archive", get(downloadPath).Header().Get("X-Terraform-Get"), module)
		var doc packageDocument
		if err := json.Unmarshal(get(ProvidersBase+"acme/widgets/1.0.0/download/linux/amd64").Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		lives("the package's archive", doc.DownloadURL, link)
		lives("the package's checksums", doc.ShasumsURL, link)
		lives("the package's signature", doc.ShasumsSignatureURL, link)
	}
}

// TestUnitProtocolFileRoute checks that the file route streams the
// object a token names under its own name, refuses with an empty body
// every token that does not open and every other name, answers not found
// for an absent object and in every other mode, and asks for a retry
// when the store cannot be read.
func TestUnitProtocolFileRoute(t *testing.T) {
	p := &proxied{body: "archive bytes"}
	route := func(token, name string) string { return "/registry/files/" + token + "/" + name }
	good := p.token(t, "a/b/c.tar.gz", time.Minute)

	rec := p.serve(t, Proxy, route(good, "c.tar.gz"))
	if rec.Code != http.StatusOK || rec.Body.String() != "archive bytes" ||
		rec.Header().Get("Content-Type") != "application/gzip" || len(p.opened) != 1 || p.opened[0] != "modules/a/b/c.tar.gz" {
		t.Errorf("a valid URL answered %d %q as %q, opened %v", rec.Code, rec.Body, rec.Header().Get("Content-Type"), p.opened)
	}

	for _, c := range []struct {
		name  string
		token string
		file  string
	}{
		{"an expired token", p.token(t, "a/b/c.tar.gz", -time.Second), "c.tar.gz"},
		{"a token that is no token", "not-a-token", "c.tar.gz"},
		{"another name", good, "d.tar.gz"},
		{"the key's whole path as the name", good, "a%2Fb%2Fc.tar.gz"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p.opened = nil
			rec := p.serve(t, Proxy, route(c.token, c.file))
			if rec.Code != http.StatusForbidden || rec.Body.Len() != 0 ||
				!strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") || len(p.opened) != 0 {
				t.Errorf("answered %d %q as %q, opened %v, want 403 with an empty text", rec.Code, rec.Body,
					rec.Header().Get("Content-Type"), p.opened)
			}
		})
	}

	for _, c := range []struct {
		name   string
		p      *proxied
		mode   string
		status int
		body   string
	}{
		{"an absent object", &proxied{openErr: objectstore.ErrNotFound}, Proxy, 404, "404 page not found\n"},
		{"an unreachable store", &proxied{openErr: errDown}, Proxy, 503, ""},
		{"the presigned mode", &proxied{}, Presigned, 404, "404 page not found\n"},
		{"no mode", &proxied{}, "", 404, "404 page not found\n"},
		{"no keys", &proxied{noKeys: true}, Proxy, 404, "404 page not found\n"},
		{"no files", &proxied{noFiles: true}, Proxy, 404, "404 page not found\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := c.p.serve(t, c.mode, route(good, "c.tar.gz"))
			if rec.Code != c.status || rec.Body.String() != c.body {
				t.Errorf("answered %d %q, want %d %q", rec.Code, rec.Body, c.status, c.body)
			}
			if c.status == 503 && rec.Header().Get("Retry-After") != "5" {
				t.Errorf("Retry-After is %q, want 5", rec.Header().Get("Retry-After"))
			}
		})
	}
}
