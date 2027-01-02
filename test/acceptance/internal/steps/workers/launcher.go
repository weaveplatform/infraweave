package workers

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/cucumber/godog"
	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/internal/agent/executor/docker"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// launcherSteps run real launchers of a @docker scenario's pools: each an
// infraweave launcher process with coverage, which reaches the server
// through the scenario's relay and runs its runs in containers on the
// suite's Docker daemon, mounting the Linux build of infraweave as their
// runner. A run's image is its stack's, else the runner image of the
// scenario's tool, @terraform's or @tofu's, else RunnerImage; a launcher
// of a @terraform or @tofu scenario downloads and verifies the tool
// from the suite's tool mirror, and of a @terragrunt one Terragrunt too,
// or, once the scenario says so, a tool's build altered on its way, which
// fails the verification. {launcher.arch} is the architecture the
// launchers download builds for. The relay records each call and holds the
// runners' reports on demand, so a run stays on its worker while the
// scenario kills the launcher; a run's container reaches the API through
// it at {relay.url}. {runner.spacelift} names Spacelift's public runner
// image as test/deps pins it, for a stack to run in.
//
// ref: decision 0008 § "The launcher and the runner"
// ref: decision 0016
type launcherSteps struct {
	w *harness.World
	// label names the scenario's forwarder and run containers, which its
	// end removes.
	label       string
	relay       *harness.Relay
	network     string
	launchers   map[string]*launcher
	publicPools map[string]bool
	// tampered names the tool whose build the scenario's launchers
	// download altered, through tamperer, a mirror of the suite's.
	tampered string
	tamperer *httptest.Server
	// Request limits override the launcher defaults when the scenario
	// needs to prove their propagation into a run.
	maxRequestsPerSecond  int
	maxRequestsBurst      int
	initializationPolicy  string
	initializationEngine  string
	initializationTimeout string
	// phaseInputs gives the launchers started from now on the fixture's
	// phase-scoped inputs.
	phaseInputs bool
	// traces is the collector the launchers started from now on send their
	// runs' traces to; empty for none.
	traces string
	// telemetry is the collector they send their metrics and logs to; empty
	// for none.
	telemetry string
	// hostFiles are the host files, by name, that the launchers started
	// from now on mount into every run.
	hostFiles map[string]hostFile
}

// launcher is one launcher of the scenario: its process, the directory
// that holds its configuration and cache, and the configuration a restart
// starts it with again.
type launcher struct {
	srv    *harness.Server
	dir    string
	config []byte
	// env is the process environment the launcher adds to the suite's.
	env []string
}

