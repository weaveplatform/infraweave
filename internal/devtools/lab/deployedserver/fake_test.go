package deployedserver

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// host stands in for go and the Docker CLI: go build writes the binary,
// git, docker buildx bake and docker image inspect answer as a bake of
// the server-cover target does, docker port names the upstream the
// test serves, and docker cp writes the coverage the server would.
type host struct {
	t  *testing.T
	mu sync.Mutex
	// calls are every command as its executable's base name and args, and
	// env the environment of each go command.
	calls [][]string
	env   [][]string
	// arch is what docker info reports.
	arch string
	// fail names a verb, such as "go build" or "docker stop", that exits 1.
	fail string
	// upstream is the address docker port answers.
	upstream string
	// coverage are the files docker cp writes.
	coverage []string
	// logs is what docker logs prints.
	logs string
	// images are the IDs docker image ls answers, which rm clears unless
	// stuck.
	images []string
	stuck  bool
	// exited makes docker inspect report a stopped container.
	exited bool
	// id is what docker image inspect answers; empty is a valid image ID.
	id string
	// bakeEnv is the environment of the bake that builds.
	bakeEnv []string
	// binary is set when the bake found the binary in its context.
	binary bool
}

func newHost(t *testing.T) *host {
	t.Helper()
	return &host{t: t, arch: "aarch64", coverage: []string{"covmeta.1", "covcounters.1.2.3"}}
}

func (h *host) Start(s command.Spec) (command.Process, error) {
	name := filepath.Base(s.Path)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, append([]string{name}, s.Args...))
	verb := name + " " + s.Args[0]
	if len(s.Args) > 1 && s.Args[0] == "image" {
		verb += " " + s.Args[1]
	}
	out := s.Stdout
	if out == nil {
		out = io.Discard
	}
	code := 0
	if name == "docker" && len(s.Args) > 2 && s.Args[1] == "bake" {
		verb = "docker buildx bake"
		if slices.Contains(s.Args, "--print") {
			verb += " --print"
		}
	}
	switch verb {
	case "git rev-parse":
		_, _ = fmt.Fprintln(out, strings.Repeat("1", 40))
	case "git show":
		_, _ = fmt.Fprintln(out, "2026-01-02T03:04:05Z")
	case "go build":
		h.env = append(h.env, s.Env)
		code = h.write(flag(s.Args, "-o"), "binary")
	case "docker info":
		_, _ = fmt.Fprintln(out, h.arch)
	case "docker buildx bake --print":
		env := envMap(s.Env)
		def := map[string]any{"target": map[string]any{"server-cover": map[string]any{
			"context": env["BAKE_COVER_BINARIES"], "tags": []string{env["BAKE_REGISTRY"] + "/infraweave:" + env["BAKE_TAG"] + "-cover"},
			"platforms": []string{"linux/amd64", "linux/arm64"},
		}}}
		raw, err := json.Marshal(def)
		if err != nil {
			h.t.Error(err)
		}
		_, _ = out.Write(raw)
	case "docker buildx bake":
		h.bakeEnv = s.Env
		_, err := os.Stat(filepath.Join(envMap(s.Env)["BAKE_COVER_BINARIES"], "infraweave-linux-arm64"))
		h.binary = err == nil
	case "docker image inspect":
		id := h.id
		if id == "" {
			id = "sha256:" + strings.Repeat("a", 64)
		}
		_, _ = fmt.Fprintln(out, id)
	case "docker port":
		_, _ = fmt.Fprintf(out, "0.0.0.0:1\n%s\n", h.upstream)
	case "docker inspect":
		if h.exited {
			_, _ = fmt.Fprintln(out, "false 2")
		} else {
			_, _ = fmt.Fprintln(out, "true 0")
		}
	case "docker cp":
		for _, f := range append(slices.Clone(h.coverage), "unrelated") {
			if code = h.write(filepath.Join(s.Args[len(s.Args)-1], f), "counters"); code != 0 {
				break
			}
		}
	case "docker logs":
		_, _ = io.WriteString(out, h.logs)
	case "docker image ls":
		_, _ = io.WriteString(out, strings.Join(h.images, "\n"))
	case "docker image rm":
		if !h.stuck {
			h.images = nil
		}
	}
	if h.fail == verb {
		code = 1
	}
	p := &process{done: make(chan struct{})}
	if code != 0 {
		_, _ = fmt.Fprintf(writer(s.Stderr), "%s failed\n", verb)
		p.err = &command.ExitError{Code: code}
	}
	close(p.done)
	return p, nil
}

func (h *host) write(path, content string) int {
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		h.t.Error(err)
		return 1
	}
	return 0
}

// call is the arguments of the first command that starts with verb.
func (h *host) call(verb string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.calls {
		if strings.HasPrefix(strings.Join(c, " "), verb) {
			return c
		}
	}
	return nil
}

func (h *host) ran(verb string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.calls {
		if strings.Join(c, " ") == verb || strings.HasPrefix(strings.Join(c, " "), verb+" ") {
			return true
		}
	}
	return false
}

