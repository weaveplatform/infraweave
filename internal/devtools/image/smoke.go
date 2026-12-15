package image

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/test/deps"
)

// SmokeURL is server.public_url and the fs object store's URL in the smoke
// test's configuration; nothing dials it.
const SmokeURL = "http://infraweave.test"

const (
	// readyBound is how long the server may take to report ready when the
	// settings name no bound: an emulated platform runs the binary,
	// migrations included, several times slower.
	readyBound = 300 * time.Second
	// databaseBound is how long PostgreSQL may take to accept connections.
	databaseBound = 60 * time.Second
	// poll is the interval between two probes of a wait.
	poll = 2 * time.Second
	// probeTimeout bounds one HTTP request to the server.
	probeTimeout = 5 * time.Second
	// stopGrace is how long docker stop waits after SIGTERM before it
	// kills the server, which then exits non-zero.
	stopGrace = 60
	// logLines is how much of the server's log a failure prints.
	logLines = "200"
)

// SmokeSettings name the image Smoke runs and what it must report. The
// keys are the smoke command's flags.
type SmokeSettings struct {
	// Target is the bake target the image was built from: server,
	// server-cover, worker or worker-cover.
	Target string `mapstructure:"-"`
	// Reference is the image, in the daemon or pullable.
	Reference string `mapstructure:"-"`
	// Platform is the platform to run, linux/amd64 or linux/arm64.
	Platform string `mapstructure:"platform"`
	// Version is the version the binary must report.
	Version string `mapstructure:"version"`
	// Revision is the commit the binary must report; empty is the
	// repository's HEAD.
	Revision string `mapstructure:"revision"`
	// Ready bounds the wait for the server's /readyz; zero is 300 s.
	Ready time.Duration `mapstructure:"-"`
}

// smoker runs one smoke test. Its client and intervals are fields so a
// test can probe a server of its own without waiting real seconds.
type smoker struct {
	t        Tools
	client   *http.Client
	poll     time.Duration
	database time.Duration
}

// Smoke runs the image of s.Target on s.Platform as a deployment does and
// refuses it unless it keeps its contract, reports s.Version, s.Revision
// and the certified FIPS module, and starts: the worker's controller
// prints its help, and the server serves on PostgreSQL. It prints
// "<reference> (<platform>): infraweave <version>, Go Cryptographic Module
// <module>" to t.Stdout.
func Smoke(ctx context.Context, t Tools, s SmokeSettings) error {
	return smoker{t: t, client: &http.Client{Timeout: probeTimeout}, poll: poll, database: databaseBound}.smoke(ctx, s)
}

