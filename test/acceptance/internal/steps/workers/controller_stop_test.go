package workers

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// The fake kubectl's settings: the file it appends each call's arguments
// to, one line each, and an argument that makes the call fail.
const (
	fakeKubectlLog  = "INFRAWEAVE_FAKE_KUBECTL_LOG"
	fakeKubectlFail = "INFRAWEAVE_FAKE_KUBECTL_FAIL"
)

// TestMain runs the package's tests or, started as kubectl, the fake
// kubectl that kubectlOnPath puts on PATH.
func TestMain(m *testing.M) {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "kubectl" {
		os.Exit(fakeKubectl(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeKubectl answers as a workers namespace holding the Deployment
// infraweave-workers of two replicas whose controller Pods are gone once
// it is scaled to zero, and records the call. A call holding the argument
// fakeKubectlFail names exits 1.
func fakeKubectl(args []string) int {
	f, err := os.OpenFile(os.Getenv(fakeKubectlLog), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 2
	}
	_, _ = fmt.Fprintln(f, strings.Join(args, " "))
	_ = f.Close()
	if fail := os.Getenv(fakeKubectlFail); fail != "" && slices.Contains(args, fail) {
		_, _ = fmt.Fprintln(os.Stderr, "error: the fake cluster refuses", fail)
		return 1
	}
	if slices.Contains(args, "deployments") {
		fmt.Println("infraweave-workers=2")
	}
	return 0
}

// kubectlOnPath puts the test binary on a PATH of its own as kubectl and
// returns the file its calls are recorded in.
func kubectlOnPath(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	name := "kubectl"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.Link(exe, filepath.Join(dir, name)); err != nil {
		raw, err := os.ReadFile(exe) //nolint:forbidigo,gosec // the test binary, not a repository file
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o700); err != nil { //nolint:gosec // an executable
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	log := filepath.Join(t.TempDir(), "kubectl-calls")
	t.Setenv(fakeKubectlLog, log)
	return log
}

// kubectlCalls are the recorded calls, each its arguments after the
// kubeconfig and namespace, which every call must name first.
func kubectlCalls(t *testing.T, log string) []string {
	t.Helper()
	raw, err := repofiles.Read(t, log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	prefix := "--kubeconfig /run/aws/kubeconfig.json -n " + attachedNamespace + " "
	var out []string
	for line := range strings.Lines(string(raw)) {
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, prefix)
		if !ok {
			t.Errorf("kubectl %s does not name the kubeconfig and namespace first", line)
		}
		out = append(out, rest)
	}
	return out
}

// stopFeature stops aws's controller in each gherkin feature scenario:
// one then fails, one starts it again, and one fails at the scale.
const stopFeature = `Feature: A stopped worker controller
  Scenario: The scenario fails while the controller is stopped
    Given the worker controller of the worker pool cloud "aws" is stopped
    Then the scenario fails

  Scenario: The scenario starts the controller again
    Given the worker controller of the worker pool cloud "aws" is stopped
    When the worker controller of the worker pool cloud "aws" is started again
`

// Calls of one stop and one start of the controller.
var (
	stopCalls = []string{
		`get deployments -o jsonpath={range .items[*]}{.metadata.name}={.spec.replicas}{"\n"}{end}`,
		"scale deployment --all --replicas=0",
		"get pods -l app.kubernetes.io/component=worker-controller -o name",
	}
	startCalls = []string{
		"scale deployment infraweave-workers --replicas=2",
		"wait --for=condition=Available deployment/infraweave-workers --timeout=5m0s",
	}
)

// runStopFeature runs feature's gherkin feature scenarios, each on new
// attached steps of w, and returns godog's status.
func runStopFeature(w *harness.World, feature string) int {
	return godog.TestSuite{
		ScenarioInitializer: func(sc *godog.ScenarioContext) {
			(&attachedSteps{w: w}).register(sc)
			sc.Step(`^the scenario fails$`, func() error { return errors.New("the scenario fails") })
		},
		Options: &godog.Options{
			Format: "progress", Output: io.Discard, Strict: true, Concurrency: 1,
			FeatureContents: []godog.Feature{{Name: "stopped.feature", Contents: []byte(feature)}},
		},
	}.Run()
}

func TestUnitAStoppedControllerIsAlwaysStartedAgain(t *testing.T) {
	log := kubectlOnPath(t)
	w := attachedWorld(t.TempDir())
	if status := runStopFeature(w, stopFeature); status != 1 {
		t.Errorf("godog = %d, want 1 for the failing gherkin feature scenario", status)
	}
	want := slices.Concat(stopCalls, startCalls, stopCalls, startCalls)
	if got := kubectlCalls(t, log); !slices.Equal(got, want) {
		t.Errorf("kubectl ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeKubectlFail, "--all")
	if status := runStopFeature(w, `Feature: A stop that fails
  Scenario: The scale to zero is refused
    Given the worker controller of the worker pool cloud "aws" is stopped
`); status != 1 {
		t.Errorf("godog = %d, want 1 for the refused scale", status)
	}
	if got, want := kubectlCalls(t, log), slices.Concat(stopCalls[:2], startCalls); !slices.Equal(got, want) {
		t.Errorf("kubectl ran %q after a refused scale, want %q", got, want)
	}
}

func TestUnitAControllerStepNamesWhatItCannotReach(t *testing.T) {
	log := kubectlOnPath(t)
	w := attachedWorld(t.TempDir())
	a := &attachedSteps{w: w}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"no kubeconfig", a.stopController(t.Context(), "azure"), "the workers entry of the worker pool cloud azure names no kubeconfig"},
		{"no entry", a.stopController(t.Context(), "gcp"), "the run attached no pool on the worker pool cloud gcp"},
		{"not stopped", a.startController(t.Context(), "aws"), "the worker controller on aws was not stopped"},
	} {
		if !errors.Is(tc.err, harness.ErrStep) || !strings.Contains(tc.err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, tc.err, tc.want)
		}
	}
	t.Setenv(fakeKubectlFail, "deployments")
	if err := a.stopController(t.Context(), "aws"); !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "the fake cluster refuses deployments") ||
		strings.Contains(err.Error(), "kubeconfig.json") {
		t.Errorf("a refused listing = %v, want kubectl's error without the kubeconfig", err)
	}
	if err := a.restoreAll(t.Context()); err != nil || len(kubectlCalls(t, log)) != 1 {
		t.Errorf("a stop that recorded nothing restored: %v, %q", err, kubectlCalls(t, log))
	}
	t.Setenv(fakeKubectlFail, "")
	w.Suite.Deployment = nil
	if err := a.stopController(t.Context(), "aws"); !errors.Is(err, harness.ErrStep) {
		t.Errorf("no manifest = %v", err)
	}
}

func TestUnitARestoreThatFailsFailsTheScenario(t *testing.T) {
	kubectlOnPath(t)
	a := &attachedSteps{w: attachedWorld(t.TempDir())}
	if err := a.stopController(t.Context(), "aws"); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeKubectlFail, "--for=condition=Available")
	if err := a.restoreAll(t.Context()); err == nil || !strings.Contains(err.Error(), "start the worker controller on aws again") {
		t.Errorf("a restore whose wait fails = %v", err)
	}
	if err := a.restoreAll(t.Context()); err != nil {
		t.Errorf("a second restore = %v, want nothing left to restore", err)
	}
}

func TestUnitAnUnclaimedRunWaitsQueuedOrReadyOnNoWorker(t *testing.T) {
	t.Parallel()
	w := attachedWorld(t.TempDir())
	w.IDs = map[string]string{"rp": "01JRUNP", "rq": "01JRUNQ", "rr": "01JRUNR"}
	w.API = runsAPI(t, map[string][]string{"01JRUNP": {"QUEUED", "READY"}, "01JRUNQ": {"READY", "PREPARING"}, "01JRUNR": {"READY"}})
	a := &attachedSteps{w: w, pools: map[string]*attachedPool{}}
	if err := a.unclaimed(t.Context(), "rp", 1); err != nil {
		t.Errorf("a run queued then ready = %v", err)
	}
	if err := a.unclaimed(t.Context(), "rq", 2); !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "the run rq is PREPARING, not waiting for a worker") {
		t.Errorf("a claimed run = %v", err)
	}
	done := make(chan struct{})
	close(done)
	a.pools["q"] = &attachedPool{id: "POOLQ", seen: map[string]string{"01JRUNR": "WORKER1"}, cancel: func() {}, done: done}
	if err := a.unclaimed(t.Context(), "rr", 0); !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), `the worker WORKER1 of the pool "q"`) {
		t.Errorf("a run a Worker holds = %v", err)
	}
	if err := a.unclaimed(t.Context(), "none", 0); !errors.Is(err, harness.ErrStep) {
		t.Errorf("an unkept run = %v", err)
	}
	w.IDs["gone"] = "01JGONE"
	if err := a.unclaimed(t.Context(), "gone", 0); !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "answered 404") {
		t.Errorf("a run the API does not find = %v", err)
	}
}
