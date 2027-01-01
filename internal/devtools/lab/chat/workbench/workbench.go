package workbench

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat/front"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/runnerimages"
	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/tenant"
)

// Stack is the slug of the stack, and Space the space it is in.
const (
	Stack = "chat-check"
	Space = "legacy"
)

// stackFiles always has a change to confirm, because its input is another
// one in every plan, and needs no provider, credential or cloud.
var stackFiles = map[string]string{"main.tf": `resource "terraform_data" "check" {
  input = timestamp()
}
`}

// closeBound is how long Close may take. It starts when Close does, so that
// an interrupt does not cut it short.
const closeBound = 3 * time.Minute

// ErrChild is an infraweave process that ended before it was ready.
var ErrChild = errors.New("the process ended")

// Options are what Start needs.
type Options struct {
	// Root is the checkout infraweave is built from.
	Root string
	// Environ is the environment the children's is chosen from.
	Environ []string
	// Commands runs the build and the processes.
	Commands command.Runner
	// Settings are further sections of the server's configuration.
	Settings map[string]map[string]any
	// Address makes the public address.
	Address Address
	// Port is the port of 127.0.0.1 the front listens on; empty is a free
	// one.
	Port string
	// Progress is told what begins.
	Progress func(string)
}

// Bench is a running installation.
type Bench struct {
	// Public is the address the services reach it at.
	Public string
	// Directory is private to the run, for files the operator uploads.
	Directory string
	// Front is what has come in from the service.
	Front *front.Front

	o       Options
	cleanup []func(context.Context) error
	client  *sdk.Client
	key     string
	secret  string
	commit  string
	pool    string

	host, linux, forward string
	db                   *deps.Database
	store                *deps.ObjectStore
	git                  *deps.Gitea
	docker               *testcontainers.DockerClient
	// The ports are chosen before anything listens, because the container
	// that joins the runs to the machine and the tunnel need them first.
	frontPort, serverPort, adminPort, launcherPort string
	// held are the listeners that keep the chosen ports from other programs,
	// containers among them, until each port's own user listens on it.
	held    map[string]net.Listener
	network string
}

// Start builds and starts everything. It has removed what it started when it
// fails.
func Start(ctx context.Context, o Options) (*Bench, error) {
	b := &Bench{o: o}
	if err := b.reserve(ctx); err != nil {
		return nil, errors.Join(err, b.Close()) //nolint:contextcheck // the removal outlives an interrupt
	}
	for _, step := range []struct {
		doing string
		run   func(context.Context) error
	}{
		{"Building infraweave from the checkout", b.build},
		{"Starting PostgreSQL, object storage and a Git server", b.services},
		{"Joining containers to this machine", b.join},
		{"Making the public address, which can take some minutes", b.publish},
		{"Starting the infraweave server", b.serve},
		{"Starting a worker", b.work},
		{"Creating a stack", b.stack},
	} {
		o.Progress(step.doing)
		err := ctx.Err()
		if err == nil {
			err = step.run(ctx)
		}
		if err != nil {
			return nil, errors.Join(fmt.Errorf("%s: %w", strings.ToLower(step.doing), err), b.Close()) //nolint:contextcheck // the removal outlives an interrupt
		}
	}
	return b, nil
}

// Close ends and removes everything, the last started first.
func (b *Bench) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), closeBound)
	defer cancel()
	var errs []error
	for _, undo := range slices.Backward(b.cleanup) {
		errs = append(errs, undo(ctx))
	}
	b.cleanup = nil
	return errors.Join(errs...)
}

func (b *Bench) undo(f func(context.Context) error) { b.cleanup = append(b.cleanup, f) }

