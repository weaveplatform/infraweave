package managedcloudplatform

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// FIPSVariable is the variable of the hosting and worker pool deployment
// roots that sets their processes' FIPS 140-3 mode; a --fips run sets it
// to FIPSMode in every one of them.
const FIPSVariable = "fips140"

// FIPSMode is the mode a --fips run deploys every process in and requires
// each to report.
const FIPSMode = "only"

// FIPSFile is a --fips run's record of each deployed process's FIPS
// 140-3 mode and module, in the run's evidence directory.
const FIPSFile = "fips.json"

// uncertifiedModule is what crypto/fips140.Version reports for a binary
// built without GOFIPS140 naming a frozen, certified module.
const uncertifiedModule = "latest"

// controllerStartMessage is the message of the line a worker controller
// logs as it starts, with the same attributes as the server's.
const controllerStartMessage = "worker controller starting"

// The wait for a restarted server's start line to reach its cloud's log
// service, which takes minutes to show a line, and the pause between reads.
const (
	StartLineBound = 15 * time.Minute
	StartLinePoll  = 15 * time.Second
)

// ErrFIPS is returned for a --fips run a deployed process does not prove
// was in FIPSMode on the test binary's certified module.
var ErrFIPS = errors.New("fips")

// What a process's evidence lacks, each wrapped in ErrFIPS once with the
// process it is of.
var (
	errNoStartLine  = errors.New("no start line")
	errNoTestModule = errors.New("no capability profile's test binary recorded its module in " + deployment.TestBinaryFIPSFile)
	errTestModules  = errors.New("the test binaries report different modules")
	errKubectl      = errors.New("kubectl failed")
	errNoController = errors.New("no controller Pod runs")
)

// FIPSProcess is one entry of FIPSFile: a server process, named for the
// order its start line is in the server's log, or a worker controller
// Pod, with the cloud it runs on and the mode and module its start line
// reports.
type FIPSProcess struct {
	Process string `json:"process"`
	Cloud   string `json:"cloud"`
	Mode    string `json:"mode"`
	Module  string `json:"module"`
}

// withFIPS sets FIPSVariable to FIPSMode in v on a --fips run.
func (p *Platform) withFIPS(v map[string]any) {
	if p.Settings.FIPS {
		v[FIPSVariable] = FIPSMode
	}
}

// fips writes FIPSFile after a --fips run's capability profiles, from the
// start line of every server process in the hosting cloud's log and of
// every worker controller Pod of the manifest's workers entries, and
// fails naming each process that logs no start line, reports a mode
// other than FIPSMode, or runs a module that is uncertified or not the
// one the capability profiles' test binary reports.
func (w *wholeRun) fips(ctx context.Context, j journal.Deployment, manifest string) error {
	var problems []error
	want, err := w.testBinaryModule()
	if err != nil {
		problems = append(problems, fmt.Errorf("%w: %w", ErrFIPS, err))
	}
	var processes []FIPSProcess
	server, err := w.serverStarts(ctx, j)
	if err != nil {
		problems = append(problems, fmt.Errorf("%w: the server: %w", ErrFIPS, err))
	}
	processes = append(processes, server...)
	m, err := deployment.Read(manifest)
	if err != nil {
		problems = append(problems, fmt.Errorf("%w: the deployment manifest: %w", ErrFIPS, err))
	}
	if m != nil {
		for _, workers := range m.Workers {
			found, missing, err := w.p.controllerStarts(ctx, workers)
			if err != nil {
				problems = append(problems, fmt.Errorf("%w: the worker controllers on %s: %w", ErrFIPS, workers.Provider, err))
			}
			problems = append(problems, missing...)
			processes = append(processes, found...)
		}
	}
	for _, pr := range processes {
		switch {
		case pr.Mode != FIPSMode:
			problems = append(problems, fmt.Errorf("%w: %s on %s runs in FIPS 140-3 mode %q, not %s", ErrFIPS, pr.Process, pr.Cloud, pr.Mode, FIPSMode))
		case pr.Module == "" || pr.Module == uncertifiedModule:
			problems = append(problems, fmt.Errorf("%w: %s on %s runs the uncertified module %q", ErrFIPS, pr.Process, pr.Cloud, pr.Module))
		case want != "" && pr.Module != want:
			problems = append(problems, fmt.Errorf("%w: %s on %s runs the module %s, not the test binary's %s", ErrFIPS, pr.Process, pr.Cloud, pr.Module, want))
		}
	}
	if processes == nil {
		processes = []FIPSProcess{}
	}
	err = journal.WriteJSON(filepath.Join(w.o.Directory, evidence.Directory, FIPSFile), processes)
	return errors.Join(append(problems, err)...)
}

// testBinaryModule is the module every capability profile that ran
// recorded in deployment.TestBinaryFIPSFile; none recorded, or two that
// differ, is an error.
func (w *wholeRun) testBinaryModule() (string, error) {
	var module string
	for _, d := range w.profiles {
		file := filepath.Join(w.o.Directory, ProfilesDirectory, d.Name, evidence.Directory, deployment.TestBinaryFIPSFile)
		var rec deployment.TestBinaryFIPS
		err := journal.ReadJSON(file, &rec)
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			return "", fmt.Errorf("the test binary of %s: %w", d.Name, err)
		case module != "" && rec.Module != module:
			return "", fmt.Errorf("%w: %s and %s", errTestModules, module, rec.Module)
		}
		module = rec.Module
	}
	if module == "" {
		return "", errNoTestModule
	}
	return module, nil
}

