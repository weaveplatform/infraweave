package image

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// dockerFake stands in for the Docker CLI and git as the smoke test,
// the registry checks and the manifests run them: each answer is a field,
// and every command is recorded.
type dockerFake struct {
	t     *testing.T
	mu    sync.Mutex
	calls []call
	// fail names the start of a command line, such as "docker stop", that
	// exits 1.
	fail string
	// inspect is what docker image inspect prints, and version what the
	// image's infraweave version prints.
	inspect, version string
	// unready is how many pg_isready probes fail before one succeeds.
	unready int
	// running is what docker inspect prints for the server's
	// .State.Running, and exitCode for its .State.ExitCode.
	running, exitCode string
	// port is the host port docker port prints for both published ports.
	port string
	// config is the configuration file the server was started with, as it
	// was when it started.
	config []byte
	// index, sbom and provenance are what docker buildx imagetools inspect
	// prints with --raw and with each --format.
	index, sbom, provenance string
	// pullConfigs are the --config directories of the pulls, each checked
	// to exist and be empty while the pull runs.
	pullConfigs []string
	// hook, when set, sees each command line before the fake answers it.
	hook func(line string)
}

func newDockerFake(t *testing.T) *dockerFake {
	t.Helper()
	return &dockerFake{
		t: t, running: "true", exitCode: "0",
		inspect: `[{"Config":{"User":"65532:65532","Entrypoint":["` + Binary + `","all"],` +
			`"ExposedPorts":{"8080/tcp":{},"9090/tcp":{}}}}]`,
		version: "infraweave 0.0.0-check (commit " + revision + ", built 2026-12-01T10:20:30Z)\n" +
			"FIPS 140-3 mode on, Go Cryptographic Module v1.0.0\n",
	}
}

// tools are tools in root whose commands this fake runs.
func (d *dockerFake) tools(root string, stdout, stderr io.Writer) Tools {
	return Tools{Root: root, Runner: d, Docker: "docker", Git: "git", Stdout: stdout, Stderr: stderr}
}

func (d *dockerFake) Start(s command.Spec) (command.Process, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := call{name: filepath.Base(s.Path), args: slices.Clone(s.Args), env: slices.Clone(s.Env)}
	d.calls = append(d.calls, c)
	line := c.line()
	if d.hook != nil {
		d.hook(line)
	}
	out := writer(s.Stdout)
	if d.fail != "" && strings.HasPrefix(line, d.fail) {
		_, _ = fmt.Fprintln(writer(s.Stderr), "the fake failed")
		return done(&command.ExitError{Code: 1}), nil
	}
	has := func(words ...string) bool { return strings.Contains(" "+line+" ", " "+strings.Join(words, " ")+" ") }
	switch {
	case line == "git rev-parse HEAD":
		_, _ = fmt.Fprintln(out, revision)
	case strings.HasPrefix(line, "docker image inspect "):
		_, _ = io.WriteString(out, d.inspect)
	case strings.HasPrefix(line, "docker run --rm") && s.Args[len(s.Args)-1] == "version":
		_, _ = io.WriteString(out, d.version)
	case strings.HasPrefix(line, "docker run -d") && has("--config", "/etc/infraweave/infraweave.yaml"):
		dir, _, _ := strings.Cut(s.Args[slices.Index(s.Args, "--volume")+1], ":/etc/infraweave:ro")
		raw, err := repofiles.Read(d.t, filepath.Join(dir, "infraweave.yaml"))
		if err != nil {
			return nil, err
		}
		d.config = raw
		_, _ = fmt.Fprintln(out, "0123abcd")
	case strings.HasPrefix(line, "docker exec ") && has("pg_isready"):
		if d.unready > 0 {
			d.unready--
			return done(&command.ExitError{Code: 2}), nil
		}
	case strings.HasPrefix(line, "docker port "):
		_, _ = fmt.Fprintf(out, "127.0.0.1:%s\n[::1]:%s\n", d.port, d.port)
	case strings.HasPrefix(line, "docker inspect ") && has("{{.State.Running}}"):
		_, _ = fmt.Fprintln(out, d.running)
	case strings.HasPrefix(line, "docker inspect ") && has("{{json .State.ExitCode}}"):
		_, _ = fmt.Fprintln(out, d.exitCode)
	case strings.HasPrefix(line, "docker logs "):
		_, _ = fmt.Fprintln(out, "the server's log")
	case strings.HasPrefix(line, "docker buildx imagetools inspect ") && has("--raw"):
		_, _ = io.WriteString(out, d.index)
	case has("--format", "{{json .SBOM}}"):
		_, _ = io.WriteString(out, d.sbom)
	case has("--format", "{{json .Provenance}}"):
		_, _ = io.WriteString(out, d.provenance)
	case strings.HasPrefix(line, "docker --config ") && has("pull"):
		dir := s.Args[1]
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			d.t.Errorf("the pull's Docker configuration %s is not an empty directory: %v %v", dir, entries, err)
		}
		d.pullConfigs = append(d.pullConfigs, dir)
	}
	return done(nil), nil
}

// lines are the command lines the fake ran, in order.
func (d *dockerFake) lines() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	lines := make([]string, 0, len(d.calls))
	for _, c := range d.calls {
		lines = append(lines, c.line())
	}
	return lines
}

// ran returns the first command line that starts with prefix, or fails
// the test.
func (d *dockerFake) ran(t *testing.T, prefix string) []string {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.calls {
		if strings.HasPrefix(c.line(), prefix) {
			return c.args
		}
	}
	t.Fatalf("nothing ran %q: %v", prefix, d.calls)
	return nil
}

// server is the infraweave server as the smoke test probes it: /readyz
// answers 503 until it has been asked unready times, and the OAuth
// metadata names issuer.
type server struct {
	unready atomic.Int32
	issuer  string
	status  int
}

// start serves s on loopback and points d's published ports at it.
func (s *server) start(t *testing.T, d *dockerFake) *httptest.Server {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if s.unready.Add(-1) >= 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	r.Get("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		if s.status != 0 {
			w.WriteHeader(s.status)
		}
		_, _ = fmt.Fprintf(w, `{"issuer":%q,"token_endpoint":"x"}`, s.issuer)
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatal(err)
	}
	d.port = port
	return srv
}

// fastSmoker probes srv every millisecond and gives PostgreSQL a second.
func fastSmoker(tools Tools, srv *httptest.Server) smoker {
	client := &http.Client{Timeout: probeTimeout}
	if srv != nil {
		client = srv.Client()
	}
	return smoker{t: tools, client: client, poll: time.Millisecond, database: time.Second}
}
