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

// The worker controller Pods and how the lab reaches their coverage: the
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

// variableDeclaration matches a root's declaration of CoverageVariable.
var variableDeclaration = regexp.MustCompile(`(?m)^\s*variable\s+"` + CoverageVariable + `"\s*\{`)

// withCoverage sets CoverageVariable in v for a coverage run when the
// root, relative to the repository, declares it in one of its .tf files.
func (p *Platform) withCoverage(v map[string]any, root string) error {
	if !p.Settings.Coverage {
		return nil
	}
	files, err := filepath.Glob(filepath.Join(p.Root, filepath.FromSlash(root), "*.tf"))
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrCoverage, root, err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f) //nolint:gosec // a committed root's own file
		if err != nil {
			return fmt.Errorf("%w: %w", ErrCoverage, err)
		}
		if variableDeclaration.Match(raw) {
			v[CoverageVariable] = true
			return nil
		}
	}
	return nil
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
// of the workers entry, each through kubectl exec in its coverage
// sidecar, into <dir>/<pod>.
func (p *Platform) workerCoverage(ctx context.Context, workers deployment.WorkerHosting, dir string) error {
	pr, err := p.providers().Lookup(workers.Provider)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	k := &kube.Kubectl{Kubeconfig: workers.Kubeconfig, Runner: p.kubeRunner(), Env: pr.Environment(p.environ())}
	out, err := k.Run(ctx, "-n", workers.Namespace, "get", "pods", "-l", controllerSelector,
		"--field-selector=status.phase=Running", "-o", "jsonpath={.items[*].metadata.name}")
	if err != nil {
		return fmt.Errorf("%w: %s: list the controller Pods: %w", ErrCoverage, workers.Provider, err)
	}
	if out.Failed() {
		return fmt.Errorf("%w: %s: kubectl get pods exited %d", ErrCoverage, workers.Provider, out.Code)
	}
	pods := strings.Fields(out.Stdout)
	if len(pods) == 0 {
		return fmt.Errorf("%w: %s: no controller Pod runs in %s", ErrCoverage, workers.Provider, workers.Namespace)
	}
	for _, pod := range pods {
		archived, err := k.Run(ctx, "-n", workers.Namespace, "exec", pod, "-c", coverageContainer, "--",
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