func (l *launcherSteps) register(sc *godog.ScenarioContext) {
	l.launchers = map[string]*launcher{}
	l.publicPools = map[string]bool{}
	l.hostFiles = map[string]hostFile{}
	l.w.IDs["runner.spacelift"] = deps.ImageSpaceliftRunnerTerraform
	l.w.IDs["runner.terraform"] = harness.RunnerTerraform
	l.w.IDs["runner.opentofu"] = harness.RunnerOpenTofu
	l.w.IDs["runner.test-support"] = harness.RunnerImage
	sc.Step(`^the answer is the pinned Terraform runner image$`, func() error {
		return harness.Answered(l.w.Last(), "default runner image", strconv.Quote(harness.RunnerTerraform))
	})
	sc.Step(`^the launchers started from now on evaluate a (REGO_V0|REGO_V1) initialization policy(?: within (\d+s))?:$`,
		func(engine, timeout string, body *godog.DocString) {
			l.initializationEngine, l.initializationPolicy, l.initializationTimeout = engine, body.Content, timeout
		})
	harness.ProcessOnly(sc, `^the run "(\w+)" eventually runs an initialization command$`, l.commandRuns)
	harness.ProcessOnly(sc, `^the run "(\w+)" still has an initialization command container$`, l.commandLeft)
	harness.ProcessOnly(sc, `^the run "(\w+)" eventually has no initialization command container$`, l.noCommand)
	sc.Step(`^the launcher "(\w+)" is stopped$`, l.stop)
	harness.ProcessOnly(sc, `^the run "(\w+)" has no run container$`, l.noContainer)
	sc.Step(`^the launcher "(\w+)" masked its initialization token in print and reports$`, l.initializationMasked)
	harness.ProcessOnly(sc, `^the run "(\w+)" never started a container$`, l.noRunContainer)
	l.registerPhaseInputs(sc)
	l.registerMetrics(sc)
	l.registerHostFiles(sc)
	l.signed(sc)
	sc.After(l.end)
	sc.Step(`^two infraweave servers, A and B, on one database, with the settings '([^']*)'$`,
		l.servers)
	harness.ProcessOnly(sc, `^two infraweave servers, A and B, on one database, with an operator key and the settings '([^']*)'$`,
		func(ctx context.Context, raw string) error {
			l.w.Settings["auth"] = harness.OperatorAuth()
			return l.servers(ctx, raw)
		})
	harness.ProcessOnly(sc, `^server (A|B) restarts$`, l.restartServer)
	harness.ProcessOnly(sc, `^token "(\w+)" starts the public launcher "(\w+)" of the pool "(\w+)" with the key of "(\w+)" through ([AB])$`,
		func(ctx context.Context, token, name, pool, csr, replica string) error {
			l.publicPools[pool] = true
			return l.startWithImage(ctx, token, name, pool, csr, harness.RunnerTerraform, replica)
		})
	sc.Step(`^the launchers started from now on set the run request limits to (\d+) per second and a burst of (\d+)$`,
		func(rate, burst int) { l.maxRequestsPerSecond, l.maxRequestsBurst = rate, burst })
	harness.ProcessOnly(sc,
		`^token "(\w+)" starts the launcher "(\w+)" of the pool "(\w+)" with the key of "(\w+)"`+
			`(, which keeps sensitive outputs' values,)?(?:, whose no-log timeout is (\d+s),)? through ([AB])$`,
		l.start,
	)
	harness.ProcessOnly(sc, `^token "(\w+)" starts the launcher "(\w+)" of the pool "(\w+)" with the key of "(\w+)", without a default runner image through ([AB])$`,
		func(ctx context.Context, token, name, pool, csr, replica string) error {
			return l.startWithImage(ctx, token, name, pool, csr, "", replica)
		})
	harness.ProcessOnly(sc, `^token "(\w+)" starts the launcher "(\w+)" of the pool "(\w+)" with the key of "(\w+)", whose default runner image is "([^"]+)" through ([AB])$`,
		l.startWithImage)
	harness.ProcessOnly(sc, `^the run "(\w+)"'s container started from the image "([^"]+)"$`, l.runImage)
	sc.Step(`^the launchers started from now on send their runs' traces to "([^"]*)"$`,
		func(collector string) { l.traces = l.w.Resolve(collector) })
	sc.Step(`^the launchers started from now on download (\w+)'s build altered$`,
		func(tool string) { l.tampered = tool })
	harness.ProcessOnly(sc, `^the tool mirror serves the pinned previous (Terraform|OpenTofu) release kept as "(\w+)"$`,
		l.previousRelease)
	sc.Step(`^the launcher "(\w+)" is killed$`, l.kill)
	harness.ProcessOnly(sc, `^the launcher "(\w+)" starts again and resumes its worker$`, l.restart)
	sc.Step(`^the relay holds the runners' reports$`, func() { l.relay.Hold() })
	sc.Step(`^the relay releases the runners' reports$`, func() { l.relay.Release() })
	sc.Step(`^the relay holds a report of the run "(\w+)"$`, l.holds)
	sc.Step(`^the relay passed "([A-Z]+) ([^"]+)" answered (\d+)$`, l.passed)
	sc.Step(
		`^token "(\w+)" eventually reads the worker "(\w+)" of the pool "(\w+)" as "([A-Z]+)" through ([AB])$`,
		l.worker,
	)
	sc.Step(`^the answer's history is the states "([^"]*)"$`, l.history)
	sc.Step(`^the answer's last state transition's note is "([^"]*)"$`, l.note)
	sc.Step(`^the answer's last state transition's note is '([^']*)'$`, l.note)
	sc.Step(`^the answer's last state transition's note starts with '([^']*)'$`, l.noteStarts)
	sc.Step(`^the answer's last state transition's note contains '([^']*)'$`, l.noteContains)
}