// credential is whether a variable may hold something the children have no
// use for.
func credential(name string) bool {
	return strings.HasPrefix(name, "INFRAWEAVE_") || strings.HasPrefix(name, "LAB_") || strings.HasPrefix(name, "AWS_") ||
		strings.HasPrefix(name, "ARM_") || strings.HasPrefix(name, "AZURE_") || strings.HasPrefix(name, "GOOGLE_") ||
		slices.ContainsFunc([]string{"TOKEN", "SECRET", "PASSWORD", "KEY"}, func(s string) bool { return strings.Contains(strings.ToUpper(name), s) })
}

// environ is the environment without credentials, with more.
func (b *Bench) environ(more ...string) []string {
	out := slices.DeleteFunc(slices.Clone(b.o.Environ), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return credential(name)
	})
	return append(out, more...)
}

func (b *Bench) build(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "infraweave-chat-")
	if err != nil {
		return fmt.Errorf("make a directory: %w", err)
	}
	b.Directory = dir
	b.undo(func(context.Context) error { return os.RemoveAll(dir) })
	if b.docker, err = testcontainers.NewDockerClientWithOpts(ctx); err != nil {
		return fmt.Errorf("reach Docker, which has to run on this machine: %w", err)
	}
	b.undo(func(context.Context) error { return b.docker.Close() })
	b.host, b.linux, b.forward = filepath.Join(dir, "infraweave"), filepath.Join(dir, "infraweave-linux"), filepath.Join(dir, "forward")
	// A container's machine has the architecture of this one: Docker runs
	// either on this system or in a virtual machine of it.
	linux := []string{"GOOS=linux", "GOARCH=" + runtime.GOARCH, "CGO_ENABLED=0"}
	for _, c := range []struct {
		out, pkg string
		env      []string
	}{{b.host, "./cmd/infraweave", nil}, {b.linux, "./cmd/infraweave", linux}, {b.forward, "./test/acceptance/testdata/forward", linux}} {
		if err := b.run(ctx, "go", append([]string{"GOWORK=off"}, c.env...), "build", "-o", c.out, c.pkg); err != nil {
			return err
		}
	}
	return nil
}

// run runs a command to its end, and answers the end of its output with a
// failure.
func (b *Bench) run(ctx context.Context, path string, env []string, args ...string) error {
	var out tail
	err := command.Run(ctx, b.o.Commands, command.Spec{Path: path, Args: args, Dir: b.o.Root, Env: b.environ(env...), Stdout: &out, Stderr: &out})
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", filepath.Base(path), args[0], err, out.b)
	}
	return nil
}

// tail keeps the end of what is written to it.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if over := len(t.b) - 2048; over > 0 {
		t.b = t.b[over:]
	}
	return len(p), nil
}

func (b *Bench) services(ctx context.Context) error {
	d := &deps.Dependencies{Migrate: func(ctx context.Context, dsn string) error {
		file, err := b.config("migrate.yaml", map[string]any{"database": map[string]any{"url": dsn}})
		if err != nil {
			return err
		}
		return b.run(ctx, b.host, nil, "migrate", "up", "--config", file)
	}}
	b.undo(d.Close)
	var errs [4]error
	b.db, errs[0] = d.Postgres(ctx)
	if b.store, errs[1] = d.ObjectStore(ctx); errs[1] == nil {
		errs[2] = b.store.Bucket(ctx, Stack)
	}
	if b.git, errs[3] = d.Gitea(ctx); errs[3] == nil {
		b.commit, errs[3] = b.git.CreateRepository(ctx, Stack, stackFiles)
	}
	return errors.Join(errs[:]...) //nolint:wrapcheck // each names its service
}

// reserve chooses the ports and holds them.
func (b *Bench) reserve(ctx context.Context) error {
	b.held = map[string]net.Listener{}
	b.undo(func(context.Context) error {
		for port := range b.held {
			b.free(port)
		}
		return nil
	})
	front := b.o.Port
	if front == "" {
		front = "0"
	}
	for _, p := range []struct {
		port *string
		want string
	}{{&b.frontPort, front}, {&b.serverPort, "0"}, {&b.adminPort, "0"}, {&b.launcherPort, "0"}} {
		port, err := b.hold(ctx, p.want)
		if err != nil {
			return err
		}
		*p.port = port
	}
	return nil
}

