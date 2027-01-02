package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"

	"github.com/weaveplatform/infraweave/internal/agent/executor/docker"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/buildinputs"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/releases"
)

func options(t *testing.T, address Address) Options {
	t.Helper()
	if err := deps.DockerReachable(t.Context()); err != nil {
		if os.Getenv(sqltest.RequireDocker) == "1" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	root := repofiles.Root(t)
	// The processes are built from packages this test does not import, so
	// their files are named to Go's test cache.
	for _, pkg := range []string{"./cmd/infraweave", "./test/acceptance/testdata/forward"} {
		list := exec.CommandContext(t.Context(), "go", buildinputs.Args(pkg)...)
		list.Dir, list.Env = root, append(os.Environ(), "GOWORK=off")
		out, err := list.Output()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := buildinputs.Stat(bytes.NewReader(out)); err != nil {
			t.Fatal(err)
		}
	}
	return Options{
		Root:     root,
		Environ:  os.Environ(),
		Commands: command.Exec{},
		Address:  address,
		Settings: map[string]map[string]any{"vendors": releases.Serve(t)},
		Progress: func(s string) { t.Log(s) },
	}
}

// containers are the IDs of the containers that carry label.
func containers(t *testing.T, engine *testcontainers.DockerClient, label string) (ids []string) {
	t.Helper()
	list, err := engine.ContainerList(t.Context(), client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", label)})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list.Items {
		ids = append(ids, c.ID)
	}
	return ids
}

func TestAccATrackedRunWaitsForConfirmationAndCloseLeavesNothing(t *testing.T) {
	t.Setenv("LAB_SLACK_CLIENT_SECRET", "must-not-be-passed-on")
	b, err := Start(t.Context(), options(t, Given("https://chat.example.com")))
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = b.Close()
		}
	}()
	var manifest string
	if err := b.Call(t.Context(), http.MethodGet, "/slack-app-manifest", nil, &manifest); err != nil || !strings.Contains(manifest, "https://chat.example.com/webhooks/slack/") {
		t.Errorf("the manifest is %s, %v", manifest, err)
	}
	if err := b.Call(t.Context(), http.MethodGet, "/slack-integration", nil, nil); err == nil {
		t.Error("a workspace is connected already")
	}
	var raw []byte
	if err := b.Call(t.Context(), http.MethodGet, "/stacks/"+Stack, nil, &raw); err != nil || !bytes.Contains(raw, []byte(Stack)) {
		t.Errorf("the stack is %s, %v", raw, err)
	}
	if err := b.Call(t.Context(), http.MethodGet, "/stacks/"+Stack, nil, &manifest); err == nil {
		t.Error("a stack was decoded into a string")
	}
	if token, err := b.token(t.Context()); err != nil || token == "" {
		t.Errorf("no token: %v", err)
	}
	var run api.Run
	if err := b.Call(t.Context(), http.MethodPost, "/stacks/"+Stack+"/runs", map[string]string{"runType": "TRACKED"}, &run); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if err = deps.Eventually(t.Context(), "the run to wait for confirmation", func(ctx context.Context) (bool, error) {
			err := b.Call(ctx, http.MethodGet, "/runs/"+run.Id, nil, &run)
			return run.State == "UNCONFIRMED", err
		}); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("%v; the run is %+v", err, run.History)
	}
	for _, name := range []string{"all.yaml", "all.log", "launcher.yaml", "launcher.log"} {
		raw, err := repofiles.Read(t, filepath.Join(b.Directory, name))
		if err != nil || bytes.Contains(raw, []byte("must-not-be-passed-on")) {
			t.Errorf("%s holds a credential, or %v", name, err)
		}
	}
	engine, err := testcontainers.NewDockerClientWithOpts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = engine.Close() }()
	label := docker.LabelWorker + "=" + worker(t, b)
	closed = true
	if err := b.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	if left := containers(t, engine, label); len(left) > 0 {
		t.Errorf("the runs' containers are left: %v", left)
	}
	if id, joined := strings.CutPrefix(b.network, "container:"); joined {
		if _, err := engine.ContainerInspect(t.Context(), id, client.ContainerInspectOptions{}); err == nil {
			t.Error("the forwarder is left")
		}
	}
	for name, address := range map[string]string{"PostgreSQL": b.db.DSN, "the object store": b.store.Endpoint, "the Git server": b.git.URL, "the server": "http://127.0.0.1:" + b.serverPort, "the front": "http://127.0.0.1:" + b.frontPort} {
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if c, err := (&net.Dialer{Timeout: time.Second}).DialContext(t.Context(), "tcp", u.Host); err == nil {
			_ = c.Close()
			t.Errorf("%s still listens", name)
		}
	}
	if _, err := os.Stat(b.Directory); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the directory is left: %v", err)
	}
}

