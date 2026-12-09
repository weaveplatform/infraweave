package acceptancerun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/featuremap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/perpackage"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// ErrFailed is returned for a run whose tests failed.
var ErrFailed = errors.New("acceptance failed")

// queryBound bounds each git and go list a run asks before its tests.
const queryBound = 2 * time.Minute

// SuiteRunner is a platform that runs a whole suite itself, because its
// run is more than one deployment: the vcs platform runs its provider's
// source contract and then each feature file on a deployment of its own.
// run hands it the Lab and the options it would hand Run.
type SuiteRunner interface {
	RunSuite(ctx context.Context, l Lab, o Options) (journal.Result, error)
}

// Lab runs suites: the commands it starts and where their output goes.
type Lab struct {
	Commands command.Runner
	// Go and Git are the executables.
	Go, Git string
	// Out receives the tests' output, which the run's log also keeps.
	Out      io.Writer
	Progress *evidence.Progress
}

// Run runs o on p: Preflight, Up and Attach, the go test command Build
// returns, then Diagnostics after a failure and Down in every exit path
// once Up has provisioned anything. It writes result.json into the run
// directory, which must exist, and returns the result.
func (l Lab) Run(ctx context.Context, p testinfrastructure.Provisioner, o Options) (journal.Result, error) {
	result := journal.Result{CapabilityProfile: o.Suite.ID()}
	revision, changed, err := l.Revision(ctx, o.Root)
	if err != nil {
		return result, err
	}
	result.Revision, result.Dirty = revision, len(changed) > 0
	if o.RecordFeatures && result.Dirty {
		// The map is keyed by the commit, so coverage of anything else
		// would be credited to code the commit does not hold.
		return result, fmt.Errorf("%w: --record-features records the map of commit %s, and the working tree changes %s",
			ErrOptions, revision, strings.Join(changed, ", "))
	}
	r := testinfrastructure.Run{Suite: o.Suite, Platform: o.Platform, Directory: o.Directory, Owner: journal.NewOwner(), Progress: l.Progress}
	if r.Platform == "" {
		r.Platform = o.Suite.ProvisionedTestInfrastructure
	}
	var owned bool
	err = func() error {
		pre, err := p.Preflight(ctx, r)
		if err != nil {
			return fmt.Errorf("preflight on %s: %w", r.Platform, err)
		}
		result.TerraformVersion = pre.TerraformVersion
		j, err := p.Up(ctx, r)
		owned = j.Owner != "" && j.Owner == r.Owner
		if err != nil {
			return fmt.Errorf("up on %s: %w", r.Platform, err)
		}
		return l.scenarios(ctx, p, r, j, o, &result)
	}()
	if err != nil {
		result.Error = err.Error()
		if owned {
			err = errors.Join(err, p.Diagnostics(context.WithoutCancel(ctx), r))
		}
	}
	if owned {
		cleanup, downErr := p.Down(context.WithoutCancel(ctx), r)
		raw, marshalErr := json.Marshal(cleanup)
		if downErr = errors.Join(downErr, marshalErr); downErr == nil {
			record := json.RawMessage(raw)
			result.Cleanup = &record
		} else {
			result.CleanupError = downErr.Error()
			err = errors.Join(err, downErr, p.Diagnostics(context.WithoutCancel(ctx), r))
		}
	}
	result.Passed = err == nil
	if werr := journal.WriteJSON(filepath.Join(o.Directory, journal.ResultFile), result); werr != nil {
		result.Passed = false
		err = errors.Join(err, werr)
	}
	return result, err
}

// scenarios hands the scenarios the deployment of j and runs them, then
// finishes the run on a platform that is a Finisher, before the feature
// map is recorded from the run's coverage.
func (l Lab) scenarios(ctx context.Context, p testinfrastructure.Provisioner, r testinfrastructure.Run, j journal.Deployment, o Options, result *journal.Result) error {
	d, err := p.Attach(ctx, j)
	if err != nil {
		return fmt.Errorf("attach: %w", err)
	}
	if d.Schema != 0 {
		o.Manifest = filepath.Join(o.Directory, ManifestFile)
		if err := deployment.Write(o.Manifest, &d); err != nil {
			return fmt.Errorf("attach: %w", err)
		}
	}
	inv, err := Build(o)
	if err != nil {
		return err
	}
	opa, err := l.query(ctx, o.Root, l.Go, "list", "-m", "-f", "{{.Version}}", "github.com/open-policy-agent/opa")
	if err != nil {
		return err
	}
	result.Run = &journal.Run{
		Features: strings.Join(inv.Features, FeatureSeparator), Tags: inv.Tags, ParallelJobPartition: inv.Partition,
		FIPS: o.FIPS, Images: Images(), OPA: strings.TrimSpace(opa),
	}
	if err := l.test(ctx, inv, o); err != nil {
		return err
	}
	if f, ok := p.(testinfrastructure.Finisher); ok {
		if err := f.Finish(ctx, r); err != nil {
			return fmt.Errorf("finish on %s: %w", r.Platform, err)
		}
	}
	if inv.Cucumber == "" {
		return nil
	}
	c, err := ReadCensus(inv.Cucumber)
	if err != nil {
		return err
	}
	if err := c.Check(inv); err != nil {
		return err
	}
	result.Census = c.Record()
	file := filepath.Join(o.Directory, selection.FeaturesFile)
	recorder := featuremap.Recorder{Commands: l.Commands, Go: l.Go, Dir: o.Root}
	switch {
	case inv.Record:
		m, err := recorder.Record(ctx, inv.Cover, result.Revision, file)
		if err != nil {
			return err //nolint:wrapcheck // featuremap names the map
		}
		l.line(o.Suite.ID(), fmt.Sprintf("recorded %d features in %s", len(m.Features), file))
	case inv.RecordCapabilityProfile:
		m, err := recorder.RecordCapabilityProfile(ctx, inv.Cover, o.Suite.ID(), result.Revision, file)
		if err != nil {
			return err //nolint:wrapcheck // featuremap names the map
		}
		l.line(o.Suite.ID(), fmt.Sprintf("recorded suite %s covering %d packages in %s", o.Suite.ID(), len(m.CapabilityProfiles[o.Suite.ID()].Packages), file))
	}
	return nil
}

