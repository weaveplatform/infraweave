package harness

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/test/buildinputs"
	"github.com/weaveplatform/infraweave/test/deps"
)

// BuildBinary builds cmd/<name>, infraweave or infraweavectl, from the
// module at root into dir with coverage over the whole module, so the
// statements a scenario reaches in the subprocess count toward the merged
// profile. atomic matches the mode make accept runs the test binary in;
// covdata refuses to merge profiles whose modes differ.
func BuildBinary(ctx context.Context, root, dir, name string) (string, error) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return "", fmt.Errorf("build %s: %w", name, err)
	}
	mod := exec.CommandContext(ctx, goBin, "list", "-m")
	mod.Dir = root
	mod.Env = append(os.Environ(), "GOWORK=off")
	module, err := mod.Output()
	if err != nil {
		return "", fmt.Errorf("build %s: go list -m: %w", name, err)
	}
	// The binary links packages the test binary need not; stat their
	// files so Go's test cache keys every test that runs it on them.
	list := exec.CommandContext(ctx, goBin, buildinputs.Args("./cmd/"+name)...)
	list.Dir = root
	list.Env = append(os.Environ(), "GOWORK=off")
	listing, err := list.Output()
	if err != nil {
		return "", fmt.Errorf("build %s: go list: %w", name, err)
	}
	if _, err := buildinputs.Stat(bytes.NewReader(listing)); err != nil {
		return "", fmt.Errorf("build %s: %w", name, err)
	}
	commit, err := ModuleCommit(ctx, root)
	if err != nil {
		return "", fmt.Errorf("build %s: %w", name, err)
	}
	bin := filepath.Join(dir, name)
	build := exec.CommandContext(ctx, goBin, "build", "-cover", "-covermode=atomic",
		"-ldflags", "-X "+strings.TrimSpace(string(module))+"/internal/platform/buildinfo.commit="+commit,
		"-coverpkg="+strings.TrimSpace(string(module))+"/...", "-o", bin, "./cmd/"+name)
	build.Dir = root
	build.Env = append(os.Environ(), "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build %s: %w: %s", name, err, out)
	}
	return bin, nil
}

// Migrate runs bin migrate up against the database at dsn, as an
// operator's migration job does, writing coverage to coverDir.
func Migrate(ctx context.Context, bin, coverDir, dsn string) error {
	dir, err := os.MkdirTemp("", "infraweave-migrate-")
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	defer os.RemoveAll(dir)
	config, err := yaml.Marshal(map[string]any{"database": map[string]any{"url": dsn}})
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, config, 0o600); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	cmd := exec.CommandContext(ctx, bin, "migrate", "up", "--config", path)
	cmd.Env = append(os.Environ(), "GOCOVERDIR="+coverDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("infraweave migrate up: %w: %s", err, out)
	}
	return nil
}

// Server is one infraweave process mode run as a subprocess. It binds its
// listeners on loopback port 0 and reports the ports it took in its
// "listening" log line, so concurrent scenarios never contend for a port.
// On a deployed target it is the deployed server, which no scenario starts
// or stops, at its public URL alone.
type Server struct {
	cmd *exec.Cmd
	// API and Admin are the listeners' host:port; API is "" for a mode
	// that serves no API. Both are "" for a deployed server.
	API, Admin string
	// URL is a deployed server's public URL; Base derives the others'.
	URL string
	// Config is the configuration file the process was given.
	Config         []byte
	stdout, stderr lockedBuffer
	done           chan struct{}
	waitErr        error
}

// lockedBuffer is a buffer the process writes while a scenario reads it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p) //nolint:wrapcheck // bytes.Buffer never fails
}

func (l *lockedBuffer) Bytes() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return bytes.Clone(l.b.Bytes())
}

// ErrExited is returned when the server exits before it is ready.
var ErrExited = errors.New("infraweave exited")

// StartServer writes config to dir/config.yaml and runs bin's process mode
// mode, such as all, with it and KEK and env added to its environment,
// writing coverage to coverDir. It returns once
// the admin listener answers /livez, which only the admin listener serves.
//
// ref: decision 0017
func StartServer(ctx context.Context, bin, dir, coverDir, mode string, config []byte, env ...string) (*Server, error) {
	return start(ctx, bin, dir, coverDir, mode, config, env)
}

// StartLauncher is StartServer for infraweave launcher, which reaches the
// Docker daemon at dockerHost.
func StartLauncher(ctx context.Context, bin, dir, coverDir string, config []byte, dockerHost string, env ...string) (*Server, error) {
	return start(ctx, bin, dir, coverDir, "launcher", config, append([]string{"DOCKER_HOST=" + dockerHost}, env...))
}

// StartWorkerController is StartServer for infraweave worker-controller,
// which reaches Kubernetes through the file kubeconfig names, with env
// added to its environment.
func StartWorkerController(ctx context.Context, bin, dir, coverDir string, config []byte, kubeconfig string, env ...string) (*Server, error) {
	return start(ctx, bin, dir, coverDir, "worker-controller", config, append([]string{"KUBECONFIG=" + kubeconfig}, env...))
}