func TestAccAStartThatFailsRemovesWhatItStarted(t *testing.T) {
	want, ended := errors.New("no tunnel today"), false
	var dir string
	b, err := Start(t.Context(), options(t, func(_ context.Context, l Local) (string, func(context.Context) error, error) {
		dir = l.Directory
		return "", func(context.Context) error { ended = true; return nil }, want
	}))
	if b != nil || !errors.Is(err, want) || !ended {
		t.Errorf("start = %v, %v; ended %t", b, err, ended)
	}
	if _, err := os.Stat(dir); dir == "" || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the directory %q is left: %v", dir, err)
	}
}

func TestUnitACancelledStartBuildsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Start(ctx, Options{Progress: func(string) {}}); !errors.Is(err, context.Canceled) {
		t.Errorf("start = %v", err)
	}
}

// fails is a command that ends at once, after it said something.
type fails struct{}

func (fails) Start(s command.Spec) (command.Process, error) {
	if s.Stdout == nil {
		return nil, exec.ErrNotFound
	}
	_, _ = s.Stdout.Write([]byte(strings.Repeat("a", 5000) + "it is broken"))
	return ended{}, nil
}

type ended struct{}

func (ended) Done() <-chan struct{}              { c := make(chan struct{}); close(c); return c }
func (ended) Wait() error                        { return &command.ExitError{Code: 1} }
func (ended) Terminate(_, _ time.Duration) error { return nil }

func TestUnitAChildThatEndsIsExplainedWithTheEndOfItsOutput(t *testing.T) {
	b := &Bench{Directory: t.TempDir(), o: Options{Commands: fails{}}}
	err := b.start(t.Context(), "all", nil, "1", "/livez")
	if !errors.Is(err, ErrChild) || !strings.HasSuffix(err.Error(), "it is broken") || len(err.Error()) > 3000 {
		t.Errorf("start = %v", err)
	}
	if err := b.run(t.Context(), "/usr/bin/go", nil, "build"); !errors.Is(err, command.ErrExit) || !strings.HasSuffix(err.Error(), "it is broken") {
		t.Errorf("run = %v", err)
	}
	b.Directory = filepath.Join(b.Directory, "missing")
	if err := b.start(t.Context(), "all", nil, "1", "/livez"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("start without a directory = %v", err)
	}
	if _, _, err := b.poolKey(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a key without a directory = %v", err)
	}
}

func TestUnitTheChildrenGetNoCredential(t *testing.T) {
	b := &Bench{o: Options{Environ: []string{"PATH=/bin", "HOME=/home", "LAB_SLACK_CLIENT_ID=a", "INFRAWEAVE_SERVER_LISTEN=b", "AWS_PROFILE=c", "gh_token=d", "ARM_CLIENT_ID=e"}}}
	if got := b.environ("A=1"); !slices.Equal(got, []string{"PATH=/bin", "HOME=/home", "A=1"}) {
		t.Errorf("the environment is %v", got)
	}
}

func TestUnitAPoolTokenNamesTheLocalServer(t *testing.T) {
	got, err := local("eyJlbmRwb2ludCI6Imh0dHBzOi8vcHVibGljIiwiaWQiOiJhIn0=", "http://127.0.0.1:1")
	if err != nil || got != "eyJlbmRwb2ludCI6Imh0dHA6Ly8xMjcuMC4wLjE6MSIsImlkIjoiYSJ9" {
		t.Errorf("local = %s, %v", got, err)
	}
	if _, err := local("?", ""); err == nil {
		t.Error("a token of nonsense was taken")
	}
}

