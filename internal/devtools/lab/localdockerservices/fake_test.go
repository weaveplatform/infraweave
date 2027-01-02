package localdockerservices_test

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// host stands in for Terraform and the Docker CLI: Terraform applies the
// services root by marking the owner's resources present, and Docker lists
// them while they are. Each field changes one answer.
type host struct {
	t  *testing.T
	mu sync.Mutex
	// calls are every command, as its executable's base name and args.
	calls [][]string
	// services answers the readiness probes, started at the first output.
	services *services
	// version is what terraform version reports.
	version string
	// dockerDown fails every Docker command; noDocker fails to start one.
	dockerDown, noDocker, noTerraform bool
	// fail names a command, "terraform apply" or "docker exec", that
	// exits 1.
	fail string
	// owner is the owner the state's resources are labelled with; empty
	// is the variables' owner.
	owner string
	// output replaces the services output when set.
	output map[string]any
	// outputHook, when set, makes the services output; it runs without
	// the host's lock, so it may call servicesOutput.
	outputHook func() map[string]any
	// silent makes docker version print nothing.
	silent bool
	// caFile, when set, is the base name of the Gitea CA file the output
	// names in the run's PKI directory.
	caFile string
	// lose leaves Gitea's container out of Docker's list.
	lose bool
	// remain keeps a container labelled after destroy.
	remain bool
	// applied is set while the state holds resources.
	applied bool
	// variables are the variables plan read.
	variables map[string]any
	// cluster is "with" to output a kubernetes section whatever the
	// variables, "without" to output none; empty follows
	// kubernetes_enabled.
	cluster string
	// block makes the command it names run until it is terminated.
	block   string
	started chan struct{}
}

func newHost(t *testing.T) *host {
	t.Helper()
	return &host{t: t, version: deps.Terraform.Version, started: make(chan struct{}, 1)}
}

func (h *host) platform(root string) *localdockerservices.Provisioner {
	p := localdockerservices.New(localdockerservices.Settings{Root: root, Terraform: "terraform", Docker: "docker"}, "/")
	p.Runner = h
	p.Environ = func() []string { return []string{"PATH=/bin"} }
	p.Poll = time.Millisecond
	return p
}

// root is a services root directory holding a main.tf.
func root(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte("# the services root\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (h *host) Start(s command.Spec) (command.Process, error) {
	name := filepath.Base(s.Path)
	h.mu.Lock()
	h.calls = append(h.calls, append([]string{name}, s.Args...))
	h.mu.Unlock()
	if name == "docker" && h.noDocker || name == "terraform" && h.noTerraform {
		return nil, fmt.Errorf("exec: %q: %w", name, os.ErrNotExist)
	}
	out, errOut := writer(s.Stdout), writer(s.Stderr)
	var code int
	var verb string
	if name == "docker" {
		verb = "docker " + s.Args[0]
		code = h.docker(s.Args, out)
	} else {
		args := s.Args
		if strings.HasPrefix(args[0], "-chdir=") {
			args = args[1:]
		}
		verb = "terraform " + args[0]
		code = h.terraform(args, out, errOut)
	}
	p := &process{done: make(chan struct{})}
	if h.block == verb {
		h.started <- struct{}{}
		p.err = &command.ExitError{Code: -1}
		return p, nil
	}
	if h.fail == verb {
		code = 1
	}
	if code != 0 {
		p.err = &command.ExitError{Code: code}
	}
	close(p.done)
	return p, nil
}

func (h *host) docker(args []string, out io.Writer) int {
	if h.dockerDown {
		return 1
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	switch args[0] {
	case "version":
		if !h.silent {
			_, _ = io.WriteString(out, "29.0.0\n")
		}
	case "context":
		_, _ = io.WriteString(out, "unix:///var/run/docker.sock\n")
	case "ps":
		switch {
		case h.applied && h.lose:
			_, _ = io.WriteString(out, "aaaaaaaaaaaa\nbbbbbbbbbbbb\n")
		case h.applied:
			_, _ = io.WriteString(out, "aaaaaaaaaaaa\nbbbbbbbbbbbb\ncccccccccccc\n")
		case h.remain:
			_, _ = io.WriteString(out, "aaaaaaaaaaaa\n")
		}
	case "volume", "network":
		if h.applied {
			_, _ = io.WriteString(out, args[0]+"-1\n")
		}
	}
	return 0
}

func (h *host) terraform(args []string, out, errOut io.Writer) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch args[0] {
	case "init":
		if err := recordBackend(args); err != nil {
			h.t.Error(err)
			return 1
		}
	case "version":
		_, _ = fmt.Fprintf(out, `{"terraform_version": %q}`, h.version)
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
		h.applied = true
		h.writeState(args)
	case "output":
		if h.outputHook != nil {
			h.mu.Unlock()
			value := h.outputHook()
			h.mu.Lock()
			_ = json.NewEncoder(out).Encode(value)
			break
		}
		_ = json.NewEncoder(out).Encode(h.servicesOutput())
	case "state":
		if h.applied {
			_, _ = io.WriteString(out, "docker_container.service[\"postgres\"]\ndocker_network.suite\n")
		}
	case "show":
		_ = json.NewEncoder(out).Encode(map[string]any{"values": map[string]any{"root_module": map[string]any{
			"resources": []any{map[string]any{"mode": "managed", "type": "docker_network", "values": map[string]any{
				"labels": []any{map[string]any{"label": journal.OwnerLabel, "value": h.stateOwner()}},
			}}},
		}}})
	case "destroy":
		h.applied = false
		_, _ = io.WriteString(errOut, "Destroy complete!\n")
	}
	return 0
}

// writeState writes the local backend's state file beside the plan, as
// an apply does.
func (h *host) writeState(args []string) {
	plan := args[len(args)-1]
	if err := os.WriteFile(filepath.Join(filepath.Dir(plan), terraform.StateFile), []byte("{}"), 0o600); err != nil {
		h.t.Error(err)
	}
}

func (h *host) stateOwner() string {
	if h.owner != "" {
		return h.owner
	}
	owner, _ := h.variables["owner"].(string)
	return owner
}

func (h *host) servicesOutput() map[string]any {
	if h.output != nil {
		return h.output
	}
	owner, _ := h.variables["owner"].(string)
	suite, _ := h.variables["capability_profile"].(string)
	directory, _ := h.variables["pki_directory"].(string)
	objectStore, gitea := "http://127.0.0.1:1", "https://127.0.0.1:1"
	ca := pki.CA
	if h.caFile != "" {
		ca = h.caFile
	}
	if h.services != nil {
		objectStore, gitea = h.services.start(h.t, directory)
	}
	out := map[string]any{
		"schema": 1, "owner": owner, "capabilityProfile": suite,
		"postgres":    map[string]any{"container": strings.Repeat("a", 64), "dsn": "postgres://infraweave:infraweave@127.0.0.1:5432/infraweave?sslmode=disable"},
		"objectstore": map[string]any{"container": strings.Repeat("b", 64), "endpoint": objectStore},
		"gitea":       map[string]any{"container": strings.Repeat("c", 64), "url": gitea, "caFile": filepath.Join(directory, ca)},
	}
	if dex, ok := h.variables["dex"].(map[string]any); ok {
		out["dex"] = map[string]any{"container": strings.Repeat("e", 64), "endpoint": "https://127.0.0.1:5556", "issuer": dex["issuer"]}
	}
	if server, ok := h.variables["server"].(map[string]any); ok {
		out["server"] = map[string]any{"container": strings.Repeat("f", 64), "image": server["image"]}
		out["gitea"].(map[string]any)["networkUrl"] = "https://gitea:3000"
	}
	if enabled, _ := h.variables["kubernetes_enabled"].(bool); h.cluster == "with" || enabled && h.cluster != "without" {
		out["kubernetes"] = map[string]any{
			"container": strings.Repeat("d", 64), "endpoint": "https://127.0.0.1:6443",
			"namespace": deployment.KubernetesNamespace(owner), "kubeconfig": filepath.Join(directory, "kubernetes.json"),
		}
	}
	return out
}

// verbs are the commands that ran, each its executable and first
// argument after -chdir.
func (h *host) verbs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, 0, len(h.calls))
	for _, c := range h.calls {
		args := c[1:]
		if len(args) > 0 && strings.HasPrefix(args[0], "-chdir=") {
			args = args[1:]
		}
		out = append(out, c[0]+" "+args[0])
	}
	return out
}

