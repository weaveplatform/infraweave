package managedcloudplatform

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// certifiedModule is the module the FIPS tests' test binary reports.
const certifiedModule = "v1.0.0"

// startLine is a start line of message reporting mode and module, logged
// after any run of the tests began.
func startLine(message, mode, module string) string {
	return startLineAt("2100-01-01T00:00:00Z", message, mode, module)
}

func startLineAt(at, message, mode, module string) string {
	raw, _ := json.Marshal(map[string]string{
		"time":  at,
		"level": "INFO", "msg": message, "commit": workerRevision, "fips140": mode, "fips140_module": module,
	})
	return string(raw) + "\n"
}

// fipsLogs is what a FIPS run's processes log: the test binary's module,
// the fake server's log and each controller Pod's.
type fipsLogs struct {
	binary, server, controller string
}

// rootsFIPS are the fips140 variables the run's hosting and worker pool
// deployments were applied with, by cloud, the hosting's under "",
// read while the first capability profile runs.
type rootsFIPS map[string]*string

// during reads the roots' fips140 variables of h's run as the first
// capability profile starts.
func (h *wholeRunHarness) during(t *testing.T, name string, into rootsFIPS) {
	t.Helper()
	if name != first {
		return
	}
	into[""] = h.stageFIPS(t, "", capabilityprofile.RootHostingDeployment)
	for _, cloud := range h.env.env.ManagedCloudPlatform.WorkerPoolClouds {
		into[cloud] = h.stageFIPS(t, cloud, capabilityprofile.RootWorkerPoolDeployment)
	}
}

// certified are the logs of a deployment whose every process started in
// FIPSMode on certifiedModule, among other lines.
var certified = fipsLogs{
	binary:     certifiedModule,
	server:     `{"level":"INFO","msg":"request"}` + "\n" + startLine(provider.ServerStartMessage, FIPSMode, certifiedModule),
	controller: startLine(controllerStartMessage, FIPSMode, certifiedModule) + `{"level":"INFO","msg":"registered"}` + "\n",
}

// controllerLogs stands in for kubectl as next does, but answers kubectl
// logs of a controller Pod with log.
type controllerLogs struct {
	next command.Runner
	log  string
}

func (c *controllerLogs) Start(s command.Spec) (command.Process, error) {
	if slices.Contains(s.Args, "logs") && slices.Contains(s.Args, controllerContainer) {
		writeTo(s.Stdout, []byte(c.log))
		return finishedProcess{}, nil
	}
	return c.next.Start(s)
}

// runFIPS runs the harness's capability profiles under --fips on a
// deployment whose processes log logs; the test binary records no module
// when logs.binary is empty. roots, unless nil, receives the roots'
// fips140 variables.
func (h *wholeRunHarness) runFIPS(t *testing.T, logs fipsLogs, roots rootsFIPS) (journal.Result, error) {
	t.Helper()
	h.inv.platform.StartLineBound, h.inv.platform.StartLinePoll = 20*time.Millisecond, time.Millisecond
	h.inv.platform.Kube = &controllerLogs{next: h.inv.platform.Kube, log: logs.controller}
	h.profiles.started = func(name string) {
		if roots != nil {
			h.during(t, name, roots)
		}
		dir := filepath.Join(h.inv.run.Directory, ProfilesDirectory, name, evidence.Directory)
		if logs.binary != "" {
			if err := journal.WriteJSON(filepath.Join(dir, deployment.TestBinaryFIPSFile),
				deployment.TestBinaryFIPS{Mode: FIPSMode, Module: logs.binary}); err != nil {
				t.Error(err)
			}
		}
		if err := h.env.fakes.Clouds["aws"].PutObject(h.inv.run.Owner, fake.ServerLogKey, []byte(logs.server)); err != nil {
			t.Error(err)
		}
	}
	return h.inv.platform.RunSuite(t.Context(), h.lab, acceptancerun.Options{
		Suite: h.env.suite, Root: h.env.Root, Directory: h.inv.run.Directory, FIPS: true,
	})
}