func envMap(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

func flag(args []string, name string) string {
	if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func writer(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

type process struct {
	done chan struct{}
	err  error
}

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

// fixture is a deployed server on a fake host, with the run directory
// and its PKI that the local-docker-services infrastructure writes before Prepare, and
// fakes of the bucket and of onboarding that record what they were given.
type fixture struct {
	h        *host
	root     string
	s        *Server
	r        testinfrastructure.Run
	progress *bytes.Buffer
	upstream *httptest.Server
	// seen is the request the upstream last answered.
	seen     *http.Request
	bucket   string
	ready    onboard.Config
	onboard  onboard.Config
	offboard onboard.Record
	// failOnboard fails onboarding after journaling a record.
	failOnboard, failReady, failOffboard bool
}

var errFake = errors.New("the fake failed")

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{h: newHost(t), progress: &bytes.Buffer{}}
	f.upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.seen = r.Clone(r.Context())
		_, _ = io.WriteString(w, "upstream")
	}))
	t.Cleanup(f.upstream.Close)
	f.h.upstream = f.upstream.Listener.Addr().String()
	dir := t.TempDir()
	if err := pki.Issue(filepath.Join(dir, localdockerservices.PKIDirectory), pki.Dex, pki.Server); err != nil {
		t.Fatal(err)
	}
	cat, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := cat.ByID("local-machine/deployed-server-journeys")
	if err != nil {
		t.Fatal(err)
	}
	f.r = testinfrastructure.Run{
		Suite: s, Platform: capabilityprofile.InfrastructureLocalDockerServices, Directory: dir, Owner: journal.NewOwner(),
		Progress: evidence.NewProgress(f.progress, &evidence.Redactor{}),
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "deploy", "infraweave-image"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, image.ServerDockerfile), []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.root = root
	f.s = New(localdockerservices.Settings{Docker: "docker"}, root)
	f.s.Runner, f.s.Go = f.h, "go"
	f.s.Environ = func() []string { return []string{"PATH=/bin"} }
	f.s.bucket = func(_ context.Context, endpoint string) error { f.bucket = endpoint; return nil }
	f.s.ready = func(_ context.Context, c onboard.Config, _ time.Time) error {
		f.ready = c
		if f.failReady {
			return errFake
		}
		return nil
	}
	f.s.onboard = func(_ context.Context, c onboard.Config, owner, dir string, j func(onboard.Record) error) (onboard.Record, error) {
		f.onboard = c
		record := onboard.Record{Status: onboard.StatusCreating, Organizations: []onboard.Organization{{
			Slug: onboard.OrganizationSlug(owner), ID: "01J0RG", Enabled: true, Provider: "dex",
			Accounts: []onboard.Account{{Slug: onboard.AccountSlug, ID: "01JACC"}},
		}}}
		if err := j(record); err != nil {
			return record, err
		}
		if f.failOnboard {
			return record, errFake
		}
		for name, file := range onboard.KeyFiles(dir) {
			if name == onboard.BusinessAdmin {
				continue // onboarding mints it only for a private-workers grant
			}
			if err := os.WriteFile(file, []byte(`{"id":"`+name+`","secret":"s"}`), 0o600); err != nil {
				return record, err
			}
		}
		record.Status, record.RootSpaceID, record.RunSpaceID = onboard.StatusOnboarded, "root", owner+"-01JSPACE"
		return record, j(record)
	}
	f.s.offboard = func(_ context.Context, _ onboard.Config, record onboard.Record) (onboard.Offboarded, error) {
		f.offboard = record
		if f.failOffboard {
			return onboard.Offboarded{}, errFake
		}
		return onboard.Offboarded{Absent: []string{"organization " + record.Organizations[0].Slug}}, nil
	}
	return f
}

// services is the root's output for f's run.
func (f *fixture) services() localdockerservices.Services {
	return localdockerservices.Services{
		Schema: 1, Owner: f.r.Owner, CapabilityProfile: f.r.Suite.Name,
		ObjectStore: deployment.ObjectStore{Container: strings.Repeat("b", 64), Endpoint: "http://127.0.0.1:9000"},
		Dex:         &deployment.Dex{Container: strings.Repeat("e", 64), Endpoint: "https://127.0.0.1:5556", Issuer: DexIssuer},
		Server:      &localdockerservices.Server{Container: strings.Repeat("f", 64), Image: "sha256:" + strings.Repeat("a", 64)},
	}
}

// started prepares and starts f's server, failing the test unless both
// succeed.
func (f *fixture) started(t *testing.T) (localdockerservices.Variables, deployment.Platform) {
	t.Helper()
	var v localdockerservices.Variables
	if err := f.s.Prepare(t.Context(), f.r, &v); err != nil {
		t.Fatal(err)
	}
	section, err := f.s.Start(t.Context(), f.r, f.services())
	if err != nil {
		t.Fatal(err)
	}
	return v, section
}

// get sends a request through the front at origin, trusting the run's CA.
func get(t *testing.T, f *fixture, origin string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, origin+"/api/v1/spaces", nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: f.onboard.RootCAs, MinVersion: tls.VersionTLS12}}}
	return c.Do(req)
}

// listening reports whether anything accepts connections at address.
func listening(t *testing.T, address string) bool {
	t.Helper()
	c, err := (&net.Dialer{Timeout: time.Second}).DialContext(t.Context(), "tcp", address)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// roots is a pool of f's run CA.
func roots(t *testing.T, f *fixture) *x509.CertPool {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(f.r.Directory, localdockerservices.PKIDirectory, pki.CA))
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(raw) {
		t.Fatal("the run's CA holds no certificate")
	}
	return pool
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
