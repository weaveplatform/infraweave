package gitlab_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/gitlab"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/hostedvcsproviderstest"
)

// fake is the GitLab container's API for the root's group. A delete marks
// a project for deletion, into the Store's bin, and renames it, so its
// path no longer answers; a delete of a marked project, by its id, with
// permanently_remove and the renamed path as full_path, removes it for
// good, and any other permanent delete answers 400, as GitLab does.
type fake struct {
	hostedvcsproviderstest.Store
	router chi.Router
	// starting answers the sign-in page 502 until it is cleared.
	starting int

	mu  sync.Mutex
	ids []string
}

// Destroy removes the project called name for good, as the root's
// permanently_delete_on_destroy does.
func (f *fake) Destroy(name string) {
	f.Delete(name)
	f.Purge(name)
}

// id is the project id of name.
func (f *fake) id(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := slices.Index(f.ids, name); i >= 0 {
		return i + 1
	}
	f.ids = append(f.ids, name)
	return len(f.ids)
}

// named is the project an id or a path in the root's group names, and
// whether it was named by its id.
func (f *fake) named(r *http.Request) (string, bool) {
	ref := strings.TrimPrefix(r.URL.Path, "/api/v4/projects/")
	if n, err := strconv.Atoi(ref); err == nil {
		f.mu.Lock()
		defer f.mu.Unlock()
		if n < 1 || n > len(f.ids) {
			return "", true
		}
		return f.ids[n-1], true
	}
	return strings.TrimPrefix(ref, "lab/"), false
}

// marked is the path GitLab renames a project marked for deletion to.
func (f *fake) marked(name string) string {
	return "lab/" + name + "-deletion_scheduled-" + strconv.Itoa(f.id(name))
}

