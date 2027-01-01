package assembly

import (
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// pushSHA is a full commit SHA, which a pushed version names.
const pushSHA = "4f1c2d3e5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d"

// tarballServer serves body at /module.tar.gz over TLS, counting its
// GETs; noLength sends no Content-Length, and the routes below answer a
// redirect to http, a 404, a 503 and a slow body.
type tarballServer struct {
	*httptest.Server
	gets     atomic.Int32
	body     []byte
	noLength bool
}

func newTarballServer(t *testing.T, body []byte) *tarballServer {
	t.Helper()
	s := &tarballServer{body: body}
	r := chi.NewRouter()
	r.Get("/module.tar.gz", func(w http.ResponseWriter, _ *http.Request) {
		s.gets.Add(1)
		if s.noLength {
			w.Header().Set("Transfer-Encoding", "chunked")
			w.(http.Flusher).Flush()
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(s.body)))
		}
		_, _ = w.Write(s.body)
	})
	r.Get("/insecure", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+r.Host+"/module.tar.gz", http.StatusFound)
	})
	r.Get("/missing", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	r.Get("/busy", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	r.Get("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	s.Server = httptest.NewTLSServer(r)
	t.Cleanup(s.Close)
	return s
}

// pushHarness is an archive harness whose domain fetches tarballs through
// srv's client, with settings.
func pushHarness(t *testing.T, srv *tarballServer, settings Settings) archiveHarness {
	t.Helper()
	runs := &creator{}
	return newArchiveHarness(t, "", fstest.MapFS{}, settings, func(d *Deps) {
		d.Fetch = srv.Client()
		d.Runs, d.RuntimeConfigs, d.Contexts, d.Environment = runs, runtimeConfigs(), &attached{}, &environment{}
	})
}

// pushed is a push of number from url at pushSHA.
func (h archiveHarness) pushed(t *testing.T, number, sha, url string) (registryapi.Version, error) {
	t.Helper()
	return h.d.Modules().PushVersion(t.Context(), registryapi.PushedVersion{
		Account: h.acct, Module: h.module, Number: number, CommitSHA: sha,
		CommitMessage: "Packaged by CI", TarballURL: url, TriggeredBy: "ci", By: by(h.acct, "ci"),
	})
}

// wrapped is a tarball whose files sit under one top-level directory, as
// a forge's archive download holds them.
func wrapped(t *testing.T) []byte {
	t.Helper()
	return tarball(t, map[string]string{
		"vpc-1.0.0/main.tf":                `variable "cidr" {}` + "\n",
		"vpc-1.0.0/README.md":              "# VPC\n",
		"vpc-1.0.0/.infraweave/config.yml": "tests:\n  - name: plain\n",
	})
}

// TestAccAPushedTarballBecomesTheVersionsArchive checks that a pushed
// version fetches its tarball once, unwraps its one top-level directory
// and repacks it as the version's archive, is ACTIVE at once with the
// metadata the tarball's files describe and no test run although the
// tarball names a test case, and records the commit SHA as given and the
// tarball's URL as the commit's; and that a number another version
// holds, one that is no version, a tarball URL that is not https, has
// user information or is no URL, and a SHA that is not 40 hexadecimal
// digits are refused before any fetch.
//
// ref: decision 0014 § "Constraints"
// ref: capture C131
func TestAccAPushedTarballBecomesTheVersionsArchive(t *testing.T) {
	srv := newTarballServer(t, wrapped(t))
	h := pushHarness(t, srv, DefaultSettings())
	url := srv.URL + "/module.tar.gz"
	v, err := h.pushed(t, "0.5.0", pushSHA, url)
	if err != nil {
		t.Fatalf("PushVersion = %v", err)
	}
	got := h.state(t, v.ID)
	if got.State != version.StateActive || got.Commit.Hash != pushSHA || got.Commit.URL != url ||
		got.Commit.Message != "Packaged by CI" || got.TriggeredBy != "ci" || got.TestCount != 0 {
		t.Errorf("the version is %+v, want ACTIVE at %s from %s with no test", got, pushSHA, url)
	}
	if got.Metadata == nil || got.Metadata.Root.Readme != "# VPC\n" || len(got.Metadata.Root.Inputs) != 1 {
		t.Errorf("the version's metadata is %+v, want the tarball's README and one input", got.Metadata)
	}
	entries, _ := h.entries(t, got.ArchiveKey)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.name)
	}
	if !slices.Contains(names, "main.tf") || slices.ContainsFunc(names, func(n string) bool { return strings.HasPrefix(n, "vpc-1.0.0") }) {
		t.Errorf("the archive holds %v, want the files at its top", names)
	}
	if n := srv.gets.Load(); n != 1 {
		t.Errorf("the server served %d GETs, want 1", n)
	}
	if runs, err := h.d.ver.TestRuns(t.Context(), h.acct, h.module, v.ID); err != nil || len(runs) != 0 {
		t.Errorf("the version's test runs are %v, %v, want none", runs, err)
	}

	for name, c := range map[string]struct{ number, sha, url, pointer string }{
		"a held number":        {"0.5.0", pushSHA, url, "/version"},
		"no version":           {"banana", pushSHA, url, "/version"},
		"an http URL":          {"0.6.0", pushSHA, "http://example.com/m.tar.gz", "/tarballURL"},
		"user information":     {"0.6.0", pushSHA, "https://ci:secret@example.com/m.tar.gz", "/tarballURL"},
		"no URL":               {"0.6.0", pushSHA, "::", "/tarballURL"},
		"a short SHA":          {"0.6.0", "abc1234", url, "/commitSha"},
		"a SHA of other runes": {"0.6.0", strings.Repeat("z", 40), url, "/commitSha"},
	} {
		before := srv.gets.Load()
		_, err := h.pushed(t, c.number, c.sha, c.url)
		inv, ok := errors.AsType[*kernel.Invalid](err)
		if !ok || len(inv.Errors) != 1 || inv.Errors[0].Pointer != c.pointer || srv.gets.Load() != before {
			t.Errorf("%s: %v, want a refusal at %s before any fetch", name, err, c.pointer)
		}
	}
	if _, err := h.pushed(t, "0.6.0", "abc1234", url); err == nil ||
		!strings.Contains(err.Error(), "Commit SHA must be a valid 40 character commit SHA (abc1234)") {
		t.Errorf("a short SHA is refused with %v, want Spacelift's words", err)
	}
	if vs := h.versions(t); len(vs) != 1 {
		t.Errorf("the module has %d versions, want 1", len(vs))
	}
}

