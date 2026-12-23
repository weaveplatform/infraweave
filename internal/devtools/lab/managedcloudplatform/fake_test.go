package managedcloudplatform

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// events records, in order, what the stand-in tunnel and the stand-in
// Terraform did, so a test can read which came first.
type events struct {
	mu   sync.Mutex
	list []string
}

func (e *events) add(event string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list = append(e.list, event)
}

func (e *events) index(event string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, v := range e.list {
		if v == event {
			return i
		}
	}
	return -1
}

// standIn is the stand-in tunnel: an HTTPS listener on loopback that
// forwards to the origin Open names, as cloudflared forwards to its
// origin, its URL the tunnel's public URL.
type standIn struct {
	server *httptest.Server
	origin atomic.Pointer[url.URL]
	events *events
	fail   error
	// unreached is how many of the first tunnels carry no request.
	unreached int
	tunnels   int
	opened    string
	stopped   atomic.Bool
}

func newStandIn(t *testing.T, e *events) *standIn {
	t.Helper()
	s := &standIn{events: e}
	forward := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(s.origin.Load()) }}
	s.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.origin.Load() == nil || s.stopped.Load() {
			http.Error(w, "the tunnel is closed", http.StatusBadGateway)
			return
		}
		forward.ServeHTTP(w, r)
	}))
	t.Cleanup(s.server.Close)
	return s
}

func (s *standIn) Open(_ context.Context, directory, origin string) (string, func(context.Context) error, error) {
	if s.events != nil {
		s.events.add("tunnel open")
	}
	if s.fail != nil {
		return "", nil, s.fail
	}
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		return "", nil, fmt.Errorf("the session directory %s: %w", directory, err)
	}
	u, err := url.Parse(origin)
	if err != nil {
		return "", nil, err
	}
	s.origin.Store(u)
	s.opened = origin
	s.tunnels++
	s.stopped.Store(false)
	return s.server.URL, func(context.Context) error {
		if s.events != nil {
			s.events.add("tunnel stop")
		}
		s.stopped.Store(true)
		return nil
	}, nil
}

// resolved is a resolver that knows every name.
type resolved struct{}

func (resolved) Name() string { return "a stand-in resolver" }
func (resolved) Resolves(context.Context, string) (bool, string, error) {
	return true, "NOERROR", nil
}

// reached proves the stand-in tunnel as tunnel.Reach does, unless the
// tunnel is one of the unreached.
func (s *standIn) reached(ctx context.Context, public string, serve func(http.Handler)) error {
	if s.tunnels <= s.unreached {
		return tunnel.ErrUnreachable
	}
	return tunnel.Reach{
		Resolvers: []tunnel.Resolver{resolved{}}, Client: s.server.Client(), Bound: time.Second, Poll: 10 * time.Millisecond,
	}.ProveServed(ctx, public, serve) //nolint:wrapcheck // the stand-in adds nothing
}

// host stands in for Terraform and the Docker CLI on the services root:
// Terraform's plan reads the variables, and its output names a fake
// object store, Gitea and Dex served on loopback with the run's PKI. Every
// Docker command succeeds and lists nothing.
type host struct {
	t      *testing.T
	events *events
	mu     sync.Mutex
	// variables are the variables plan read.
	variables map[string]any
	// fail names a Terraform verb, such as "apply", that exits 1.
	fail string
	// dex answers Dex's discovery document; nil names the issuer the
	// variables set.
	dex http.HandlerFunc
	// server adds a server section to the output.
	server bool
}

func newHost(t *testing.T, e *events) *host {
	t.Helper()
	return &host{t: t, events: e}
}

func (h *host) Start(s command.Spec) (command.Process, error) {
	code := 0
	if filepath.Base(s.Path) == "terraform" {
		code = h.terraform(s.Args, writer(s.Stdout), writer(s.Stderr))
	}
	p := &process{done: make(chan struct{})}
	if code != 0 {
		p.err = &command.ExitError{Code: code}
	}
	close(p.done)
	return p, nil
}

