package managedcloudplatform

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/coverflush"
	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// CoverageVariable is the variable a hosting or worker pool deployment
// root declares when it runs the -cover images with their coverage
// collected; a run passes it only to a root that declares it.
const CoverageVariable = "coverage"

// The layout of a capability profile's coverage below its directory's
// coverage/: the server's, as FetchCoverage downloads it, and each worker
// pool cloud's controllers', one directory per Pod.
const (
	ServerCoverage       = "server"
	WorkerCoveragePrefix = "workers-"
)

// CoverArtifactPrefix starts the directory below the run directory a
// capability profile's coverage is merged into,
// cover-<hosting-environment>-<capability-profile>: the name of the
// artifact infraweave-lab baseline merge records as that capability
// profile's entry.
const CoverArtifactPrefix = "cover-"

// The worker controller Pods and how infraweave-lab reaches their coverage: the
// chart's component label, the sidecar that holds the coverage volume,
// and the archive command run in it.
const (
	controllerSelector = "app.kubernetes.io/component=worker-controller"
	coverageContainer  = "coverage"
	coverageMount      = "/coverage"
	instrumentedName   = "infraweave"
)

// coverageMergeBound bounds go tool covdata merge of one capability
// profile's coverage.
const coverageMergeBound = 5 * time.Minute

// ErrCoverage is returned for a capability profile whose coverage could
// not be flushed, fetched, archived or merged.
var ErrCoverage = errors.New("coverage")

// readRelease reads the run's release pins and, for a coverage run, puts
// the published -cover images in place of the server and controller
// images. It reports the problems of both, so one preflight names them
// all.
func (p *Platform) readRelease(ctx context.Context) (inputs.Release, error) {
	rel, err := inputs.ReadRelease(ctx, acceptancerun.Lab{Commands: p.commands(), Git: p.git()}, p.Root, p.Settings.WorkerArtifacts, p.Settings.ServerImage)
	if !p.Settings.Coverage {
		return rel, err //nolint:wrapcheck // inputs names the pins' problems
	}
	cover, coverErr := inputs.ReadCoverImages(p.Settings.CoverImages)
	if err := errors.Join(err, coverErr); err != nil {
		return inputs.Release{}, err //nolint:wrapcheck // inputs names the pins' problems and the missing target
	}
	return rel.WithCover(cover), nil
}

// coverageWired is preflight's check of a coverage run: the hosting
// cloud's provider collects coverage. It returns the problem, or "".
func (p *Platform) coverageWired(ctx context.Context, hostingEnvironment string) string {
	if !p.Settings.Coverage {
		return ""
	}
	pr, err := p.providers().Lookup(hostingEnvironment)
	if err != nil {
		return ""
	}
	if err := pr.FlushCoverage(ctx, provider.Deployment{}); err != nil {
		return "a coverage run is refused: the " + hostingEnvironment + " provider cannot collect it: " + err.Error()
	}
	return ""
}

// withCoverage sets CoverageVariable in v for a coverage run when the
// root, relative to the repository, declares it in one of its .tf files.
func (p *Platform) withCoverage(v map[string]any, root string) error {
	if !p.Settings.Coverage {
		return nil
	}
	declared, err := p.declares(root, CoverageVariable)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	if declared {
		v[CoverageVariable] = true
	}
	return nil
}

// declares reports whether the root, relative to the repository, declares
// the variable name in one of its .tf files.
func (p *Platform) declares(root, name string) (bool, error) {
	files, err := filepath.Glob(filepath.Join(p.Root, filepath.FromSlash(root), "*.tf"))
	if err != nil {
		return false, fmt.Errorf("%s: %w", root, err)
	}
	declaration := regexp.MustCompile(`(?m)^\s*variable\s+"` + regexp.QuoteMeta(name) + `"\s*\{`)
	for _, f := range files {
		raw, err := os.ReadFile(f) //nolint:gosec // a committed root's own file
		if err != nil {
			return false, err //nolint:wrapcheck // the path names the file
		}
		if declaration.Match(raw) {
			return true, nil
		}
	}
	return false, nil
}

// hostingDeployment is the hosting deployment of j as its cloud's
// provider takes it.
func hostingDeployment(j journal.Deployment) provider.Deployment {
	c := j.Clouds[j.HostingEnvironment]
	if c == nil {
		return provider.Deployment{Owner: j.Owner}
	}
	return provider.Deployment{
		Owner: j.Owner, Identifiers: provider.Identifiers(c.Identifiers), Platform: c.Platform, Inventory: c.PlatformInventory,
	}
}