// TestAccAPushedTarballOutOfBoundsIsRefused checks that a tarball that
// cannot be fetched or read in bounds refuses the push, with no version
// and no archive, and leaves its number free for a push that can.
//
// ref: decision 0014 § "Constraints"
// ref: capture C131
func TestAccAPushedTarballOutOfBoundsIsRefused(t *testing.T) {
	settings := DefaultSettings()
	settings.Modules.MaxArchiveSize = 1 << 20
	settings.Modules.FetchTimeout = 200 * time.Millisecond
	for name, c := range map[string]struct {
		path     string
		body     []byte
		noLength bool
		want     string
	}{
		"a body over the cap":   {path: "/module.tar.gz", body: make([]byte, 1<<20+1), want: "could not read repository contents"},
		"no Content-Length":     {path: "/module.tar.gz", noLength: true, want: "could not read repository contents: tarball URL must provide Content-Length header"},
		"a slow server":         {path: "/slow", want: "could not read repository contents"},
		"no tarball":            {path: "/module.tar.gz", body: []byte("not a tarball"), want: "could not read repository contents"},
		"files at the top":      {path: "/module.tar.gz", want: "could not generate repository metadata: no module found in the root directory"},
		"a redirect to http":    {path: "/insecure", want: "could not read repository contents"},
		"a missing tarball":     {path: "/missing", want: "could not read repository contents"},
		"an unavailable server": {path: "/busy", want: "could not read repository contents"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newTarballServer(t, c.body)
			if c.body == nil {
				srv.body = tarball(t, map[string]string{"main.tf": "terraform {}\n", "README.md": "# VPC\n"})
			}
			srv.noLength = c.noLength
			h := pushHarness(t, srv, settings)
			_, err := h.pushed(t, "0.5.0", pushSHA, srv.URL+c.path)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("PushVersion = %v, want a refusal naming %q", err, c.want)
			}
			if vs := h.versions(t); len(vs) != 0 {
				t.Errorf("the module has %d versions, want none", len(vs))
			}
			srv.body, srv.noLength = wrapped(t), false
			if _, err := h.pushed(t, "0.5.0", pushSHA, srv.URL+"/module.tar.gz"); err != nil {
				t.Errorf("a push of the number again = %v", err)
			}
		})
	}
}

// TestAccAPushedTarballIsFetchedUnderTheConfiguredAuthorities checks that
// FetchClient trusts the certificate authorities its CA file names beside
// the system's, so a push from a server under them releases, and one
// built with no file refuses it before the server serves a body; and that
// a file that holds no PEM certificate fails it, naming its key.
//
// ref: decision 0014 § "Constraints"
func TestAccAPushedTarballIsFetchedUnderTheConfiguredAuthorities(t *testing.T) {
	srv := newTarballServer(t, wrapped(t))
	pemFile := filepath.Join(t.TempDir(), "ca.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(pemFile, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		file     string
		released bool
	}{
		"the server's authority": {file: pemFile, released: true},
		"the system's alone":     {},
	} {
		t.Run(name, func(t *testing.T) {
			settings := DefaultSettings()
			settings.Modules.CAFile = c.file
			client, err := FetchClient(settings)
			if err != nil {
				t.Fatalf("FetchClient = %v", err)
			}
			before := srv.gets.Load()
			h := newArchiveHarness(t, "", fstest.MapFS{}, settings, func(d *Deps) { d.Fetch = client })
			_, err = h.pushed(t, "0.5.0", pushSHA, srv.URL+"/module.tar.gz")
			if c.released != (err == nil) {
				t.Errorf("PushVersion = %v, want a release %v", err, c.released)
			}
			if !c.released && srv.gets.Load() != before {
				t.Errorf("the server served a body to a client that does not trust it")
			}
		})
	}
	notPEM := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(notPEM, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := DefaultSettings()
	settings.Modules.CAFile = notPEM
	if _, err := FetchClient(settings); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "registry.modules.ca_file") {
		t.Errorf("FetchClient of a file with no certificate = %v, want ErrConfig naming registry.modules.ca_file", err)
	}
}