func (h *host) terraform(args []string, out, errOut io.Writer) int {
	if strings.HasPrefix(args[0], "-chdir=") {
		args = args[1:]
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.events != nil {
		h.events.add("terraform " + args[0])
	}
	if h.fail == args[0] {
		_, _ = io.WriteString(errOut, "Error: the stand-in Terraform fails\n")
		return 1
	}
	switch args[0] {
	case "init":
		path := flagValue(args, "backend-config=path")
		data := filepath.Join(filepath.Dir(path), terraform.DataDirectory)
		raw, _ := json.Marshal(map[string]any{"backend": map[string]any{"type": "local", "config": map[string]string{"path": path}}})
		if err := os.MkdirAll(data, 0o700); err != nil || os.WriteFile(filepath.Join(data, terraform.BackendFile), raw, 0o600) != nil {
			h.t.Error("init could not record its backend")
			return 1
		}
	case "plan":
		raw, err := repofiles.Read(h.t, flagValue(args, "var-file"))
		if err != nil || json.Unmarshal(raw, &h.variables) != nil {
			h.t.Errorf("plan read no variables: %v", err)
			return 1
		}
		if err := os.WriteFile(flagValue(args, "out"), []byte("plan"), 0o600); err != nil {
			h.t.Error(err)
			return 1
		}
	case "apply":
		plan := args[len(args)-1]
		if err := os.WriteFile(filepath.Join(filepath.Dir(plan), terraform.StateFile), []byte("{}"), 0o600); err != nil {
			h.t.Error(err)
			return 1
		}
	case "output":
		_ = json.NewEncoder(out).Encode(h.output())
	}
	return 0
}

// output is the services root's output for the variables plan read, its
// services served on loopback.
func (h *host) output() map[string]any {
	owner, _ := h.variables["owner"].(string)
	profile, _ := h.variables["capability_profile"].(string)
	directory, _ := h.variables["pki_directory"].(string)
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	store := chi.NewRouter()
	store.Get(deps.ObjectStoreReady, ok)
	plain := httptest.NewServer(store)
	h.t.Cleanup(plain.Close)
	gitea := chi.NewRouter()
	gitea.Get("/api/healthz", ok)
	out := map[string]any{
		"schema": 1, "owner": owner, "capabilityProfile": profile,
		"postgres":    map[string]any{"container": strings.Repeat("a", 64), "dsn": "postgres://infraweave:infraweave@127.0.0.1:5432/infraweave?sslmode=disable"},
		"objectstore": map[string]any{"container": strings.Repeat("b", 64), "endpoint": plain.URL},
		"gitea": map[string]any{
			"container": strings.Repeat("c", 64), "url": h.serveTLS(directory, pki.Certificate, pki.Key, gitea),
			"caFile": filepath.Join(directory, pki.CA),
		},
	}
	if dex, ok := h.variables["dex"].(map[string]any); ok {
		issuer, _ := dex["issuer"].(string)
		answer := h.dex
		if answer == nil {
			answer = func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer})
			}
		}
		r := chi.NewRouter()
		r.Get(discoveryPath, answer)
		out["dex"] = map[string]any{
			"container": strings.Repeat("e", 64), "issuer": issuer,
			"endpoint": h.serveTLS(directory, pki.CertificateOf(pki.Dex), pki.KeyOf(pki.Dex), r),
		}
	}
	if h.server {
		out["server"] = map[string]any{"container": strings.Repeat("f", 64), "image": "sha256:" + strings.Repeat("0", 64)}
	}
	return out
}

// serveTLS serves handler on loopback under the certificate the run's CA
// signs, and returns its origin.
func (h *host) serveTLS(directory, certFile, keyFile string, handler http.Handler) string {
	cert, err := tls.LoadX509KeyPair(filepath.Join(directory, certFile), filepath.Join(directory, keyFile))
	if err != nil {
		h.t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(handler)
	s.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	s.StartTLS()
	h.t.Cleanup(s.Close)
	return "https://" + s.Listener.Addr().String()
}

func writer(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

func flagValue(args []string, name string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "-"+name+"="); ok {
			return v
		}
	}
	return ""
}

type process struct {
	done chan struct{}
	err  error
}

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

// sharedSecrets is the credentials of one real generation, hashed once per
// test binary. The PBKDF2 and bcrypt work is the dominant cost of a hosting
// under the race detector, and a test that asserts nothing about the hashes
// gains nothing from repeating it.
var sharedSecrets = sync.OnceValues(newSecrets)

// reusedSecrets is generateSecrets with the credentials of sharedSecrets:
// it writes them to directory's SecretsFile as generateSecrets does,
// refusing a file already there. Platforms and controls built by the test
// helpers use it; a test that asserts on the hashes drives generateSecrets.
func reusedSecrets(directory string) (Secrets, error) {
	s, err := sharedSecrets()
	if err != nil {
		return Secrets{}, err
	}
	if err := writeSecrets(directory, s); err != nil {
		return Secrets{}, err
	}
	return s, nil
}

// platform is a Platform on the stand-ins, its waits shortened.
func platform(h *host, s *standIn) *Platform {
	return &Platform{
		secrets: reusedSecrets,
		// The stand-in Terraform never reads the services root.
		Root: "/", Terraform: "terraform", Docker: "docker", Commands: h,
		Environ: func() []string { return []string{"PATH=/bin", "DOCKER_HOST=unix:///var/run/docker.sock"} },
		Tunnel:  s, Reached: s.reached, Client: s.server.Client(), DiscoveryBound: time.Second, Poll: 10 * time.Millisecond,
	}
}

// cloudRun is a run of a cloud hosting environment's capability profile.
func cloudRun(t *testing.T) testinfrastructure.Run {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.ByID("aws/cross-cloud-workers")
	if err != nil {
		t.Fatal(err)
	}
	return testinfrastructure.Run{Suite: s, Directory: t.TempDir(), Owner: journal.NewOwner()}
}