// coverage collects one capability profile's coverage after its tests,
// before the next starts: the hosting cloud's provider flushes the
// server instances and fetches what they wrote into
// <directory>/coverage/server; each workers entry of the manifest has
// its controller Pods archived into <directory>/coverage/workers-<cloud>;
// and every directory below coverage/ that holds a meta file, the
// capability profile's own test binary's among them, is merged with go
// tool covdata merge into <run directory>/cover-<hosting-environment>-<name>.
func (w *wholeRun) coverage(ctx context.Context, j journal.Deployment, manifest, directory, name string) error {
	pr, err := w.p.providers().Lookup(w.env.Name)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	cover := filepath.Join(directory, acceptancerun.CoverProvisioned)
	d := hostingDeployment(j)
	w.line(name + ": flushing the server's coverage")
	if err := pr.FlushCoverage(ctx, d); err != nil {
		return fmt.Errorf("%w: flush the server: %w", ErrCoverage, err)
	}
	if err := pr.FetchCoverage(ctx, d, filepath.Join(cover, ServerCoverage)); err != nil {
		return fmt.Errorf("%w: fetch the server's: %w", ErrCoverage, err)
	}
	m, err := deployment.Read(manifest)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	for _, workers := range m.Workers {
		w.line(name + ": archiving the " + workers.Provider + " worker controllers' coverage")
		if err := w.p.workerCoverage(ctx, workers, filepath.Join(cover, WorkerCoveragePrefix+workers.Provider)); err != nil {
			return err
		}
	}
	return w.mergeCoverage(ctx, cover, filepath.Join(w.o.Directory, CoverArtifactPrefix+w.env.Name+"-"+name))
}

// workerCoverage archives the coverage of every running controller Pod
// of the workers entry, one Pod at a time, each through kubectl exec in
// its coverage sidecar, into <dir>/<pod>. archive stops the controller,
// which the kubelet restarts; the next Pod is archived only once the
// restart is seen and the controller Deployment is Available again, so
// the replicas never stop together.
func (p *Platform) workerCoverage(ctx context.Context, workers deployment.WorkerHosting, dir string) error {
	pr, err := p.providers().Lookup(workers.Provider)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	k := &kube.Kubectl{Kubeconfig: workers.Kubeconfig, Runner: p.kubeRunner(), Env: pr.Environment(p.environ())}
	pods, err := controllerPods(ctx, k, workers)
	if err != nil {
		return err
	}
	for _, pod := range pods {
		before, err := controllerRestarts(ctx, k, workers, pod)
		if err != nil {
			return err
		}
		archived, err := k.RunWithin(ctx, archiveBound, "-n", workers.Namespace, "exec", pod, "-c", coverageContainer, "--",
			"/usr/local/bin/"+image.CoverTool, "archive", "--dir", coverageMount, "--process", instrumentedName)
		if err != nil {
			return fmt.Errorf("%w: %s: archive %s: %w", ErrCoverage, workers.Provider, pod, err)
		}
		if archived.Failed() {
			return fmt.Errorf("%w: %s: archive %s exited %d: %s", ErrCoverage, workers.Provider, pod, archived.Code, strings.TrimSpace(archived.Stderr))
		}
		if _, err := coverflush.Extract(strings.NewReader(archived.Stdout), filepath.Join(dir, pod)); err != nil {
			return fmt.Errorf("%w: %s: %s: %w", ErrCoverage, workers.Provider, pod, err)
		}
		if err := p.controllerBack(ctx, k, workers, pod, before); err != nil {
			return err
		}
	}
	return nil
}

// How long infraweave-lab waits for an archived controller: archive itself, the
// kubelet's restart of the controller, seen by polling its restart count
// every restartPoll, and the Deployment's Available condition.
const (
	archiveBound   = 2 * time.Minute
	restartBound   = 2 * time.Minute
	restartPoll    = 2 * time.Second
	availableBound = 5 * time.Minute
)

// controllerContainer is the chart's controller container, whose restart
// count tells that the kubelet restarted what archive stopped.
const controllerContainer = "worker-controller"