// previousRelease adds an older verified archive to the existing mirror,
// so a custom version constraint downloads that release through the same
// launcher verification path as the latest release.
func (l *launcherSteps) previousRelease(ctx context.Context, tool, name string) error {
	t := deps.TerraformPrevious
	if tool == "OpenTofu" {
		t = deps.OpenTofuPrevious
	}
	if l.w.IDs[name] != t.Version {
		return fmt.Errorf("%w: %s catalogue's preceding release %s differs from pin %s",
			harness.ErrStep, tool, l.w.IDs[name], t.Version)
	}
	host, err := l.w.Suite.Launchers(ctx)
	if err != nil {
		return err
	}
	_, err = host.Mirror(ctx, l.w.Suite.Deps, t)
	return err //nolint:wrapcheck // the mirror names the release
}

// servers starts the scenario's two servers with the top-level sections
// raw names, a JSON object of sections by their key.
func (l *launcherSteps) servers(ctx context.Context, raw string) error {
	var sections map[string]map[string]any
	if err := json.Unmarshal([]byte(raw), &sections); err != nil {
		return fmt.Errorf("%w: the settings %s: %w", harness.ErrStep, raw, err)
	}
	maps.Copy(l.w.Settings, sections)
	return l.w.TwoReplicas(ctx)
}

// restartServer stops the server replica and starts another in its
// place with the scenario's settings, on the same database, so what the
// replica answers afterwards it reads from storage. The new process
// listens on its own ports, so a launcher that reached the old one
// through its relay no longer reaches this replica.
func (l *launcherSteps) restartServer(ctx context.Context, replica string) error {
	w := l.w
	i := slices.Index([]string{"A", "B"}, replica)
	if i >= len(w.Servers) {
		return fmt.Errorf("%w: no server %s to restart", harness.ErrStep, replica)
	}
	if err := w.Servers[i].Stop(ctx); err != nil {
		return err //nolint:wrapcheck // the harness names the stop
	}
	if err := w.Start(ctx, nil); err != nil {
		return err //nolint:wrapcheck // the harness names the start
	}
	last := len(w.Servers) - 1
	w.Servers[i], w.Servers[last] = w.Servers[last], w.Servers[i]
	return nil
}

// start starts a launcher of the pool kept as pool, with the private key
// of the request kept as csr, through the relay to replica, which it
// starts on first use; keeps, when not empty, turns its
// sensitive_output_upload on, and quiet, when not empty, is its
// log_timeout. The pool token token reads names the relay
// as its endpoint, as a pool token names the server a launcher reaches.
// The launcher's worker is kept as name once it registers.
func (l *launcherSteps) start(ctx context.Context, token, name, pool, csr, keeps, quiet, replica string) error {
	return l.startConfigured(ctx, token, name, pool, csr, keeps, quiet, replica, nil)
}

// startWithImage overrides the scenario's usual image default, omitting the
// setting entirely for an empty image so the vendor fallback is exercised.
func (l *launcherSteps) startWithImage(ctx context.Context, token, name, pool, csr, image, replica string) error {
	image = l.w.Resolve(image)
	return l.startConfigured(ctx, token, name, pool, csr, "", "", replica, &image)
}