func newFake() *fake {
	f := &fake{Store: hostedvcsproviderstest.Store{Bin: true}, router: chi.NewRouter()}
	// Rails serves the sign-in page as HTML alone: a request for JSON is
	// 404, however ready GitLab is.
	f.router.Get("/users/sign_in", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "text/html" {
			http.NotFound(w, r)
			return
		}
		if f.starting > 0 {
			f.starting--
			w.WriteHeader(http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	f.router.Get("/api/v4/projects/*", func(w http.ResponseWriter, r *http.Request) {
		name, byID := f.named(r)
		path := "lab/" + name
		switch {
		case r.Header.Get("PRIVATE-TOKEN") == "" || name == "":
			http.NotFound(w, r)
			return
		case f.Has(name):
		case byID && slices.Contains(f.Binned(), name):
			path = f.marked(name)
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": f.id(name), "path_with_namespace": path})
	})
	f.router.Delete("/api/v4/projects/*", func(w http.ResponseWriter, r *http.Request) {
		name, byID := f.named(r)
		q := r.URL.Query()
		switch {
		case name == "":
			http.NotFound(w, r)
		case q.Get("permanently_remove") == "":
			if !f.Delete(name) {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusAccepted)
		case q.Get("permanently_remove") == "true" && byID && q.Get("full_path") == f.marked(name) && f.Purge(name):
			w.WriteHeader(http.StatusAccepted)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	return f
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) { f.router.ServeHTTP(w, r) }

func TestUnitGitLabPassesTheProviderContract(t *testing.T) {
	hostedvcsproviderstest.Run(t, hostedvcsproviderstest.Contract{
		New: func(api string) hostedvcsproviders.Provider {
			return gitlab.Provider{Host: api, Image: "gitlab/gitlab-ce:pinned"}
		},
		API: func() hostedvcsproviderstest.API { return newFake() },
		Env: func(string) map[string]string { return map[string]string{} },
	})
}

// docker answers every docker call, exiting with code, or with 1 for a
// call whose arguments contain failing. It calls called with each call's
// arguments.
type docker struct {
	code    int
	failing string
	// output is what a failing call writes to its standard output.
	output string
	called func(args []string)
	specs  []command.Spec
}

func (d *docker) Start(s command.Spec) (command.Process, error) {
	d.specs = append(d.specs, s)
	if d.called != nil {
		d.called(s.Args)
	}
	p := &process{done: make(chan struct{})}
	if d.failing != "" && slices.Contains(s.Args, d.failing) {
		p.err = &command.ExitError{Code: 1}
		if s.Stdout != nil {
			_, _ = s.Stdout.Write([]byte(d.output))
		}
	}
	if d.code != 0 {
		p.err = &command.ExitError{Code: d.code}
	}
	close(p.done)
	return p, nil
}

type process struct {
	done chan struct{}
	err  error
}

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

func host(t *testing.T, server *httptest.Server, d *docker) hostedvcsproviders.Host {
	t.Helper()
	bundle := filepath.Join(t.TempDir(), "roots.pem")
	if err := os.WriteFile(bundle, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return hostedvcsproviders.Host{
		Getenv: func(k string) string {
			if k == "LAB_CA_BUNDLE" {
				return bundle
			}
			return ""
		},
		Directory: t.TempDir(), Owner: "iw-lab-gitlab", Docker: "docker", Commands: d, Client: server.Client(), Now: time.Now,
		Wait: func(ctx context.Context, _ time.Duration) error { return ctx.Err() }, Secret: func(string) {},
	}
}

func TestUnitGitLabWaitsForItsSignInPageAndKeepsItsTokenOutOfTheArguments(t *testing.T) {
	f := newFake()
	f.starting = 3
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	d := &docker{}
	h := host(t, server, d)
	p := gitlab.Provider{Host: server.URL}
	if err := p.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	env, err := p.Environment(h)
	if err != nil || len(env["GITLAB_TOKEN"]) != 20 || env["SEED_USER"] != "oauth2" {
		t.Fatalf("environment %v, %v", env, err)
	}
	for _, s := range d.specs {
		if strings.Contains(strings.Join(s.Args, " "), env["GITLAB_TOKEN"]) {
			t.Errorf("docker %s carries the token in its arguments", s.Args[0])
		}
	}
	if run := d.specs[0]; run.Args[0] != "run" || !strings.Contains(strings.Join(run.Args, " "), "--label io.infraweave.lab.owner=iw-lab-gitlab") {
		t.Errorf("docker run %v", run.Args)
	}
	grant := d.specs[1]
	if !slices.Contains(grant.Args, "runner") || !strings.Contains(strings.Join(grant.Env, "\n"), "LAB_TOKEN="+env["GITLAB_TOKEN"]) {
		t.Errorf("the token's exec %v", grant.Args)
	}
}

func TestUnitGitLabRestartsPumaAndSidekiqAfterTheGrantAndWaitsForThem(t *testing.T) {
	f := newFake()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	var calls []string
	d := &docker{called: func(args []string) {
		calls = append(calls, strings.Join(args, " "))
		if slices.Contains(args, "gitlab-ctl") {
			f.starting = 2
		}
	}}
	if err := (gitlab.Provider{Host: server.URL}).Start(t.Context(), host(t, server, d)); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 4 || !strings.HasPrefix(calls[0], "run ") ||
		!strings.Contains(calls[1], "gitlab-rails runner ApplicationSetting.current.update!(allow_local_requests_from_web_hooks_and_services: true)") ||
		calls[2] != "exec iw-lab-gitlab-gitlab gitlab-ctl restart puma" ||
		calls[3] != "exec iw-lab-gitlab-gitlab gitlab-ctl restart sidekiq" {
		t.Errorf("Start's docker calls are not run, grant, restart Puma, restart Sidekiq:\n%s", strings.Join(calls, "\n"))
	}
	if f.starting != 0 {
		t.Errorf("Start returned before the restarted Puma answered the sign-in page")
	}
	for _, e := range d.specs[0].Env {
		if strings.Contains(e, "application_settings_cache_seconds") {
			t.Errorf("the container's GitLab configuration sets the settings cache: %s", e)
		}
	}
}

func TestUnitGitLabNamesAGrantOrRestartThatFails(t *testing.T) {
	server := httptest.NewServer(newFake())
	t.Cleanup(server.Close)
	for _, failing := range []string{"runner", "gitlab-ctl"} {
		err := gitlab.Provider{Host: server.URL}.Start(t.Context(), host(t, server, &docker{failing: failing}))
		if !errors.Is(err, hostedvcsproviders.ErrContainer) {
			t.Errorf("a docker exec of %s that fails = %v", failing, err)
		}
	}
}

func TestUnitGitLabNamesWhyItDidNotStart(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	h := host(t, server, &docker{})
	err := gitlab.Provider{Host: server.URL}.Start(t.Context(), h)
	if !errors.Is(err, gitlab.ErrStart) || !strings.Contains(err.Error(), "HTTP 404") {
		t.Errorf("a sign-in page that never answers = %v", err)
	}
	if _, err := (gitlab.Provider{}).Environment(hostedvcsproviders.Host{Directory: t.TempDir()}); !errors.Is(err, gitlab.ErrStart) {
		t.Errorf("an environment without a token = %v", err)
	}
	failing := host(t, server, &docker{code: 1})
	if err := (gitlab.Provider{Host: server.URL}).Start(t.Context(), failing); !errors.Is(err, hostedvcsproviders.ErrContainer) {
		t.Errorf("a docker run that fails = %v", err)
	}
}

func TestUnitGitLabNamesWhatItCannotPrepare(t *testing.T) {
	server := httptest.NewServer(newFake())
	t.Cleanup(server.Close)
	for name, spoil := range map[string]func(h *hostedvcsproviders.Host) string{
		"pki":    func(h *hostedvcsproviders.Host) string { return filepath.Join(h.Directory, "gitlab-pki") },
		"token":  func(h *hostedvcsproviders.Host) string { return filepath.Join(h.Directory, "gitlab-token.json") },
		"mount":  func(h *hostedvcsproviders.Host) string { return filepath.Join(h.Directory, "mount") },
		"bundle": func(h *hostedvcsproviders.Host) string { return filepath.Join(h.Directory, "gitlab-bundle.pem") },
	} {
		h := host(t, server, &docker{})
		if err := os.Mkdir(spoil(&h), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := (gitlab.Provider{Host: server.URL}).Start(t.Context(), h); err == nil {
			t.Errorf("%s: Start passed", name)
		}
	}
	h := host(t, server, &docker{})
	bundle := h.Getenv("LAB_CA_BUNDLE")
	if err := os.Remove(bundle); err != nil {
		t.Fatal(err)
	}
	if err := (gitlab.Provider{Host: server.URL}).Start(t.Context(), h); !errors.Is(err, hostedvcsproviders.ErrContainer) {
		t.Errorf("no system roots = %v", err)
	}
}

func TestUnitGitLabReadsBackThroughItsOwnCA(t *testing.T) {
	server := httptest.NewServer(newFake())
	t.Cleanup(server.Close)
	h := host(t, server, &docker{})
	if err := (gitlab.Provider{Host: server.URL}).Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	env, err := gitlab.Provider{}.Environment(h)
	if err != nil || env["TF_VAR_host"] != gitlab.Host {
		t.Errorf("the default host %v, %v", env, err)
	}
	if _, err := (gitlab.Provider{}).Remaining(t.Context(), hostedvcsproviders.Host{Directory: t.TempDir()}, hostedvcsproviders.Readback{}); !errors.Is(err, gitlab.ErrStart) {
		t.Errorf("a readback without a token = %v", err)
	}
	h.Client = nil
	if err := os.Remove(env[hostedvcsproviders.EnvTestCAFile]); err != nil {
		t.Fatal(err)
	}
	if _, err := (gitlab.Provider{}).Remaining(t.Context(), h, hostedvcsproviders.Readback{}); !errors.Is(err, hostedvcsproviders.ErrContainer) {
		t.Errorf("a readback without the CA = %v", err)
	}
	if err := (gitlab.Provider{}).Start(t.Context(), h); err == nil {
		t.Error("a second start in one directory passed")
	}
}

func TestUnitGitLabWaitsThroughAConnectionThatFails(t *testing.T) {
	server := httptest.NewServer(newFake())
	h := host(t, server, &docker{})
	server.Close()
	err := gitlab.Provider{Host: server.URL}.Start(t.Context(), h)
	if !errors.Is(err, gitlab.ErrStart) || !strings.Contains(err.Error(), "the connection failed") {
		t.Errorf("a GitLab that never answers = %v", err)
	}
}

func TestUnitGitLabNamesItsContainerForTheTests(t *testing.T) {
	server := httptest.NewServer(newFake())
	t.Cleanup(server.Close)
	h := host(t, server, &docker{})
	env, err := gitlab.Provider{}.TestEnv(h, map[string]string{"namespace": "group", "repository": "a", "other": "b", "host": "https://gitlab.example", "token": "t"})
	if err != nil || env[hostedvcsproviders.EnvTestContainer] != "iw-lab-gitlab-gitlab" {
		t.Fatalf("environment %v, %v", env, err)
	}
}

func TestUnitGitLabGoesOnToTheSignInPageWhenARestartTimesOut(t *testing.T) {
	f := newFake()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	d := &docker{failing: "puma", output: "timeout: run: puma: (pid 4321) 31s, got TERM\n"}
	if err := (gitlab.Provider{Host: server.URL}).Start(t.Context(), host(t, server, d)); err != nil {
		t.Fatalf("a restart whose wait timed out failed Start: %v", err)
	}
	last := d.specs[len(d.specs)-1]
	if !slices.Contains(last.Args, "sidekiq") {
		t.Errorf("Start stopped after the timed-out restart; last call %v", last.Args)
	}
}

func TestUnitGitLabRefusesARestartThatFailsForAnotherReason(t *testing.T) {
	server := httptest.NewServer(newFake())
	t.Cleanup(server.Close)
	d := &docker{failing: "puma", output: "fail: puma: runsv not running\n"}
	err := gitlab.Provider{Host: server.URL}.Start(t.Context(), host(t, server, d))
	if !errors.Is(err, hostedvcsproviders.ErrContainer) || !strings.Contains(err.Error(), "runsv not running") {
		t.Errorf("a restart that fails without a timeout = %v", err)
	}
}