// fipsRecord is the run's FIPSFile.
func (h *wholeRunHarness) fipsRecord(t *testing.T) []FIPSProcess {
	t.Helper()
	var out []FIPSProcess
	if err := journal.ReadJSON(filepath.Join(h.inv.run.Directory, evidence.Directory, FIPSFile), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// stageFIPS is the fips140 variable the run's stage of role on cloud was
// applied with, or nil.
func (h *wholeRunHarness) stageFIPS(t *testing.T, cloud string, role capabilityprofile.RootRole) *string {
	t.Helper()
	var v struct {
		FIPS *string `json:"fips140"`
	}
	h.stageVariables(t, cloud, role, &v)
	return v.FIPS
}

// fipsSetting reports whether kv sets GOFIPS140, or GODEBUG with a
// fips140 setting.
func fipsSetting(kv string) bool {
	key, value, _ := strings.Cut(kv, "=")
	return key == "GOFIPS140" || key == "GODEBUG" && strings.Contains(value, "fips140")
}

func TestUnitFIPSReachesEveryRootAndNeverATerraformChild(t *testing.T) {
	t.Setenv("GOFIPS140", "certified")
	h := newWholeRun(t, nil)
	roots := rootsFIPS{}
	r, err := h.runFIPS(t, certified, roots)
	if err != nil || !r.Passed {
		t.Fatalf("a FIPS run on a certified deployment = %v, %+v", err, r)
	}
	clouds := h.env.env.ManagedCloudPlatform.WorkerPoolClouds
	if len(roots) != len(clouds)+1 {
		t.Errorf("read the fips140 variable of %d roots", len(roots))
	}
	for cloud, v := range roots {
		if v == nil || *v != FIPSMode {
			t.Errorf("the deployment root of %q was applied with fips140 %v", cloud, v)
		}
	}
	h.runner.mu.Lock()
	applies := len(h.runner.applyEnv)
	for root, env := range h.runner.applyEnv {
		if i := slices.IndexFunc(env, fipsSetting); i >= 0 {
			t.Errorf("terraform apply of %s ran with %s", root, env[i])
		}
	}
	h.runner.mu.Unlock()
	if applies == 0 {
		t.Error("no terraform apply was recorded")
	}
	for _, name := range standInProfiles {
		env := h.profiles.env[name]
		if !slices.Contains(env, "GOFIPS140=certified") || !slices.Contains(env, "GODEBUG=fips140=only") {
			t.Errorf("%s's go test ran without the FIPS settings: %v", name, slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return !fipsSetting(kv) }))
		}
	}
	got := h.fipsRecord(t)
	want := make([]FIPSProcess, 0, 1+len(clouds))
	want = append(want, FIPSProcess{Process: "server 1", Cloud: "aws", Mode: FIPSMode, Module: certifiedModule})
	for _, cloud := range clouds {
		want = append(want, FIPSProcess{Process: "worker controller " + standInControllerPod, Cloud: cloud, Mode: FIPSMode, Module: certifiedModule})
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s = %+v, want %+v", FIPSFile, got, want)
	}
	h.absent(t)

	plain := newWholeRun(t, nil)
	unset := rootsFIPS{}
	plain.profiles.started = func(name string) { plain.during(t, name, unset) }
	if r, err := plain.run(t); err != nil || !r.Passed {
		t.Fatalf("a run without --fips = %v", err)
	}
	for cloud, v := range unset {
		if v != nil {
			t.Errorf("a run without --fips applied the deployment root of %q with fips140 %s", cloud, *v)
		}
	}
	if _, err := os.Stat(filepath.Join(plain.inv.run.Directory, evidence.Directory, FIPSFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a run without --fips wrote %s: %v", FIPSFile, err)
	}
}

// failsNaming runs logs under --fips and checks the run fails with
// ErrFIPS, its result naming want, and still tears down.
func failsNaming(t *testing.T, name string, logs fipsLogs, want string) {
	t.Helper()
	h := newWholeRun(t, nil)
	r, err := h.runFIPS(t, logs, nil)
	if !errors.Is(err, ErrFIPS) || r.Passed || !strings.Contains(err.Error(), want) || !strings.Contains(r.Error, want) {
		t.Errorf("%s: run = %v, result error %q; want ErrFIPS naming %q", name, err, r.Error, want)
	}
	if r.Cleanup == nil {
		t.Errorf("%s: the run did not tear down: %s", name, r.CleanupError)
	}
	h.absent(t)
}

func TestUnitAFIPSRunFailsWhenAProcessReportsAnotherMode(t *testing.T) {
	server := certified
	server.server = startLine(provider.ServerStartMessage, FIPSMode, certifiedModule) + startLine(provider.ServerStartMessage, "on", certifiedModule)
	failsNaming(t, "a server", server, `server 2 on aws runs in FIPS 140-3 mode "on", not only`)
	controller := certified
	controller.controller = startLine(controllerStartMessage, "off", certifiedModule)
	failsNaming(t, "a controller", controller, `worker controller `+standInControllerPod+` on aws runs in FIPS 140-3 mode "off", not only`)
}

func TestUnitAFIPSRunFailsWhenAProcessLogsNoStartLine(t *testing.T) {
	server := certified
	server.server = `{"level":"INFO","msg":"request"}` + "\n"
	failsNaming(t, "a server", server, "the server: its log holds no start line")
	controller := certified
	controller.controller = startLine(provider.ServerStartMessage, FIPSMode, certifiedModule)
	failsNaming(t, "a controller", controller, "the worker controller "+standInControllerPod+" on gcp logs no start line")
}

// TestUnitAFIPSRunRestartsAServerWhoseFirstStartWasNotLogged has a log that
// holds no start line of this run, only one an earlier run left, until the
// server restarts and the log service has taken its new line.
func TestUnitAFIPSRunRestartsAServerWhoseFirstStartWasNotLogged(t *testing.T) {
	h := newWholeRun(t, nil)
	unlogged := certified
	unlogged.server = startLineAt("2020-01-01T00:00:00Z", provider.ServerStartMessage, "off", certifiedModule)
	restarts := 0
	h.env.fakes.Providers["aws"].OnRestart(func() {
		restarts++
		if err := h.env.fakes.Clouds["aws"].PutObject(h.inv.run.Owner, fake.ServerLogKey, []byte(unlogged.server+certified.server)); err != nil {
			t.Error(err)
		}
	})
	r, err := h.runFIPS(t, unlogged, nil)
	if err != nil || !r.Passed || restarts != 1 {
		t.Fatalf("run = %v, passed %t after %d restarts; want one", err, r.Passed, restarts)
	}
	if got := h.fipsRecord(t); len(got) == 0 || got[0] != (FIPSProcess{Process: "server 1", Cloud: "aws", Mode: FIPSMode, Module: certifiedModule}) {
		t.Errorf("%s = %+v, want this run's server alone", FIPSFile, got)
	}
}

func TestUnitAFIPSRunFailsWhenTheServerCannotBeRestarted(t *testing.T) {
	h := newWholeRun(t, nil)
	h.env.fakes.Providers["aws"].Unavailable("FlushCoverage")
	unlogged := certified
	unlogged.server = ""
	if r, err := h.runFIPS(t, unlogged, nil); !errors.Is(err, ErrFIPS) || !errors.Is(err, provider.ErrUnavailable) || r.Passed {
		t.Errorf("run = %v, passed %t", err, r.Passed)
	}
}

func TestUnitAFIPSRunFailsOnAModuleThatIsNotTheCertifiedOne(t *testing.T) {
	latest := certified
	latest.server = startLine(provider.ServerStartMessage, FIPSMode, uncertifiedModule)
	failsNaming(t, "an uncertified server", latest, `server 1 on aws runs the uncertified module "latest"`)
	other := certified
	other.controller = startLine(controllerStartMessage, FIPSMode, "v1.0.1")
	failsNaming(t, "another module", other, "worker controller "+standInControllerPod+" on azure runs the module v1.0.1, not the test binary's "+certifiedModule)
	unrecorded := certified
	unrecorded.binary = ""
	failsNaming(t, "no test binary record", unrecorded, "no capability profile's test binary recorded its module")
}

func TestUnitAFIPSRunFailsWhenTheServerLogCannotBeRead(t *testing.T) {
	h := newWholeRun(t, nil)
	h.env.fakes.Providers["aws"].Unavailable("ServerLog")
	r, err := h.runFIPS(t, certified, nil)
	if !errors.Is(err, ErrFIPS) || !errors.Is(err, provider.ErrUnavailable) || r.Passed {
		t.Errorf("a FIPS run whose server log is unreadable = %v", err)
	}
	if got := h.fipsRecord(t); len(got) != len(h.env.env.ManagedCloudPlatform.WorkerPoolClouds) {
		t.Errorf("%s = %+v, want the controllers alone", FIPSFile, got)
	}
}