func (m smoker) smoke(ctx context.Context, s SmokeSettings) error {
	t := m.t
	if s.Reference == "" || s.Version == "" {
		return fmt.Errorf("%w: smoke needs a reference and --version", ErrImage)
	}
	if !slices.Contains(Platforms, s.Platform) {
		return fmt.Errorf("%w: --platform %q is none of %s", ErrImage, s.Platform, strings.Join(Platforms, ", "))
	}
	if _, err := ContractOf(s.Target); err != nil {
		return err
	}
	out, err := t.output(ctx, queryBound, t.Docker, nil, "image", "inspect", s.Reference)
	if err != nil {
		return err
	}
	var inspected []struct {
		Config ImageConfig `json:"Config"` //nolint:tagliatelle // Docker's spelling
	}
	if err := json.Unmarshal(out, &inspected); err != nil || len(inspected) != 1 {
		return fmt.Errorf("%w: docker image inspect %s printed no one image: %s", ErrImage, s.Reference, tail(string(out)))
	}
	if err := CheckContract(inspected[0].Config, s.Target); err != nil {
		return err
	}
	revision, err := revisionOr(ctx, t, s.Revision)
	if err != nil {
		return err
	}
	out, err = t.output(ctx, pullBound, t.Docker, nil,
		"run", "--rm", "--platform", s.Platform, "--entrypoint", Binary, s.Reference, "version")
	if err != nil {
		return err
	}
	module, err := CheckVersion(string(out), s.Version, revision)
	if err != nil {
		return err
	}
	if strings.HasPrefix(s.Target, TargetWorker) {
		_, err = t.output(ctx, pullBound, t.Docker, nil,
			"run", "--rm", "--platform", s.Platform, s.Reference, "worker-controller", "--help")
	} else {
		ready := s.Ready
		if ready <= 0 {
			ready = readyBound
		}
		err = m.serve(ctx, s.Reference, s.Platform, ready)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(t.Stdout, "%s (%s): infraweave %s, Go Cryptographic Module %s\n", s.Reference, s.Platform, s.Version, module)
	return err //nolint:wrapcheck // a write to standard output
}

// ServerConfig is the smoke test's strict configuration: the database at
// dsn, the local KEK, which the environment carries, the fs object store
// on the container's tmpfs, and vendor release indexes on a closed port,
// so the server reaches nothing beyond its PostgreSQL. Both listeners
// keep their defaults, the ports the image exposes. JSON is YAML, so the
// configuration file is this value's JSON.
func ServerConfig(dsn string) map[string]any {
	return map[string]any{
		"server":      map[string]any{"public_url": SmokeURL},
		"database":    map[string]any{"url": dsn},
		"secrets":     map[string]any{"kek": map[string]any{"provider": "local"}},
		"objectstore": map[string]any{"driver": "fs", "fs": map[string]any{"root": "/tmp/objects", "url": SmokeURL}},
		"vendors": map[string]any{
			"terraform_index":  "http://127.0.0.1:1/terraform",
			"opentofu_index":   "http://127.0.0.1:1/opentofu",
			"terragrunt_index": "http://127.0.0.1:1/terragrunt",
		},
	}
}

// HostPort is the host port of docker port's output, such as
// 127.0.0.1:49153: the first line's, when docker lists one per address.
func HostPort(output string) (int, error) {
	for line := range strings.Lines(output) {
		i := strings.LastIndex(strings.TrimSpace(line), ":")
		if i <= 0 {
			continue
		}
		if port, err := strconv.Atoi(strings.TrimSpace(line)[i+1:]); err == nil && port > 0 {
			return port, nil
		}
	}
	return 0, fmt.Errorf("%w: no published port: %s", ErrImage, output)
}

// serve starts the server image with only --config, on a read-only root
// file system with a tmpfs /tmp, against a fresh PostgreSQL, and requires
// /readyz on the admin port within ready, the API listener's OAuth
// metadata naming server.public_url, and a clean exit on SIGTERM. A
// failure prints the end of the server's log to t.Stderr. The containers
// and the network go however serve ends, even when ctx is cancelled.
func (m smoker) serve(ctx context.Context, reference, platform string, ready time.Duration) (err error) {
	t := m.t
	name, password, kek, err := secrets()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "infraweave-smoke-")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrImage, err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	db := name + "-db"
	defer func() {
		cleanup := context.WithoutCancel(ctx)
		// The smoke test's own failure comes first; a log that cannot be
		// printed or a container or network that cannot be removed joins
		// it, and fails a smoke test that otherwise passed, since it would
		// leave the daemon holding what the next run competes with.
		if err != nil {
			if e := m.quiet(cleanup, t.Stderr, "logs", "--tail", logLines, name); e != nil {
				err = errors.Join(err, fmt.Errorf("%w: print the server's log: %w", ErrImage, e))
			}
		}
		if e := m.quiet(cleanup, nil, "rm", "--force", "--volumes", name, db); e != nil {
			err = errors.Join(err, fmt.Errorf("%w: remove containers %s and %s: %w", ErrImage, name, db, e))
		}
		if e := m.quiet(cleanup, nil, "network", "rm", name); e != nil {
			err = errors.Join(err, fmt.Errorf("%w: remove network %s: %w", ErrImage, name, e))
		}
	}()
	if err := writeConfig(dir, "postgres://postgres:"+password+"@"+db+":5432/infraweave?sslmode=disable"); err != nil {
		return err
	}
	if _, err := t.output(ctx, queryBound, t.Docker, nil, "network", "create", name); err != nil {
		return err
	}
	if _, err := t.output(ctx, pullBound, t.Docker, nil, "run", "-d", "--name", db, "--network", name,
		"-e", "POSTGRES_PASSWORD="+password, "-e", "POSTGRES_DB=infraweave", deps.ImagePostgres); err != nil {
		return err
	}
	if err := m.wait(ctx, m.database, "PostgreSQL to accept connections", func() (bool, error) {
		return m.quiet(ctx, nil, "exec", db, "pg_isready", "-h", "127.0.0.1", "-U", "postgres", "-d", "infraweave") == nil, nil
	}); err != nil {
		return err
	}
	if _, err := t.output(ctx, pullBound, t.Docker, nil, "run", "-d", "--name", name, "--network", name,
		"--platform", platform, "--read-only", "--tmpfs", "/tmp", "--volume", dir+":/etc/infraweave:ro",
		"--env", "INFRAWEAVE_SECRETS_KEK="+kek,
		"--publish", "127.0.0.1::"+strconv.Itoa(apiPort), "--publish", "127.0.0.1::"+strconv.Itoa(adminPort),
		reference, "--config", "/etc/infraweave/infraweave.yaml"); err != nil {
		return err
	}
	admin, err := m.port(ctx, name, adminPort)
	if err != nil {
		return err
	}
	api, err := m.port(ctx, name, apiPort)
	if err != nil {
		return err
	}
	started := time.Now()
	if err := m.wait(ctx, ready, "/readyz on the admin port", func() (bool, error) {
		out, err := t.output(ctx, queryBound, t.Docker, nil, "inspect", name, "--format", "{{.State.Running}}")
		if err != nil {
			return false, err
		}
		if strings.TrimSpace(string(out)) != "true" {
			return false, fmt.Errorf("%w: the server exited before it was ready", ErrImage)
		}
		status, _ := m.get(ctx, "http://127.0.0.1:"+strconv.Itoa(admin)+"/readyz")
		return status == http.StatusOK, nil
	}); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(t.Stdout, "%s (%s): ready in %.0fs\n", reference, platform, time.Since(started).Seconds())
	if err := m.metadata(ctx, api); err != nil {
		return err
	}
	if _, err := t.output(ctx, pullBound, t.Docker, nil, "stop", "--timeout", strconv.Itoa(stopGrace), name); err != nil {
		return err
	}
	out, err := t.output(ctx, queryBound, t.Docker, nil, "inspect", name, "--format", "{{json .State.ExitCode}}")
	if err != nil {
		return err
	}
	if code := strings.TrimSpace(string(out)); code != "0" {
		return fmt.Errorf("%w: the server exited %s on SIGTERM", ErrImage, code)
	}
	return nil
}