// controllerPods are the names of the workers entry's running controller
// Pods; none is an error, since then no coverage could be collected.
func controllerPods(ctx context.Context, k *kube.Kubectl, workers deployment.WorkerHosting) ([]string, error) {
	out, err := k.Run(ctx, "-n", workers.Namespace, "get", "pods", "-l", controllerSelector,
		"--field-selector=status.phase=Running", "-o", "jsonpath={.items[*].metadata.name}")
	if err != nil {
		return nil, fmt.Errorf("%w: %s: list the controller Pods: %w", ErrCoverage, workers.Provider, err)
	}
	if out.Failed() {
		return nil, fmt.Errorf("%w: %s: kubectl get pods exited %d", ErrCoverage, workers.Provider, out.Code)
	}
	pods := strings.Fields(out.Stdout)
	if len(pods) == 0 {
		return nil, fmt.Errorf("%w: %s: no controller Pod runs in %s", ErrCoverage, workers.Provider, workers.Namespace)
	}
	return pods, nil
}

// controllerRestarts is the restart count of pod's controller container.
func controllerRestarts(ctx context.Context, k *kube.Kubectl, workers deployment.WorkerHosting, pod string) (int, error) {
	out, err := k.Run(ctx, "-n", workers.Namespace, "get", "pod", pod, "-o",
		`jsonpath={.status.containerStatuses[?(@.name=="`+controllerContainer+`")].restartCount}`)
	if err != nil {
		return 0, fmt.Errorf("%w: %s: read %s's restarts: %w", ErrCoverage, workers.Provider, pod, err)
	}
	n, convErr := strconv.Atoi(strings.TrimSpace(out.Stdout))
	if out.Failed() || convErr != nil {
		return 0, fmt.Errorf("%w: %s: %s's restart count reads %q, exit %d", ErrCoverage, workers.Provider, pod, strings.TrimSpace(out.Stdout), out.Code)
	}
	return n, nil
}

// controllerBack waits until pod's controller has restarted since it
// counted before, then until the controller Deployment is Available.
func (p *Platform) controllerBack(ctx context.Context, k *kube.Kubectl, workers deployment.WorkerHosting, pod string, before int) error {
	deadline := p.now().Add(restartBound)
	for {
		n, err := controllerRestarts(ctx, k, workers, pod)
		if err != nil {
			return err
		}
		if n > before {
			break
		}
		if !p.now().Before(deadline) {
			return fmt.Errorf("%w: %s: %s's controller did not restart within %s of its archive", ErrCoverage, workers.Provider, pod, restartBound)
		}
		if err := sleepUntil(ctx, restartPoll); err != nil {
			return fmt.Errorf("%w: %s: wait for %s: %w", ErrCoverage, workers.Provider, pod, err)
		}
	}
	out, err := k.RunWithin(ctx, availableBound+kube.Timeout, "-n", workers.Namespace, "wait", "deployment", "-l", controllerSelector,
		"--for=condition=Available", "--timeout="+strconv.Itoa(int(availableBound.Seconds()))+"s")
	if err != nil {
		return fmt.Errorf("%w: %s: wait for the controller Deployment: %w", ErrCoverage, workers.Provider, err)
	}
	if out.Failed() {
		return fmt.Errorf("%w: %s: the controller Deployment is not Available within %s of %s's restart: %s",
			ErrCoverage, workers.Provider, availableBound, pod, strings.TrimSpace(out.Stderr))
	}
	return nil
}

// mergeCoverage merges every directory at or below cover that holds a
// meta file into out with go tool covdata merge, failing when there is
// none.
func (w *wholeRun) mergeCoverage(ctx context.Context, cover, out string) error {
	var dirs []string
	err := filepath.WalkDir(cover, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasPrefix(d.Name(), coverflush.MetaPrefix) && !slices.Contains(dirs, filepath.Dir(p)) {
			dirs = append(dirs, filepath.Dir(p))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	if len(dirs) == 0 {
		return fmt.Errorf("%w: %s holds no coverage to merge", ErrCoverage, cover)
	}
	if err := os.MkdirAll(out, 0o750); err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	var output strings.Builder
	spec := command.Spec{
		Path: w.l.Go, Args: []string{"tool", "covdata", "merge", "-i=" + strings.Join(dirs, ","), "-o=" + out},
		Dir: w.o.Root, Stdout: &output, Stderr: &output, Bound: coverageMergeBound, Label: "go tool covdata merge",
	}
	if err := command.Run(ctx, w.l.Commands, spec); err != nil {
		return fmt.Errorf("%w: merge: %w: %s", ErrCoverage, err, strings.TrimSpace(output.String()))
	}
	return nil
}