// hold listens on a port of 127.0.0.1, 0 being any free one, and answers it.
func (b *Bench) hold(ctx context.Context, want string) (string, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:"+want)
	if err != nil {
		return "", fmt.Errorf("hold port %s: %w", want, err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	b.held[port] = l
	return port, nil
}

// free lets go of held ports, for the program about to listen on them.
func (b *Bench) free(ports ...string) {
	for _, port := range ports {
		if l, ok := b.held[port]; ok {
			_ = l.Close()
			delete(b.held, port)
		}
	}
}

// join starts, where Docker runs in a virtual machine, the container whose
// network the runs and the tunnel share: there 127.0.0.1 reaches this
// machine's own ports.
func (b *Bench) join(ctx context.Context) error {
	store, err := url.Parse(b.store.Endpoint)
	if err != nil {
		return fmt.Errorf("the object store's address: %w", err)
	}
	if runtime.GOOS == "linux" {
		b.network = "host"
		return nil
	}
	return b.share(ctx, b.frontPort, b.serverPort, store.Port())
}

// share starts the container that has ports of this machine at its own
// loopback address, and makes its network the runs'.
func (b *Bench) share(ctx context.Context, ports ...string) error {
	c, err := testcontainers.Run(ctx, runnerimages.Terraform, forwarder(b.forward, ports...)...)
	if c != nil {
		b.undo(func(ctx context.Context) error {
			return testcontainers.TerminateContainer(c, testcontainers.StopContext(ctx))
		})
	}
	if err != nil {
		return fmt.Errorf("the forwarder: %w", err)
	}
	b.network = "container:" + c.GetContainerID()
	return nil
}

// serve starts the server and makes the first account.
func (b *Bench) serve(ctx context.Context) error {
	sections := map[string]any{
		"server": map[string]any{
			"listen": "127.0.0.1:" + b.serverPort, "admin_listen": "127.0.0.1:" + b.adminPort,
			"shutdown": map[string]any{"ready_delay": "0s"}, "public_url": b.Public,
		},
		"database": map[string]any{"url": b.db.DSN},
		"secrets":  map[string]any{"kek": map[string]any{"provider": "local"}},
		"objectstore": map[string]any{"driver": "s3", "s3": map[string]any{
			"bucket": Stack, "endpoint": b.store.Endpoint, "region": deps.ObjectStoreRegion, "path_style": true,
		}},
		"vcs": map[string]any{"ca_file": b.git.CAFile},
	}
	for name, section := range b.o.Settings {
		sections[name] = section
	}
	b.free(b.serverPort, b.adminPort)
	if err := b.start(ctx, "all", sections, b.adminPort, "/livez",
		"INFRAWEAVE_SECRETS_KEK="+base64.StdEncoding.EncodeToString(random()),
		"AWS_ACCESS_KEY_ID="+b.store.AccessKey, "AWS_SECRET_ACCESS_KEY="+b.store.SecretKey, "AWS_EC2_METADATA_DISABLED=true"); err != nil {
		return err
	}
	key := kernel.NewULID()
	b.key, b.secret = key.String(), "iwk_"+base64.RawURLEncoding.EncodeToString(random())
	seed := tenant.Seed{
		Organization: kernel.NewULID().UUID(), OrganizationSlug: Stack, Account: kernel.NewULID().UUID(), AccountSlug: Stack,
		Key: key.UUID(), Secret: b.secret, Creator: Stack,
	}
	if _, err := b.db.Query(ctx, seed.SQL()); err != nil {
		return fmt.Errorf("make the account: %w", err)
	}
	local := "http://127.0.0.1:" + b.serverPort
	var err error
	if b.client, err = sdk.New(local, sdk.WithAPIKey(b.key, b.secret)); err != nil {
		return fmt.Errorf("the API client: %w", err)
	}
	return b.open(local)
}

func random() []byte {
	out := make([]byte, 32)
	_, _ = rand.Read(out)
	return out
}

// open starts the front on the port held for it.
func (b *Bench) open(server string) error {
	target, err := url.Parse(server)
	if err != nil {
		return fmt.Errorf("the server's address: %w", err)
	}
	b.Front = front.New(target, b.token)
	l := b.held[b.frontPort]
	delete(b.held, b.frontPort)
	s := &http.Server{Handler: b.Front.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.Serve(l) }()
	b.undo(func(context.Context) error {
		err := s.Close()
		// A server closed before it began to serve leaves the listener open.
		_ = l.Close()
		return err //nolint:wrapcheck // the removal names nothing
	})
	return nil
}

// token exchanges the key anew each time: the return from Slack is rare, and
// needs a token of the same key as the request that began it.
func (b *Bench) token(ctx context.Context) (string, error) {
	var out struct {
		JWT string `json:"jwt"`
	}
	err := b.Call(ctx, http.MethodPost, "/auth/token", map[string]string{"id": b.key, "secret": b.secret}, &out)
	return out.JWT, err
}

// Call sends a request to the API as the account's admin, with path below
// its prefix, and decodes the answer into out unless it is nil. A byte slice
// gets the answer as it is.
func (b *Bench) Call(ctx context.Context, method, path string, in, out any) error {
	r, err := b.client.Do(ctx, method, sdk.APIPrefix+path, in)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	if raw, ok := out.(*[]byte); ok {
		*raw = r.Body
		return nil
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(r.Body, out); err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	return nil
}

// config writes a private configuration file.
func (b *Bench) config(name string, sections map[string]any) (string, error) {
	raw, err := yaml.Marshal(sections)
	file := filepath.Join(b.Directory, name)
	if err == nil {
		err = os.WriteFile(file, raw, 0o600)
	}
	if err != nil {
		return "", fmt.Errorf("write %s: %w", name, err)
	}
	return file, nil
}

// start starts a mode of infraweave and waits until its admin listener
// answers ready.
func (b *Bench) start(ctx context.Context, mode string, sections map[string]any, admin, ready string, env ...string) error {
	file, err := b.config(mode+".yaml", sections)
	if err != nil {
		return err
	}
	log := filepath.Join(b.Directory, mode+".log")
	out, err := os.OpenFile(log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // a file of the private directory
	if err != nil {
		return fmt.Errorf("the log: %w", err)
	}
	defer func() { _ = out.Close() }()
	p, err := b.o.Commands.Start(command.Spec{Path: b.host, Args: []string{mode, "--config", file}, Dir: b.Directory, Env: b.environ(env...), Stdout: out, Stderr: out})
	if err != nil {
		return fmt.Errorf("start infraweave %s: %w", mode, err)
	}
	b.undo(func(context.Context) error { return p.Terminate(command.Grace, command.KillGrace) })
	err = deps.Eventually(ctx, "infraweave "+mode+" to be ready", func(ctx context.Context) (bool, error) {
		select {
		case <-p.Done():
			return false, fmt.Errorf("%w %w", deps.ErrPermanent, ErrChild)
		default:
		}
		return answers(ctx, "http://127.0.0.1:"+admin+ready), nil
	})
	if err == nil {
		return nil
	}
	return b.explain(mode, err)
}

// explain adds the end of a mode's log to err. The log goes with the
// directory, so nobody could read it afterwards.
func (b *Bench) explain(mode string, err error) error {
	var end tail
	if raw, readErr := os.ReadFile(filepath.Join(b.Directory, mode+".log")); readErr == nil { //nolint:gosec // a file of the private directory
		_, _ = end.Write(raw)
	}
	return fmt.Errorf("%w: %s", err, end.b)
}

func answers(ctx context.Context, address string) bool {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return false
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return false
	}
	_ = res.Body.Close()
	return res.StatusCode == http.StatusOK
}
