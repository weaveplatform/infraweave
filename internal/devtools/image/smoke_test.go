package image

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/test/deps"
)

// workerImage is a worker image's docker image inspect output.
const workerImage = `[{"Config":{"User":"1983:1983","Entrypoint":["` + Binary + `"],"WorkingDir":"/","Env":["PATH=/bin"]}}]`

func serverSettings() SmokeSettings {
	return SmokeSettings{
		Target: TargetServer, Reference: "infraweave.test/infraweave:check-amd64", Platform: "linux/amd64",
		Version: "0.0.0-check", Revision: revision, Ready: time.Second,
	}
}

func TestUnitSmokeWorkerRunsTheVersionAndTheControllerHelp(t *testing.T) {
	d := newDockerFake(t)
	d.inspect = workerImage
	var stdout bytes.Buffer
	ref := "infraweave.test/infraweave-worker:check-arm64"
	err := Smoke(t.Context(), d.tools(t.TempDir(), &stdout, &bytes.Buffer{}), SmokeSettings{
		Target: TargetWorkerCover, Reference: ref, Platform: "linux/arm64", Version: "0.0.0-check",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"docker image inspect " + ref,
		"git rev-parse HEAD",
		"docker run --rm --platform linux/arm64 --entrypoint " + Binary + " " + ref + " version",
		"docker run --rm --platform linux/arm64 " + ref + " worker-controller --help",
	}
	if got := d.lines(); !slices.Equal(got, want) {
		t.Errorf("ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := stdout.String(); got != ref+" (linux/arm64): infraweave 0.0.0-check, Go Cryptographic Module v1.0.0\n" {
		t.Errorf("printed %q", got)
	}
}

func TestUnitSmokeRefusesWhatTheImageDoesNotKeep(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*SmokeSettings, *dockerFake)
		want   string
	}{
		"another contract": {func(_ *SmokeSettings, d *dockerFake) { d.inspect = workerImage }, "server image user/entrypoint/ports contract"},
		"no one image":     {func(_ *SmokeSettings, d *dockerFake) { d.inspect = "[]" }, "printed no one image"},
		"another build":    {func(s *SmokeSettings, _ *dockerFake) { s.Revision = "other" }, "the image holds another build"},
		"unknown target":   {func(s *SmokeSettings, _ *dockerFake) { s.Target = "runner-terraform" }, "runner-terraform is none of"},
		"unknown platform": {func(s *SmokeSettings, _ *dockerFake) { s.Platform = "linux/s390x" }, `--platform "linux/s390x" is none of`},
		"no version":       {func(s *SmokeSettings, _ *dockerFake) { s.Version = "" }, "smoke needs a reference and --version"},
		"inspect fails":    {func(_ *SmokeSettings, d *dockerFake) { d.fail = "docker image inspect" }, "docker image inspect"},
		"no revision":      {func(s *SmokeSettings, d *dockerFake) { s.Revision, d.fail = "", "git rev-parse" }, "git rev-parse"},
		"version fails":    {func(_ *SmokeSettings, d *dockerFake) { d.fail = "docker run --rm" }, "docker run"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDockerFake(t)
			s := serverSettings()
			tc.change(&s, d)
			err := Smoke(t.Context(), d.tools(t.TempDir(), &bytes.Buffer{}, &bytes.Buffer{}), s)
			if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Smoke = %v; want %q", err, tc.want)
			}
		})
	}
}