func (l *launcherSteps) startConfigured(ctx context.Context, token, name, pool, csr, keeps, quiet, replica string, image *string) error {
	w := l.w
	host, err := w.Suite.Launchers(ctx)
	if err != nil {
		return err
	}
	if l.relay == nil {
		srv := w.Servers[slices.Index([]string{"A", "B"}, replica)]
		if l.relay, err = harness.StartRelay(ctx, srv.API); err != nil {
			return err
		}
		l.label = kernel.NewULID().String()
		if l.network, err = host.Network(ctx, l.label, w.Ports(l.relay.Port)...); err != nil {
			return err
		}
		w.IDs["relay.url"] = l.relay.URL
		w.Relay = l.relay
	}
	poolToken, err := l.poolToken(ctx, token, pool, replica)
	if err != nil {
		return err
	}
	dir := filepath.Join(w.Dir, "launcher-"+name)
	if err := os.MkdirAll(filepath.Join(dir, "cache"), 0o750); err != nil {
		return fmt.Errorf("launcher dir: %w", err)
	}
	key, err := x509.MarshalPKCS8PrivateKey(l.w.Keys[csr])
	if err != nil {
		return fmt.Errorf("%w: the key of %q: %w", harness.ErrStep, csr, err)
	}
	keyFile := filepath.Join(dir, "pool.key")
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{
		Type: "PRIVATE KEY", Bytes: key,
	}), 0o600); err != nil {
		return fmt.Errorf("launcher key: %w", err)
	}
	settings := map[string]any{
		"token":                poolToken,
		"private_key":          keyFile,
		"poll_timeout":         "5s",
		"cache_dir":            filepath.Join(dir, "cache"),
		"admin_listen":         "127.0.0.1:0",
		"default_runner_image": harness.RunnerImage,
		"docker": map[string]any{
			"network": l.network, "runner_binary": host.Runner,
		},
	}
	if l.initializationPolicy != "" {
		path := filepath.Join(dir, "initialization.rego")
		if err := os.WriteFile(path, []byte(l.initializationPolicy), 0o600); err != nil {
			return fmt.Errorf("write launcher initialization policy: %w", err)
		}
		settings["initialization_policy"] = path
		settings["initialization_policy_engine"] = l.initializationEngine
		if l.initializationTimeout != "" {
			settings["initialization_timeout"] = l.initializationTimeout
		}
	}
	if ca := w.CAFile(); ca != "" {
		settings["ca_file"] = ca
	}
	if l.maxRequestsPerSecond != 0 {
		settings["max_requests_per_second"] = l.maxRequestsPerSecond
		settings["max_requests_burst"] = l.maxRequestsBurst
	}
	if l.traces != "" {
		settings["telemetry"] = map[string]any{"otlp": map[string]any{"endpoint": l.traces}}
	}
	if l.telemetry != "" {
		settings["telemetry"] = map[string]any{
			"metrics": map[string]any{"exporter": "otlp"}, "logs": map[string]any{"exporter": "otlp"},
			"otlp": map[string]any{"endpoint": l.telemetry},
		}
	}
	if keeps != "" {
		settings["sensitive_output_upload"] = true
	}
	var env []string
	if l.phaseInputs {
		if env, err = hostPhaseInputs(dir, settings); err != nil {
			return err
		}
	}
	l.hostFileMounts(settings)
	if quiet != "" {
		settings["log_timeout"] = quiet
	}
	w.IDs["launcher.arch"] = host.Arch
	for _, t := range scenarioTools {
		if !slices.Contains(w.Tags, t.tag) {
			continue
		}
		mirror, err := host.Mirror(ctx, w.Suite.Deps, t.tool)
		if err != nil {
			return err //nolint:wrapcheck // names the release
		}
		if t.tool.Name == l.tampered && l.tamperer == nil {
			l.tamperer = harness.TamperedMirror(mirror, t.tool, host.Arch)
		}
		settings["tool_mirror"] = mirror
		if l.tamperer != nil {
			settings["tool_mirror"] = l.tamperer.URL
		}
		if t.image == "" {
			continue
		}
		if err := host.EnsureRunnerImage(ctx, t.image); err != nil {
			return err //nolint:wrapcheck // names the image
		}
		settings["default_runner_image"] = t.image
	}
	if image != nil {
		if *image == harness.RunnerTerraform || *image == harness.RunnerOpenTofu {
			if err := host.EnsureRunnerImage(ctx, *image); err != nil {
				return err //nolint:wrapcheck // names the image
			}
		}
		delete(settings, "default_runner_image")
		if *image != "" {
			settings["default_runner_image"] = *image
		}
	}
	config, err := yaml.Marshal(map[string]any{"launcher": settings})
	if err != nil {
		return fmt.Errorf("launcher config: %w", err)
	}
	l.launchers[name] = &launcher{dir: dir, config: config, env: env}
	return l.run(ctx, name)
}