func TestUnitPortsStayTakenUntilTheyAreUsed(t *testing.T) {
	b := &Bench{}
	if err := b.reserve(t.Context()); err != nil {
		t.Fatal(err)
	}
	ports := []string{b.frontPort, b.serverPort, b.adminPort, b.launcherPort}
	taken := func(port string) bool {
		l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:"+port)
		if err == nil {
			_ = l.Close()
		}
		return err != nil
	}
	for _, port := range ports {
		if !taken(port) {
			t.Errorf("port %s of %v is free before its use", port, ports)
		}
	}
	b.free(b.serverPort)
	if taken(b.serverPort) || !taken(b.adminPort) {
		t.Error("freeing the server's port did not free it alone")
	}
	if err := (&Bench{o: Options{Port: b.adminPort}}).reserve(t.Context()); err == nil {
		t.Error("the operator's port was taken and used")
	}
	if err := b.open(":"); err == nil {
		t.Error("an address of nonsense was taken")
	}
	if err := b.open("http://127.0.0.1:1"); err != nil || !taken(b.frontPort) {
		t.Errorf("the front does not listen on its port: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Error(err)
	}
	for _, port := range ports {
		if taken(port) {
			t.Errorf("port %s is taken after the end", port)
		}
	}
}

// worker is the ID of the bench's worker.
func worker(t *testing.T, b *Bench) string {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(b.Directory, "launcher", "worker.json"))
	var state struct {
		Worker string `json:"worker"`
	}
	if err != nil || json.Unmarshal(raw, &state) != nil || state.Worker == "" {
		t.Fatalf("the worker's state is %s, %v", raw, err)
	}
	return state.Worker
}

// TestAccAStepThatFailsSaysWhy gives each step an API that refuses it.
func TestAccAStepThatFailsSaysWhy(t *testing.T) {
	o := options(t, nil)
	engine, err := testcontainers.NewDockerClientWithOpts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = engine.Close() }()
	paths := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer, ok := paths[strings.TrimPrefix(r.URL.Path, "/api/v1")]
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusForbidden)
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer server.Close()
	client, err := sdk.New(server.URL, sdk.WithToken("t"))
	if err != nil {
		t.Fatal(err)
	}
	o.Commands = refuses{}
	b := &Bench{o: o, client: client, docker: engine, Directory: t.TempDir(), git: &deps.Gitea{}, store: &deps.ObjectStore{Endpoint: ":"}, db: &deps.Database{}}
	fails := func(what string, err error, part string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("%s = %v", what, err)
		}
	}
	fails("a pool that is refused", b.work(t.Context()), "/worker-pools")
	paths["/worker-pools"] = `{"id":"p","config":"?"}`
	fails("a pool with a token of nonsense", b.work(t.Context()), "the pool's token")
	paths["/worker-pools"] = `{"id":"p","config":"e30="}`
	fails("a launcher that does not start", b.work(t.Context()), "start infraweave launcher")
	fails("a second launcher", b.work(t.Context()), "the launcher's cache")
	paths["/terraform-versions"] = `{"items":[{}]}`
	fails("a stack that is refused", b.stack(t.Context()), "/stacks")
	fails("a server that does not start", b.serve(t.Context()), "start infraweave all")
	fails("a store without an address", b.join(t.Context()), "the object store's address")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	fails("a pull after the interrupt", b.work(ctx), "pull the runner's image")
	fails("a stack after the interrupt", b.stack(ctx), "Terraform releases")
	_, end, err := Quick(ctx, Local{Listen: "127.0.0.1:1", Directory: t.TempDir(), Network: "bridge", Docker: engine, Free: func() {}})
	fails("a tunnel after the interrupt", err, "")
	if err := end(t.Context()); err != nil {
		t.Error(err)
	}
	if _, _, err := Own("https://chat.example.com")(ctx, Local{Listen: "127.0.0.1:0", Free: func() {}}); err == nil {
		t.Error("an address was proven after the interrupt")
	}
	if err := b.Close(); err != nil {
		t.Error(err)
	}
	fails("a build that is refused", b.build(t.Context()), "go build")
	if err := b.Close(); err != nil {
		t.Error(err)
	}
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("TMP", os.Getenv("TMPDIR"))
	fails("a build without a directory", b.build(t.Context()), "make a directory")
}

// refuses starts nothing.
type refuses struct{}

func (refuses) Start(command.Spec) (command.Process, error) { return nil, errors.ErrUnsupported }