func TestUnitSmokeServerStartsOnPostgresReadOnlyAndStopsCleanly(t *testing.T) {
	d := newDockerFake(t)
	d.unready = 2
	s := &server{issuer: SmokeURL + "/"}
	s.unready.Store(2)
	srv := s.start(t, d)
	var stdout, stderr bytes.Buffer
	settings := serverSettings()
	if err := fastSmoker(d.tools(t.TempDir(), &stdout, &stderr), srv).smoke(t.Context(), settings); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	name := d.ran(t, "docker network create ")[2]
	if !regexp.MustCompile(`^infraweave-smoke-[0-9a-f]{12}$`).MatchString(name) {
		t.Fatalf("container name %s", name)
	}
	run := d.ran(t, "docker run -d --name "+name+" ")
	dir, _, _ := strings.Cut(run[slices.Index(run, "--volume")+1], ":/etc/infraweave:ro")
	wantRun := []string{
		"run", "-d", "--name", name, "--network", name, "--platform", "linux/amd64", "--read-only", "--tmpfs", "/tmp",
		"--volume", dir + ":/etc/infraweave:ro", "--env", "", "--publish", "127.0.0.1::8080", "--publish", "127.0.0.1::9090",
		settings.Reference, "--config", "/etc/infraweave/infraweave.yaml",
	}
	kek, ok := strings.CutPrefix(run[slices.Index(run, "--env")+1], "INFRAWEAVE_SECRETS_KEK=")
	wantRun[slices.Index(wantRun, "--env")+1] = run[slices.Index(run, "--env")+1]
	if !slices.Equal(run, wantRun) || !ok || !regexp.MustCompile(`^[A-Za-z0-9+/]{43}=$`).MatchString(kek) {
		t.Errorf("the server ran with %q", run)
	}
	db := d.ran(t, "docker run -d --name "+name+"-db")
	password, _ := strings.CutPrefix(db[slices.Index(db, "-e")+1], "POSTGRES_PASSWORD=")
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(password) {
		t.Errorf("database password %q", password)
	}
	var config map[string]any
	if err := json.Unmarshal(d.config, &config); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	raw, _ := json.Marshal(ServerConfig("postgres://postgres:" + password + "@" + name + "-db:5432/infraweave?sslmode=disable"))
	_ = json.Unmarshal(raw, &want)
	if !reflect.DeepEqual(config, want) {
		t.Errorf("the server's configuration %s; want %s", d.config, raw)
	}
	lines := d.lines()
	order := []string{
		"docker network create " + name,
		"docker run -d --name " + name + "-db",
		"docker exec " + name + "-db pg_isready -h 127.0.0.1 -U postgres -d infraweave",
		"docker run -d --name " + name + " ",
		"docker port " + name + " 9090/tcp",
		"docker port " + name + " 8080/tcp",
		"docker inspect " + name + " --format {{.State.Running}}",
		"docker stop --timeout 60 " + name,
		"docker inspect " + name + " --format {{json .State.ExitCode}}",
		"docker rm --force --volumes " + name + " " + name + "-db",
		"docker network rm " + name,
	}
	at := 0
	for _, prefix := range order {
		i := slices.IndexFunc(lines[at:], func(l string) bool { return strings.HasPrefix(l, prefix) })
		if i < 0 {
			t.Fatalf("%q does not follow in\n%s", prefix, strings.Join(lines, "\n"))
		}
		at += i + 1
	}
	if n := countPrefix(lines, "docker exec "+name+"-db pg_isready"); n != 3 {
		t.Errorf("probed PostgreSQL %d times; want 3", n)
	}
	if countPrefix(lines, "docker logs") != 0 || stderr.Len() != 0 {
		t.Errorf("a passing smoke test printed the log: %q", stderr.String())
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the configuration directory %s is left: %v", dir, err)
	}
	out := stdout.String()
	if !regexp.MustCompile(`^`+regexp.QuoteMeta(settings.Reference)+` \(linux/amd64\): ready in \d+s\n`).MatchString(out) ||
		!strings.HasSuffix(out, settings.Reference+" (linux/amd64): infraweave 0.0.0-check, Go Cryptographic Module v1.0.0\n") {
		t.Errorf("printed %q", out)
	}
}

