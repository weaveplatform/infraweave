package bitbucketdatacenter_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/bitbucketdatacenter"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/hostedvcsproviderstest"
)

// fake is the Bitbucket Data Center container's API for the root's project.
type fake struct {
	hostedvcsproviderstest.Store
	router chi.Router
	// state is what /status answers.
	state string
}

func newFake() *fake {
	f := &fake{router: chi.NewRouter(), state: "RUNNING"}
	f.router.Get("/status", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"state":"` + f.state + `"}`))
	})
	f.router.Route("/rest/api/1.0/projects/LAB/repos/{name}", func(r chi.Router) {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if user, password, ok := r.BasicAuth(); !ok || user != "admin" || password == "" {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			if !f.Has(chi.URLParam(r, "name")) {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		})
		r.Delete("/", func(w http.ResponseWriter, r *http.Request) {
			if !f.Delete(chi.URLParam(r, "name")) {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusAccepted)
		})
	})
	return f
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.URL.Path = strings.TrimSuffix(r.URL.Path, "/")
	f.router.ServeHTTP(w, r)
}

func TestUnitBitbucketDCPassesTheProviderContract(t *testing.T) {
	hostedvcsproviderstest.Run(t, hostedvcsproviderstest.Contract{
		New: func(api string) hostedvcsproviders.Provider {
			return bitbucketdatacenter.Provider{Host: api, Image: "atlassian/bitbucket:pinned"}
		},
		API: func() hostedvcsproviderstest.API { return newFake() },
		Env: func(string) map[string]string { return map[string]string{bitbucketdatacenter.EnvLicense: "licence"} },
	})
}

// docker answers every docker call.
type docker struct{ specs []command.Spec }

func (d *docker) Start(s command.Spec) (command.Process, error) {
	d.specs = append(d.specs, s)
	p := &process{done: make(chan struct{})}
	close(p.done)
	return p, nil
}

type process struct{ done chan struct{} }

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { return nil }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

func host(t *testing.T, server *httptest.Server, d *docker) hostedvcsproviders.Host {
	t.Helper()
	bundle := filepath.Join(t.TempDir(), "roots.pem")
	if err := os.WriteFile(bundle, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"LAB_CA_BUNDLE": bundle, bitbucketdatacenter.EnvLicense: "licence-text"}
	return hostedvcsproviders.Host{
		Getenv: func(k string) string { return env[k] }, Directory: t.TempDir(), Owner: "iw-lab-bbdc", Docker: "docker",
		Commands: d, Client: server.Client(), Now: time.Now,
		Wait:   func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		Secret: func(string) {},
	}
}

func TestUnitBitbucketDCKeepsItsLicenceAndPasswordsOutOfTheArguments(t *testing.T) {
	server := httptest.NewServer(newFake())
	t.Cleanup(server.Close)
	d := &docker{}
	h := host(t, server, d)
	p := bitbucketdatacenter.Provider{Host: server.URL}
	if err := p.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	env, err := p.Environment(h)
	if err != nil || env["SEED_USER"] != "admin" || len(env["TF_VAR_admin_password"]) != 48 {
		t.Fatalf("environment %v, %v", env, err)
	}
	run := d.specs[0]
	args := strings.Join(run.Args, " ")
	if strings.Contains(args, "licence-text") || strings.Contains(args, env["TF_VAR_admin_password"]) {
		t.Errorf("docker run carries a secret in its arguments: %s", args)
	}
	if !strings.Contains(strings.Join(run.Env, "\n"), "SETUP_LICENSE=licence-text") {
		t.Error("docker run lacks the licence in its environment")
	}
	if !strings.Contains(args, "SERVER_SSL_KEY_STORE_TYPE=PKCS12") {
		t.Errorf("docker run %s", args)
	}
	got, err := p.TestEnv(h, map[string]string{"namespace": "PROJECT", "repository": "a", "other": "b", "host": server.URL, "user": "x", "token": "y"})
	if err != nil || got[hostedvcsproviders.EnvTestHost] != server.URL {
		t.Errorf("TestEnv = %v, %v", got, err)
	}
}

func TestUnitBitbucketDCNamesWhyItDidNotStart(t *testing.T) {
	f := newFake()
	f.state = "STARTING"
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	h := host(t, server, &docker{})
	err := bitbucketdatacenter.Provider{Host: server.URL}.Start(t.Context(), h)
	if !errors.Is(err, bitbucketdatacenter.ErrStart) || !strings.Contains(err.Error(), "state STARTING") {
		t.Errorf("a Bitbucket that never runs = %v", err)
	}
	if _, err := (bitbucketdatacenter.Provider{}).Environment(hostedvcsproviders.Host{Directory: t.TempDir()}); !errors.Is(err, bitbucketdatacenter.ErrStart) {
		t.Errorf("an environment without a password = %v", err)
	}
	if _, err := (bitbucketdatacenter.Provider{}).Remaining(
		t.Context(),
		hostedvcsproviders.Host{Directory: t.TempDir()},
		hostedvcsproviders.Readback{},
	); !errors.Is(
		err,
		bitbucketdatacenter.ErrStart,
	) {
		t.Errorf("a readback without a password = %v", err)
	}
}

func TestUnitBitbucketDCNamesWhatItCannotPrepare(t *testing.T) {
	server := httptest.NewServer(newFake())
	t.Cleanup(server.Close)
	for _, spoil := range []string{"bitbucket-pki", "bitbucket-bundle.pem", "bitbucket.json", "lab.p12", "mount"} {
		h := host(t, server, &docker{})
		if err := os.Mkdir(filepath.Join(h.Directory, spoil), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := (bitbucketdatacenter.Provider{Host: server.URL}).Start(t.Context(), h); err == nil {
			t.Errorf("%s: Start passed", spoil)
		}
	}
	h := host(t, server, &docker{})
	if err := os.Remove(h.Getenv("LAB_CA_BUNDLE")); err != nil {
		t.Fatal(err)
	}
	if err := (bitbucketdatacenter.Provider{Host: server.URL}).Start(t.Context(), h); !errors.Is(err, hostedvcsproviders.ErrContainer) {
		t.Errorf("no system roots = %v", err)
	}
}

func TestUnitBitbucketDCReadsBackThroughItsOwnCA(t *testing.T) {
	server := httptest.NewServer(newFake())
	t.Cleanup(server.Close)
	h := host(t, server, &docker{})
	if err := (bitbucketdatacenter.Provider{Host: server.URL}).Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	env, err := bitbucketdatacenter.Provider{}.Environment(h)
	if err != nil || env["TF_VAR_host"] != bitbucketdatacenter.Host {
		t.Errorf("the default host %v, %v", env, err)
	}
	h.Client = nil
	if err := os.Remove(env[hostedvcsproviders.EnvTestCAFile]); err != nil {
		t.Fatal(err)
	}
	if _, err := (bitbucketdatacenter.Provider{}).Remaining(t.Context(), h, hostedvcsproviders.Readback{}); !errors.Is(err, hostedvcsproviders.ErrContainer) {
		t.Errorf("a readback without the CA = %v", err)
	}
	if err := (bitbucketdatacenter.Provider{}).Check(t.Context(), h); err != nil {
		t.Error(err)
	}
}

func TestUnitBitbucketDCWaitsThroughAnswersThatAreNotReady(t *testing.T) {
	closed := httptest.NewServer(newFake())
	h := host(t, closed, &docker{})
	closed.Close()
	if err := (bitbucketdatacenter.Provider{Host: closed.URL}).Start(
		t.Context(),
		h,
	); !errors.Is(err, bitbucketdatacenter.ErrStart) ||
		!strings.Contains(err.Error(), "the connection failed") {
		t.Errorf("a Bitbucket that never answers = %v", err)
	}
	missing := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(missing.Close)
	h = host(t, missing, &docker{})
	if err := (bitbucketdatacenter.Provider{Host: missing.URL}).Start(t.Context(), h); !errors.Is(err, bitbucketdatacenter.ErrStart) || !strings.Contains(err.Error(), "HTTP 404") {
		t.Errorf("a Bitbucket without /status = %v", err)
	}
}