// secrets are a fresh container name, database password and KEK: two
// smoke tests on one daemon never share a container or a network.
func secrets() (name, password, kek string, err error) {
	b := make([]byte, 6+16+32)
	if _, err := rand.Read(b); err != nil {
		return "", "", "", fmt.Errorf("%w: %w", ErrImage, err)
	}
	return "infraweave-smoke-" + hex.EncodeToString(b[:6]), hex.EncodeToString(b[6:22]),
		base64.StdEncoding.EncodeToString(b[22:]), nil
}

// writeConfig writes the configuration of the database at dsn to
// dir/infraweave.yaml. The server runs as 65532 and bind-mounts dir
// read-only, so both must be readable by everyone.
func writeConfig(dir, dsn string) error {
	raw, err := json.Marshal(ServerConfig(dsn))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrImage, err)
	}
	file := filepath.Join(dir, "infraweave.yaml")
	if err := os.WriteFile(file, raw, 0o644); err != nil { //nolint:gosec // the server's user reads it; its secrets are this test's
		return fmt.Errorf("%w: %w", ErrImage, err)
	}
	// The umask may narrow both modes, and the server's user must read them.
	if err := errors.Join(os.Chmod(file, 0o644), os.Chmod(dir, 0o755)); err != nil { //nolint:gosec // as above
		return fmt.Errorf("%w: %w", ErrImage, err)
	}
	return nil
}

// port is the host port docker published for the container's TCP port.
func (m smoker) port(ctx context.Context, name string, port int) (int, error) {
	out, err := m.t.output(ctx, queryBound, m.t.Docker, nil, "port", name, strconv.Itoa(port)+"/tcp")
	if err != nil {
		return 0, err
	}
	return HostPort(string(out))
}

// metadata requires the API listener's OAuth authorization server
// metadata to name SmokeURL as its issuer: the API listener is up and
// reads server.public_url.
func (m smoker) metadata(ctx context.Context, api int) error {
	status, body := m.get(ctx, "http://127.0.0.1:"+strconv.Itoa(api)+"/.well-known/oauth-authorization-server")
	var doc struct {
		Issuer string `json:"issuer"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &doc) != nil || strings.TrimRight(doc.Issuer, "/") != SmokeURL {
		if len(body) > 200 {
			body = body[:200]
		}
		return fmt.Errorf("%w: the API listener's OAuth metadata: %d %q", ErrImage, status, body)
	}
	return nil
}

// get is the status and body of a GET of url, and status 0 when nothing
// answers: docker publishes the server's ports before it listens.
func (m smoker) get(ctx context.Context, url string) (int, []byte) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, nil
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return 0, nil
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, body
}

// wait calls ready every m.poll until it reports true, returning its
// error, or failing once bound has passed.
func (m smoker) wait(ctx context.Context, bound time.Duration, what string, ready func() (bool, error)) error {
	deadline := time.Now().Add(bound)
	for {
		ok, err := ready()
		if err != nil || ok {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: timed out after %.0fs waiting for %s", ErrImage, bound.Seconds(), what)
		}
		timer := time.NewTimer(m.poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("%w: waiting for %s: %w", ErrImage, what, context.Cause(ctx))
		case <-timer.C:
		}
	}
}

// quiet runs docker with args, its output going to out and its standard
// error with it, for a command whose failure is an answer rather than an
// error: a probe, the log of a failure, or a cleanup.
func (m smoker) quiet(ctx context.Context, out io.Writer, args ...string) error {
	return command.Run(ctx, m.t.Runner, command.Spec{ //nolint:wrapcheck // the caller reads only success
		Path: m.t.Docker, Args: args, Dir: m.t.Root, Stdout: out, Stderr: out,
		Bound: queryBound, Label: labelOf(m.t.Docker, args),
	})
}