func countPrefix(lines []string, prefix string) int {
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

func TestUnitServeStartsTheAcceptancePostgres(t *testing.T) {
	if !regexp.MustCompile(`^postgres:[^@]+@sha256:[0-9a-f]{64}$`).MatchString(deps.ImagePostgres) {
		t.Errorf("deps.ImagePostgres %s is not a PostgreSQL release pinned by digest", deps.ImagePostgres)
	}
	d := newDockerFake(t)
	s := &server{issuer: SmokeURL}
	srv := s.start(t, d)
	if err := fastSmoker(d.tools(t.TempDir(), &bytes.Buffer{}, &bytes.Buffer{}), srv).smoke(t.Context(), serverSettings()); err != nil {
		t.Fatal(err)
	}
	db := d.ran(t, "docker run -d --name infraweave-smoke-")
	if db[len(db)-1] != deps.ImagePostgres || !slices.Contains(db, "POSTGRES_DB=infraweave") {
		t.Errorf("the database ran %q; want %s", db, deps.ImagePostgres)
	}
}

// failedSmoke runs the server's smoke test on d and srv and returns its
// error, what it printed to standard error and the commands it ran.
func failedSmoke(t *testing.T, ctx context.Context, d *dockerFake, m smoker, s SmokeSettings) (stderr string, lines []string, err error) {
	t.Helper()
	var buf bytes.Buffer
	m.t = d.tools(m.t.Root, &bytes.Buffer{}, &buf)
	if err = m.smoke(ctx, s); err == nil {
		t.Fatal("the smoke test passed")
	}
	return buf.String(), d.lines(), err
}

// cleanedUp fails t unless lines end with the log, when logged, and the
// removal of both containers and the network.
func cleanedUp(t *testing.T, lines []string, logged bool) {
	t.Helper()
	n := len(lines)
	if n < 3 || !strings.HasPrefix(lines[n-2], "docker rm --force --volumes infraweave-smoke-") ||
		!strings.HasPrefix(lines[n-1], "docker network rm infraweave-smoke-") ||
		strings.HasPrefix(lines[n-3], "docker logs --tail 200 infraweave-smoke-") != logged {
		t.Errorf("the smoke test ended with\n%s", strings.Join(lines, "\n"))
	}
}

func TestUnitSmokeServerFailsWhenTheServerExitsBeforeReady(t *testing.T) {
	d := newDockerFake(t)
	d.running, d.port = "false", "49153"
	stderr, lines, err := failedSmoke(t, t.Context(), d, fastSmoker(d.tools(t.TempDir(), nil, nil), nil), serverSettings())
	if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "the server exited before it was ready") {
		t.Errorf("Smoke = %v", err)
	}
	if !strings.Contains(stderr, "the server's log") {
		t.Errorf("printed %q; want the server's log", stderr)
	}
	cleanedUp(t, lines, true)
}

func TestUnitSmokeServerPrintsTheLogsAndCleansUpOnFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*dockerFake, *server, *smoker)
		want   string
	}{
		"postgres never accepts connections": {
			func(d *dockerFake, _ *server, m *smoker) { d.unready, m.database = 1<<30, 10*time.Millisecond },
			"timed out after 0s waiting for PostgreSQL to accept connections",
		},
		"never ready": {
			func(_ *dockerFake, s *server, _ *smoker) { s.unready.Store(1 << 30) },
			"timed out after 1s waiting for /readyz on the admin port",
		},
		"no port":           {func(d *dockerFake, _ *server, _ *smoker) { d.fail = "docker port" }, "docker port"},
		"no network":        {func(d *dockerFake, _ *server, _ *smoker) { d.fail = "docker network create" }, "docker network create"},
		"no database":       {func(d *dockerFake, _ *server, _ *smoker) { d.fail = "docker run -d" }, "docker run"},
		"no state":          {func(d *dockerFake, _ *server, _ *smoker) { d.fail = "docker inspect" }, "docker inspect"},
		"no stop":           {func(d *dockerFake, _ *server, _ *smoker) { d.fail = "docker stop" }, "docker stop"},
		"metadata status":   {func(_ *dockerFake, s *server, _ *smoker) { s.status = 500 }, "the API listener's OAuth metadata: 500"},
		"no published port": {func(d *dockerFake, _ *server, _ *smoker) { d.port = "" }, "no published port"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDockerFake(t)
			s := &server{issuer: SmokeURL}
			m := fastSmoker(d.tools(t.TempDir(), nil, nil), s.start(t, d))
			tc.change(d, s, &m)
			stderr, lines, err := failedSmoke(t, t.Context(), d, m, serverSettings())
			if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Smoke = %v; want %q", err, tc.want)
			}
			if !strings.Contains(stderr, "the server's log") {
				t.Errorf("printed %q; want the server's log", stderr)
			}
			cleanedUp(t, lines, true)
		})
	}

	t.Run("cancelled", func(t *testing.T) {
		d := newDockerFake(t)
		s := &server{issuer: SmokeURL}
		s.unready.Store(1 << 30)
		ctx, cancel := context.WithCancel(t.Context())
		m := fastSmoker(d.tools(t.TempDir(), nil, nil), s.start(t, d))
		m.poll = time.Hour
		d.hook = func(line string) {
			if strings.Contains(line, "{{.State.Running}}") {
				cancel()
			}
		}
		_, lines, err := failedSmoke(t, ctx, d, m, serverSettings())
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Smoke = %v; want the cancellation", err)
		}
		cleanedUp(t, lines, true)
	})
}