// serverStarts are the server processes of this run whose start lines the
// hosting cloud's server log holds. A cloud can begin to collect the log
// after the first processes start, as Azure Container Apps does, so a log
// without one is read again once the server has restarted; one that still
// holds none is an error.
func (w *wholeRun) serverStarts(ctx context.Context, j journal.Deployment) ([]FIPSProcess, error) {
	pr, err := w.p.providers().Lookup(w.env.Name)
	if err != nil {
		return nil, err //nolint:wrapcheck // the registry names the cloud
	}
	out, err := w.loggedStarts(ctx, pr, j)
	if err != nil || len(out) > 0 {
		return out, err
	}
	// A profile's credentials can be older than the cloud's CLI accepts.
	stop := w.keepFresh(ctx)
	defer stop()
	w.line("the server's log holds no start line: restarting the server")
	if err := pr.FlushCoverage(ctx, hostingDeployment(j)); err != nil {
		return nil, fmt.Errorf("its log holds %w, and it did not restart: %w", errNoStartLine, err)
	}
	wait, cancel := context.WithTimeout(ctx, cmp.Or(w.p.StartLineBound, StartLineBound))
	defer cancel()
	for {
		if out, err = w.loggedStarts(ctx, pr, j); err != nil || len(out) > 0 {
			return out, err
		}
		if sleepUntil(wait, cmp.Or(w.p.StartLinePoll, StartLinePoll)) != nil {
			return nil, fmt.Errorf("its log holds %w", errNoStartLine)
		}
	}
}

// loggedStarts reads the hosting cloud's server log once. It leaves out what
// was logged before the run began: a log store can outlive its deployment, as
// a Log Analytics workspace does, which Azure restores with its rows when a
// later run creates one of the same name.
func (w *wholeRun) loggedStarts(ctx context.Context, pr provider.Provider, j journal.Deployment) ([]FIPSProcess, error) {
	r, err := pr.ServerLog(ctx, hostingDeployment(j), time.Time{})
	if err != nil {
		return nil, fmt.Errorf("read its log: %w", err)
	}
	defer func() { _ = r.Close() }()
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read its log: %w", err)
	}
	var out []FIPSProcess
	for _, entry := range startLines(raw, provider.ServerStartMessage) {
		if entry.at.Before(w.began) {
			continue
		}
		out = append(out, FIPSProcess{Process: "server " + strconv.Itoa(len(out)+1), Cloud: w.env.Name, Mode: entry.mode, Module: entry.module})
	}
	return out, nil
}

// controllerStarts are the worker controller Pods of workers with the
// start line each current container logged, and a problem for each Pod
// that logged none.
func (p *Platform) controllerStarts(ctx context.Context, workers deployment.WorkerHosting) ([]FIPSProcess, []error, error) {
	pr, err := p.providers().Lookup(workers.Provider)
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // the registry names the cloud
	}
	k := &kube.Kubectl{Kubeconfig: workers.Kubeconfig, Runner: p.kubeRunner(), Env: pr.Environment(p.environ())}
	listed, err := k.Run(ctx, "-n", workers.Namespace, "get", "pods", "-l", controllerSelector, "-o", "jsonpath={.items[*].metadata.name}")
	switch {
	case err != nil:
		return nil, nil, fmt.Errorf("list the controller Pods: %w", err)
	case listed.Failed():
		return nil, nil, fmt.Errorf("%w: get pods exited %d", errKubectl, listed.Code)
	}
	pods := strings.Fields(listed.Stdout)
	if len(pods) == 0 {
		return nil, nil, fmt.Errorf("%w in %s", errNoController, workers.Namespace)
	}
	var out []FIPSProcess
	var missing []error
	for _, pod := range pods {
		logged, err := k.Run(ctx, "-n", workers.Namespace, "logs", pod, "-c", controllerContainer)
		if err == nil && logged.Failed() {
			err = fmt.Errorf("%w: logs exited %d", errKubectl, logged.Code)
		}
		if err != nil {
			return out, missing, fmt.Errorf("read the log of %s: %w", pod, err)
		}
		starts := startLines([]byte(logged.Stdout), controllerStartMessage)
		if len(starts) == 0 {
			missing = append(missing, fmt.Errorf("%w: the worker controller %s on %s logs %w", ErrFIPS, pod, workers.Provider, errNoStartLine))
			continue
		}
		out = append(out, FIPSProcess{Process: "worker controller " + pod, Cloud: workers.Provider, Mode: starts[0].mode, Module: starts[0].module})
	}
	return out, missing, nil
}

// started is what a start line reports.
type started struct {
	at           time.Time
	mode, module string
}

// startLines are the time, mode and module of each JSON line of raw whose msg
// is message, in order.
func startLines(raw []byte, message string) []started {
	var out []started
	for line := range bytes.Lines(raw) {
		var entry struct {
			Time   time.Time `json:"time"`
			Msg    string    `json:"msg"`
			Mode   string    `json:"fips140"`
			Module string    `json:"fips140_module"` //nolint:tagliatelle // the log attribute's key
		}
		if json.Unmarshal(line, &entry) == nil && entry.Msg == message {
			out = append(out, started{at: entry.Time, mode: entry.Mode, module: entry.Module})
		}
	}
	return out
}