func (h *host) ran(verb string) bool { return slices.Contains(h.verbs(), verb) }

func writer(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// recordBackend records, for an init, the local backend at the path its
// -backend-config names in the stage's data directory, as Terraform does
// for the services root, which declares backend "local".
func recordBackend(args []string) error {
	path := flagValue(args, "backend-config=path")
	data := filepath.Join(filepath.Dir(path), terraform.DataDirectory)
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]any{"backend": map[string]any{"type": "local", "config": map[string]string{"path": path}}})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(data, terraform.BackendFile), raw, 0o600)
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
	once sync.Once
}

func (p *process) Done() <-chan struct{} { return p.done }
func (p *process) Wait() error           { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error {
	p.once.Do(func() {
		select {
		case <-p.done:
		default:
			close(p.done)
		}
	})
	return nil
}

// services are the object store and Gitea readiness endpoints: each path
// answers the statuses of answers in turn, then the last one, and
// "disconnect" closes the connection without an answer.
type services struct {
	answers []string
	// onProbe, when set, runs at each probe.
	onProbe  func()
	mu       sync.Mutex
	attempts map[string]int
}

func (s *services) handler() http.Handler {
	r := chi.NewRouter()
	r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
		s.mu.Lock()
		if s.attempts == nil {
			s.attempts = map[string]int{}
		}
		n := s.attempts[req.URL.Path]
		s.attempts[req.URL.Path]++
		s.mu.Unlock()
		if s.onProbe != nil {
			s.onProbe()
		}
		answer := s.answers[min(n, len(s.answers)-1)]
		if answer == "disconnect" {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		var code int
		_, _ = fmt.Sscan(answer, &code)
		w.WriteHeader(code)
	})
	return r
}

// start serves the object store over HTTP and Gitea over HTTPS with the
// run's TLS fixture, and returns their base URLs.
func (s *services) start(t *testing.T, directory string) (string, string) {
	t.Helper()
	plain := httptest.NewServer(s.handler())
	t.Cleanup(plain.Close)
	cert, err := tls.LoadX509KeyPair(filepath.Join(directory, pki.Certificate), filepath.Join(directory, pki.Key))
	if err != nil {
		t.Fatal(err)
	}
	secure := httptest.NewUnstartedServer(s.handler())
	secure.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	secure.StartTLS()
	t.Cleanup(secure.Close)
	_, port, _ := net.SplitHostPort(secure.Listener.Addr().String())
	return plain.URL, "https://127.0.0.1:" + port
}

func (s *services) counts() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.attempts)
}

func readJSON(t *testing.T, file string, out any) {
	t.Helper()
	raw, err := repofiles.Read(t, file)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatal(err)
	}
}