// runImage reads the container's actual creation image through Docker,
// while the relay keeps it alive, and retains that observation as evidence.
func (l *launcherSteps) runImage(ctx context.Context, run, want string) error {
	host, err := l.w.Suite.Launchers(ctx)
	if err != nil {
		return err
	}
	image, err := host.RunImage(ctx, l.w.IDs[run])
	if err != nil {
		return err
	}
	l.w.IDs[run+".image"] = image
	if image != l.w.Resolve(want) {
		return fmt.Errorf("%w: run %s's container started from %q, want %q",
			harness.ErrStep, run, image, want)
	}
	return nil
}

// scenarioTools are the tools a scenario's tags name, with the runner
// image each runs in; Terragrunt runs in the image of the tool it drives,
// so it names none, and it comes after that tool, whose mirror it shares.
var scenarioTools = []struct {
	tag, image string
	tool       deps.Tool
}{
	{"@terraform", harness.RunnerTerraform, deps.Terraform},
	{"@tofu", harness.RunnerOpenTofu, deps.OpenTofu},
	{"@terragrunt", "", deps.Terragrunt},
}

// poolToken reads the pool kept as pool through replica with token and
// answers its pool token with the relay as its endpoint.
func (l *launcherSteps) poolToken(ctx context.Context, token, pool, replica string) (string, error) {
	path := "/api/v1/worker-pools/" + l.w.IDs[pool]
	if l.publicPools[pool] {
		path = "/operator/v1/public-worker-pool"
	}
	if err := l.w.SendAs(ctx, `token "`+token+`"`, http.MethodGet, path, "", replica); err != nil {
		return "", err
	}
	r := l.w.Last()
	var p struct {
		Config string `json:"config"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &p) != nil {
		return "", fmt.Errorf("%w: the pool answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	raw, err := base64.StdEncoding.DecodeString(p.Config)
	if err != nil {
		return "", fmt.Errorf("%w: the pool token: %w", harness.ErrStep, err)
	}
	var t map[string]any
	if err := json.Unmarshal(raw, &t); err != nil {
		return "", fmt.Errorf("%w: the pool token: %w", harness.ErrStep, err)
	}
	t["endpoint"] = l.relay.URL
	raw, err = json.Marshal(t)
	if err != nil {
		return "", fmt.Errorf("the pool token: %w", err)
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

// run starts the launcher name's process and waits until its worker
// registers, which keeps the worker its cache names as name.
func (l *launcherSteps) run(ctx context.Context, name string) error {
	w, ln := l.w, l.launchers[name]
	host, err := w.Suite.Launchers(ctx)
	if err != nil {
		return err
	}
	bin, err := harness.Binary(ctx)
	if err != nil {
		return err
	}
	if ln.srv, err = harness.StartLauncher(ctx, bin, ln.dir, w.CoverDir, ln.config,
		host.Host, slices.Concat(w.Environment(), w.LauncherEnvironment(), ln.env)...); err != nil {
		return err
	}
	//nolint:wrapcheck // names what it waited for
	return deps.Eventually(
		ctx,
		"the launcher "+name+" to register",
		func(ctx context.Context) (bool, error) {
			if ok, err := probe(ctx, "http://"+ln.srv.Admin+"/startupz"); !ok {
				return false, err
			}
			worker, err := l.cached(name)
			if err != nil {
				return false, err
			}
			l.w.IDs[name] = worker
			return true, nil
		},
	)
}

// cached is the worker the launcher name's cache names.
func (l *launcherSteps) cached(name string) (string, error) {
	b, err := repofiles.Read(l.w.Suite.T, filepath.Join(l.launchers[name].dir, "cache", "worker.json"))
	if err != nil {
		return "", fmt.Errorf("the launcher's cache: %w", err)
	}
	var st struct {
		Worker string `json:"worker"`
	}
	if err := json.Unmarshal(b, &st); err != nil || st.Worker == "" {
		return "", fmt.Errorf("%w: the launcher's cache holds %s", harness.ErrStep, b)
	}
	return st.Worker, nil
}

// probe reports whether a GET of url answers 200.
func probe(ctx context.Context, url string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, fmt.Errorf("probe: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("probe: %w", err)
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK, nil
}

// kill ends the launcher name with SIGKILL, so it neither deregisters nor
// stops its run's container.
func (l *launcherSteps) kill(ctx context.Context, name string) error {
	srv := l.launchers[name].srv
	if err := srv.Signal(syscall.SIGKILL); err != nil {
		return err
	}
	_, err := srv.ExitCode(ctx)
	return err
}

// stop stops the launcher name with SIGTERM, which cancels what it is
// doing, and waits for it to exit.
func (l *launcherSteps) stop(ctx context.Context, name string) error {
	return l.launchers[name].srv.Stop(ctx) //nolint:wrapcheck // names the process
}

// restart starts the launcher name again on its configuration and cache,
// and checks that it resumed the worker it had.
func (l *launcherSteps) restart(ctx context.Context, name string) error {
	before := l.w.IDs[name]
	if err := l.run(ctx, name); err != nil {
		return err
	}
	if got := l.w.IDs[name]; got != before {
		return fmt.Errorf("%w: the launcher registered the worker %s, not %s", harness.ErrStep, got,
			before)
	}
	return nil
}

func (l *launcherSteps) holds(ctx context.Context, run string) error {
	id := l.w.IDs[run]
	//nolint:wrapcheck // names what it waited for
	return deps.Eventually(
		ctx,
		"the relay to hold a report of "+run,
		func(context.Context) (bool, error) {
			return l.relay.Held(id) > 0, nil
		},
	)
}

// passed checks that the relay passed a call of method to path, with the
// scenario's keys resolved, that answered status.
func (l *launcherSteps) passed(method, path string, status int) error {
	path = l.w.Resolve(path)
	calls := l.relay.Calls()
	if slices.Contains(calls, harness.Call{Method: method, Path: path, Status: status}) {
		return nil
	}
	return fmt.Errorf(
		"%w: the relay passed no %s %s answered %d: %+v",
		harness.ErrStep,
		method,
		path,
		status,
		calls,
	)
}

// worker reads the workers of the pool kept as pool through replica with
// token until the worker kept as name has status, or, for GONE, until the
// pool has no such worker.
func (l *launcherSteps) worker(ctx context.Context, token, name, pool, status, replica string) error {
	//nolint:wrapcheck // names what it waited for
	return deps.Eventually(
		ctx,
		"the worker "+name+" to be "+status,
		func(ctx context.Context) (bool, error) {
			if err := l.w.SendAs(ctx, `token "`+token+`"`, http.MethodGet,
				"/api/v1/worker-pools/"+l.w.IDs[pool]+"/search-workers?input=%7B%7D", "",
				replica); err != nil {
				return false, err
			}
			r := l.w.Last()
			var page struct {
				Edges []struct {
					Node struct {
						ID     string `json:"id"`
						Status string `json:"status"`
					} `json:"node"`
				} `json:"edges"`
			}
			if r.Status != http.StatusOK || json.Unmarshal(r.Body, &page) != nil {
				return false, fmt.Errorf("%w: answered %d %s", harness.ErrStep, r.Status, r.Body)
			}
			for _, e := range page.Edges {
				if e.Node.ID == l.w.IDs[name] {
					return e.Node.Status == status, nil
				}
			}
			return status == "GONE", nil
		},
	)
}

// transitions are the last answer's, a run's, history, oldest first.
func (l *launcherSteps) transitions() ([]struct {
	State string  `json:"state"`
	Note  *string `json:"note"`
}, error,
) {
	var run struct {
		History []struct {
			State string  `json:"state"`
			Note  *string `json:"note"`
		} `json:"history"`
	}
	r := l.w.Last()
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &run) != nil || len(run.History) == 0 {
		return nil, fmt.Errorf("%w: no run's history in %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return run.History, nil
}

// history checks the states of the last answer's history, a run's, oldest
// first, against want, comma-separated.
func (l *launcherSteps) history(want string) error {
	h, err := l.transitions()
	if err != nil {
		return err
	}
	states := make([]string, len(h))
	for i, t := range h {
		states[i] = t.State
	}
	if got := strings.Join(states, ", "); got != want {
		return fmt.Errorf("%w: the history is %s, want %s", harness.ErrStep, got, want)
	}
	return nil
}

func (l *launcherSteps) note(want string) error {
	h, err := l.transitions()
	if err != nil {
		return err
	}
	if last := h[len(h)-1]; last.Note == nil || *last.Note != l.w.Resolve(want) {
		return fmt.Errorf("%w: the last transition is %+v", harness.ErrStep, last)
	}
	return nil
}

// noteStarts checks that the note of the last transition of the run the
// answer reads starts with want, for a note that ends with what the
// scenario cannot know, such as a download's SHA-256.
func (l *launcherSteps) noteStarts(want string) error {
	h, err := l.transitions()
	if err != nil {
		return err
	}
	last := h[len(h)-1]
	if last.Note == nil || !strings.HasPrefix(*last.Note, l.w.Resolve(want)) {
		note := "none"
		if last.Note != nil {
			note = strconv.Quote(*last.Note)
		}
		return fmt.Errorf("%w: the last transition is %s, with the note %s", harness.ErrStep,
			last.State, note)
	}
	return nil
}

// noteContains checks a setting pointer inside a note whose transport
// context precedes the underlying configuration refusal.
func (l *launcherSteps) noteContains(want string) error {
	h, err := l.transitions()
	if err != nil {
		return err
	}
	last := h[len(h)-1]
	if last.Note == nil || !strings.Contains(*last.Note, l.w.Resolve(want)) {
		return fmt.Errorf("%w: the last transition's note lacks %s", harness.ErrStep, want)
	}
	return nil
}

// end stops the scenario's launchers, leaving the evidence of a failed
// scenario beside the servers', removes the containers its launchers and
// forwarder started, and closes the relay.
func (l *launcherSteps) end(ctx context.Context, _ *godog.Scenario, failed error) (context.Context, error) {
	ctx = context.WithoutCancel(ctx)
	if l.relay == nil {
		return ctx, nil
	}
	w := l.w
	host, err := w.Suite.Launchers(ctx)
	for name, ln := range l.launchers {
		if ln.srv == nil {
			continue
		}
		if stopErr := ln.srv.Stop(ctx); stopErr != nil && !errors.Is(stopErr, harness.ErrExited) {
			err = errors.Join(err, stopErr)
		}
		if failed != nil {
			dir := filepath.Join(w.Suite.Out, harness.Slug(w.Name), "launcher-"+name)
			err = errors.Join(err, os.MkdirAll(dir, 0o750), ln.srv.Evidence(dir))
		}
		if worker := l.w.IDs[name]; worker != "" && err == nil {
			err = errors.Join(host.Remove(ctx, docker.LabelWorker, worker), host.Remove(ctx, docker.LabelCommandWorker, worker))
		}
	}
	if failed != nil {
		calls, _ := json.MarshalIndent(l.relay.Calls(), "", "  ")
		dir := filepath.Join(w.Suite.Out, harness.Slug(w.Name))
		err = errors.Join(err, os.MkdirAll(dir, 0o750),
			os.WriteFile(filepath.Join(dir, "relay.json"), calls, 0o600))
	}
	if err == nil {
		err = host.Remove(ctx, harness.LabelScenario, l.label)
	}
	if l.tamperer != nil {
		l.tamperer.Close()
	}
	return ctx, errors.Join(err, l.relay.Close(ctx))
}