func TestUnitSmokeServerRefusesAnotherIssuer(t *testing.T) {
	d := newDockerFake(t)
	s := &server{issuer: "http://elsewhere.test"}
	m := fastSmoker(d.tools(t.TempDir(), nil, nil), s.start(t, d))
	_, lines, err := failedSmoke(t, t.Context(), d, m, serverSettings())
	if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "the API listener's OAuth metadata: 200") ||
		!strings.Contains(err.Error(), "elsewhere.test") {
		t.Errorf("Smoke = %v", err)
	}
	if countPrefix(lines, "docker stop") != 0 {
		t.Error("the server was stopped as if it had passed")
	}
	cleanedUp(t, lines, true)
}

func TestUnitSmokeServerRefusesANonZeroExitOnSIGTERM(t *testing.T) {
	d := newDockerFake(t)
	d.exitCode = "137"
	s := &server{issuer: SmokeURL}
	m := fastSmoker(d.tools(t.TempDir(), nil, nil), s.start(t, d))
	_, lines, err := failedSmoke(t, t.Context(), d, m, serverSettings())
	if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "the server exited 137 on SIGTERM") {
		t.Errorf("Smoke = %v", err)
	}
	cleanedUp(t, lines, true)
}

func TestUnitSmokeServerReportsACleanupThatFails(t *testing.T) {
	for name, tc := range map[string]struct {
		fail, exitCode string
		want           []string
	}{
		"containers left after a pass": {"docker rm", "0", []string{"remove containers infraweave-smoke-"}},
		"network left after a pass":    {"docker network rm", "0", []string{"remove network infraweave-smoke-"}},
		"no log after a failure":       {"docker logs", "137", []string{"the server exited 137 on SIGTERM", "print the server's log"}},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDockerFake(t)
			d.fail, d.exitCode = tc.fail, tc.exitCode
			s := &server{issuer: SmokeURL}
			m := fastSmoker(d.tools(t.TempDir(), nil, nil), s.start(t, d))
			_, lines, err := failedSmoke(t, t.Context(), d, m, serverSettings())
			for _, want := range tc.want {
				if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), want) {
					t.Errorf("Smoke = %v; want %q", err, want)
				}
			}
			if countPrefix(lines, "docker rm --force --volumes") != 1 || countPrefix(lines, "docker network rm") != 1 {
				t.Errorf("a failed step stopped the cleanup:\n%s", strings.Join(lines, "\n"))
			}
		})
	}
}

func TestUnitServerConfigKeepsTheListenerDefaults(t *testing.T) {
	dsn := "postgres://u:p@db:5432/infraweave"
	want := map[string]any{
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
	got := ServerConfig(dsn)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ServerConfig = %v; want %v", got, want)
	}
	serverSection, _ := got["server"].(map[string]any)
	for _, key := range []string{"listen", "admin_listen"} {
		if _, ok := serverSection[key]; ok {
			t.Errorf("the configuration sets server.%s, which the image's exposed ports assume is the default", key)
		}
	}
}

func TestUnitHostPort(t *testing.T) {
	for output, want := range map[string]int{"127.0.0.1:49153\n": 49153, "0.0.0.0:1\n[::]:2\n": 1, "[::1]:7\n": 7} {
		if got, err := HostPort(output); err != nil || got != want {
			t.Errorf("HostPort(%q) = %d, %v; want %d", output, got, err, want)
		}
	}
	for _, output := range []string{"", ":80\n", "127.0.0.1:x\n"} {
		if _, err := HostPort(output); !errors.Is(err, ErrImage) {
			t.Errorf("HostPort(%q) = %v; want a refusal", output, err)
		}
	}
}