func start(ctx context.Context, bin, dir, coverDir, mode string, config []byte, env []string) (*Server, error) {
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, config, 0o600); err != nil {
		return nil, fmt.Errorf("write config: %w", err)
	}
	s := &Server{Config: config, done: make(chan struct{})}
	// The process outlives the step that starts it; Stop ends it.
	s.cmd = exec.Command(bin, mode, "--config", path) //nolint:noctx // see above
	s.cmd.Env = append(os.Environ(), "GOCOVERDIR="+coverDir, "INFRAWEAVE_SECRETS_KEK="+deps.KEK)
	s.cmd.Env = append(s.cmd.Env, env...)
	s.cmd.Stdout, s.cmd.Stderr = &s.stdout, &s.stderr
	if err := s.cmd.Start(); err != nil {
		return nil, fmt.Errorf("start infraweave: %w", err)
	}
	go func() {
		s.waitErr = s.cmd.Wait()
		close(s.done)
	}()
	err := deps.Eventually(
		ctx,
		"infraweave to log its listeners",
		func(context.Context) (bool, error) {
			if s.exited() {
				return false, fmt.Errorf(
					"%w %w: %w: %s",
					deps.ErrPermanent,
					ErrExited,
					s.waitErr,
					s.stderr.Bytes(),
				)
			}
			return s.listening(), nil
		},
	)
	if err == nil {
		err = deps.Eventually(
			ctx,
			"GET /livez on the admin listener",
			func(ctx context.Context) (bool, error) {
				return s.live(ctx)
			},
		)
	}
	if err != nil {
		return nil, errors.Join(err, s.Stop(ctx))
	}
	if s.API != "" {
	}
	return s, nil
}

func (s *Server) exited() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// listening reads the listeners from the JSON log line the process writes
// to stdout once they are bound.
func (s *Server) listening() bool {
	sc := bufio.NewScanner(bytes.NewReader(s.stdout.Bytes()))
	for sc.Scan() {
		var line struct {
			Msg   string `json:"msg"`
			API   string `json:"api"`
			Admin string `json:"admin"`
		}
		if json.Unmarshal(sc.Bytes(), &line) == nil && line.Msg == "listening" {
			s.API, s.Admin = line.API, line.Admin
			return true
		}
	}
	return false
}

func (s *Server) live(ctx context.Context) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.Admin+"/livez", nil)
	if err != nil {
		return false, fmt.Errorf("livez: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("livez: %w", err)
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK, nil
}

// Stop sends SIGTERM, which the server handles by draining, and waits for it
// to exit so its coverage counters are flushed; a server that outlives the
// wait is killed.
func (s *Server) Stop(ctx context.Context) error {
	if s.cmd == nil || s.exited() {
		return nil
	}
	if err := s.cmd.Process.Signal(
		syscall.SIGTERM,
	); err != nil &&
		!errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("stop infraweave: %w", err)
	}
	err := deps.Eventually(
		ctx,
		"infraweave to exit after SIGTERM",
		func(context.Context) (bool, error) {
			return s.exited(), nil
		},
	)
	if err != nil {
		_ = s.cmd.Process.Kill()
		<-s.done
		return err
	}
	var exit *exec.ExitError
	if s.waitErr != nil && !errors.As(s.waitErr, &exit) {
		return fmt.Errorf("stop infraweave: %w", s.waitErr)
	}
	if exit != nil {
		return fmt.Errorf("%w: %w: %s", ErrExited, exit, s.stderr.Bytes())
	}
	return nil
}

// Stdout is what the process has logged so far, one JSON object per line.
func (s *Server) Stdout() []byte { return s.stdout.Bytes() }

// Stderr includes output written outside the process's structured logger.
func (s *Server) Stderr() []byte { return s.stderr.Bytes() }

// Pid is the process's ID, which it names itself by on the jobs it claims.
func (s *Server) Pid() int { return s.cmd.Process.Pid }

// Signal sends sig to the process.
func (s *Server) Signal(sig os.Signal) error {
	if err := s.cmd.Process.Signal(sig); err != nil {
		return fmt.Errorf("signal infraweave: %w", err)
	}
	return nil
}

// ExitCode waits for the process to exit and returns its exit code.
func (s *Server) ExitCode(ctx context.Context) (int, error) {
	err := deps.Eventually(ctx, "infraweave to exit", func(context.Context) (bool, error) {
		return s.exited(), nil
	})
	if err != nil {
		return 0, err
	}
	return s.cmd.ProcessState.ExitCode(), nil
}

// Evidence writes the server's output and configuration into dir.
func (s *Server) Evidence(dir string) error {
	if s.cmd == nil {
		return nil
	}
	var err error
	for name, data := range map[string][]byte{
		"server.stdout": s.stdout.Bytes(),
		"server.stderr": s.stderr.Bytes(),
		"config.yaml":   s.Config,
	} {
		err = errors.Join(err, os.WriteFile(filepath.Join(dir, name), data, 0o600))
	}
	return err
}

// Base is the base URL of the server's API: its public URL, or its API
// listener over loopback HTTP.
func (s *Server) Base() string {
	if s.URL != "" {
		return s.URL
	}
	return "http://" + s.API
}