// test runs the invocation into an empty coverage directory, copying its
// output to the run's log.
func (l Lab) test(ctx context.Context, inv Invocation, o Options) error {
	if inv.Cover != filepath.Join(o.Directory, CoverProvisioned) {
		if err := os.RemoveAll(inv.Cover); err != nil {
			return fmt.Errorf("clear %s: %w", inv.Cover, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(inv.Cover), 0o750); err != nil {
		return fmt.Errorf("coverage directory: %w", err)
	}
	if err := os.Mkdir(inv.Cover, 0o750); err != nil {
		return fmt.Errorf("coverage directory: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(inv.Log), 0o700); err != nil {
		return fmt.Errorf("evidence directory: %w", err)
	}
	log, err := os.OpenFile(inv.Log, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the run's own log
	if err != nil {
		return fmt.Errorf("acceptance log: %w", err)
	}
	defer func() { _ = log.Close() }()
	out := io.Writer(log)
	if l.Out != nil {
		out = io.MultiWriter(l.Out, log)
	}
	started := time.Now()
	l.line(o.Suite.ID(), inv.Entry+" started; output in "+inv.Log)
	err = l.goTest(ctx, inv, o.Suite.ID(), out)
	if errors.Is(err, errTests) {
		l.line(o.Suite.ID(), inv.Entry+" failed after "+evidence.Duration(time.Since(started)))
		return fmt.Errorf("%w; complete evidence retained in %s", ErrFailed, filepath.Dir(inv.Log))
	}
	if err != nil {
		return fmt.Errorf("run %s: %w", o.Suite.ID(), err)
	}
	l.line(o.Suite.ID(), inv.Entry+" passed after "+evidence.Duration(time.Since(started)))
	return nil
}

// errTests marks a run whose tests failed, as against one whose go
// commands could not list or start them.
var errTests = errors.New("tests failed")

// goTest runs inv's go test commands, their output to out.
func (l Lab) goTest(ctx context.Context, inv Invocation, where string, out io.Writer) error {
	run := func(args []string, label string) error {
		err := command.Run(ctx, l.Commands, command.Spec{
			Path: l.Go, Args: args, Env: inv.Env, Dir: inv.Dir, Stdout: out, Stderr: out,
			Label: label, Progress: l.Progress, Where: where,
		})
		if errors.Is(err, command.ErrExit) {
			return fmt.Errorf("%w: %w", errTests, err)
		}
		return err //nolint:wrapcheck // test names the suite
	}
	if len(inv.Packages) == 0 {
		return run(inv.Args, "go test "+where)
	}
	res, err := perpackage.Run(ctx, l.Commands, perpackage.Options{
		Go: l.Go, Dir: inv.Dir, Env: inv.Env, Module: Module, Flags: inv.Args, Packages: inv.Packages,
		Profile: filepath.Join(inv.Cover, ProfileFile), Out: out, Progress: l.Progress, Where: where,
	})
	l.line(where, fmt.Sprintf("%d packages, %d replayed from the cache, %d failed", len(res.Packages), res.Cached, len(res.Failed)))
	if len(res.Failed) > 0 {
		return fmt.Errorf("%w: %w", errTests, err)
	}
	if err != nil || inv.Fresh == nil {
		return err //nolint:wrapcheck // perpackage names go test
	}
	return run(inv.Fresh, "go test "+CryptoMode)
}

func (l Lab) line(where, message string) {
	if l.Progress != nil {
		l.Progress.Line(where, message)
	}
}

// Revision is the commit checked out at root and the paths where the
// working tree differs from it.
func (l Lab) Revision(ctx context.Context, root string) (string, []string, error) {
	head, err := l.query(ctx, root, l.Git, "-C", root, "rev-parse", "HEAD")
	if err != nil {
		return "", nil, err
	}
	status, err := l.query(ctx, root, l.Git, "-C", root, "status", "--porcelain")
	if err != nil {
		return "", nil, err
	}
	var changed []string
	for line := range strings.SplitSeq(status, "\n") {
		// Each line is two status letters, a space and the path.
		if len(line) > 3 {
			changed = append(changed, strings.TrimSpace(line[3:]))
		}
	}
	return strings.TrimSpace(head), changed, nil
}

func (l Lab) query(ctx context.Context, dir, executable string, args ...string) (string, error) {
	var out bytes.Buffer
	err := command.Run(ctx, l.Commands, command.Spec{
		Path: executable, Args: args, Dir: dir, Env: append(os.Environ(), "GOWORK=off", EnvNoGitLocks), Stdout: &out, Bound: queryBound,
	})
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", filepath.Base(executable), strings.Join(args, " "), err)
	}
	return out.String(), nil
}

// Images are the service images result.json records, keyed
// <service>_image: the digests test/deps pins.
func Images() map[string]string {
	return map[string]string{
		"postgres_image": deps.ImagePostgres, "objectstore_image": deps.ImageObjectStore,
		"gitea_image": deps.ImageGitea, "k3s_image": deps.ImageK3s,
	}
}
