package scenario

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/featuremap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// ErrFailed is returned for a run whose tests failed.
var ErrFailed = errors.New("acceptance failed")

// queryBound bounds each git and go list a run asks before its tests.
const queryBound = 2 * time.Minute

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
func (l Lab) Run(ctx context.Context, p platform.Platform, o Options) (journal.Result, error) {
	result := journal.Result{Suite: o.Suite.Name}
	revision, changed, err := l.revision(ctx, o.Root)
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
	owner := o.Owner
	if owner == "" {
		owner = journal.NewOwner()
	} else if err := journal.CheckOwner(owner); err != nil {
		return result, fmt.Errorf("%w: %w", ErrOptions, err)
	}
	r := platform.Run{
		Suite: o.Suite, Platform: o.Platform, Directory: o.Directory, Revision: revision,
		Owner: owner, Progress: l.Progress,
	}
	if r.Platform == "" {
		r.Platform = o.Suite.Platform
	}
	if o.Suite.Bounds != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(o.Suite.Bounds.TTLMinutes)*time.Minute)
		defer cancel()
	}
	var owned bool
	err = func() error {
		pre, err := p.Preflight(ctx, r)
		if err != nil {
			return fmt.Errorf("preflight on %s: %w", r.Platform, err)
		}
		if pre.SkipReason != "" {
			result.Skipped, result.SkipReason = true, pre.SkipReason
			l.line(r.Suite.Name, pre.SkipReason)
			return nil
		}
		result.TerraformVersion = pre.TerraformVersion
		j, err := p.Up(ctx, r)
		owned = j.Owner != "" && j.Owner == r.Owner
		if err != nil {
			return fmt.Errorf("up on %s: %w", r.Platform, err)
		}
		return l.scenarios(ctx, p, j, o, &result)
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
	result.Passed = err == nil && !result.Skipped
	if werr := journal.WriteJSON(filepath.Join(o.Directory, journal.ResultFile), result); werr != nil {
		result.Passed = false
		err = errors.Join(err, werr)
	}
	return result, err
}

// scenarios hands the scenarios the deployment of j and runs them.
func (l Lab) scenarios(ctx context.Context, p platform.Platform, j journal.Deployment, o Options, result *journal.Result) error {
	d, err := p.Attach(ctx, j)
	if err != nil {
		return fmt.Errorf("attach: %w", err)
	}
	if d.Schema != 0 {
		o.Manifest = filepath.Join(o.Directory, ManifestFile)
		if err := deployment.WriteDeployment(o.Manifest, &d); err != nil {
			return fmt.Errorf("attach: %w", err)
		}
	}
	if provider, ok := p.(interface{ ScenarioEnvironment(string) []string }); ok {
		o.Environ = provider.ScenarioEnvironment(j.Owner)
	}
	if provider, ok := p.(interface {
		ScenarioRedactor(string) *evidence.Redactor
	}); ok {
		o.Redactor = provider.ScenarioRedactor(j.Owner)
	}
	if o.Platform == suite.PlatformVCS && len(o.Features) > 1 {
		return l.vcsPhases(ctx, o, result)
	}
	return l.executeScenarios(ctx, o, result)
}

// vcsPhases runs each feature in order against the same deployment. Each
// phase has its own test process and evidence so Godog's scenario shuffle
// cannot reorder the source checks and the scenarios that push new commits.
func (l Lab) vcsPhases(ctx context.Context, o Options, result *journal.Result) error {
	coverage := filepath.Join(o.Directory, CoverLab)
	if err := os.Mkdir(coverage, 0o750); err != nil {
		return fmt.Errorf("VCS coverage directory: %w", err)
	}
	census := journal.Census{}
	for i, file := range o.Features {
		name := fmt.Sprintf("%02d-%s", i+1, strings.TrimSuffix(filepath.Base(file), ".feature"))
		phase := o
		phase.Directory = filepath.Join(o.Directory, "phases", name)
		phase.Features = []string{file}
		receipt := journal.Result{Revision: result.Revision}
		err := l.executeScenarios(ctx, phase, &receipt)
		if receipt.Run != nil {
			result.Run = receipt.Run
			result.Features = strings.Join(o.Features, FeatureSeparator)
		}
		phaseCover := filepath.Join(phase.Directory, CoverLab)
		if moveErr := os.Rename(phaseCover, filepath.Join(coverage, name)); moveErr != nil && !errors.Is(moveErr, os.ErrNotExist) {
			return errors.Join(err, fmt.Errorf("collect VCS phase coverage: %w", moveErr))
		}
		if err != nil {
			return fmt.Errorf("VCS feature %s: %w", file, err)
		}
		census.Scenarios += receipt.Scenarios
		census.Steps += receipt.Steps
	}
	result.Census = &census
	return nil
}

func (l Lab) executeScenarios(ctx context.Context, o Options, result *journal.Result) error {
	inv, err := Build(o)
	if err != nil {
		return err
	}
	opa, err := l.query(ctx, o.Root, l.Go, "list", "-m", "-f", "{{.Version}}", "github.com/open-policy-agent/opa")
	if err != nil {
		return err
	}
	result.Run = &journal.Run{
		Features: strings.Join(inv.Features, FeatureSeparator), Tags: inv.Tags, Partition: inv.Partition,
		FIPS: o.FIPS, Images: Images(), OPA: strings.TrimSpace(opa),
	}
	if err := l.test(ctx, inv, o); err != nil {
		return err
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
	if !inv.Record {
		return nil
	}
	file := filepath.Join(o.Directory, selection.FeaturesFile)
	r := featuremap.Recorder{Commands: l.Commands, Go: l.Go, Dir: o.Root, Keep: true}
	m, err := r.Record(ctx, inv.Cover, result.Revision, file)
	if err != nil {
		return err //nolint:wrapcheck // featuremap names the map
	}
	l.line(o.Suite.Name, fmt.Sprintf("recorded %d features in %s", len(m.Features), file))
	return nil
}

// test runs the invocation into an empty coverage directory, copying its
// output to the run's log.
func (l Lab) test(ctx context.Context, inv Invocation, o Options) error {
	if inv.Cover != filepath.Join(o.Directory, CoverLab) {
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
	var private *os.File
	var privateReport string
	if o.Redactor != nil {
		private, err = os.CreateTemp(o.Directory, "acceptance-private-")
		if err != nil {
			return fmt.Errorf("create private acceptance log: %w", err)
		}
		defer func() { _ = os.Remove(private.Name()) }()
		out = private
		if inv.Cucumber != "" {
			privateReport = filepath.Join(o.Directory, "cucumber-private.json")
			defer func() { _ = os.Remove(privateReport) }()
			inv.Env = slices.DeleteFunc(inv.Env, func(entry string) bool { return strings.HasPrefix(entry, EnvCucumber+"=") })
			inv.Env = append(inv.Env, EnvCucumber+"="+privateReport)
		}
	}
	started := time.Now()
	l.line(o.Suite.Name, inv.Entry+" started; output in "+inv.Log)
	err = command.Run(ctx, l.Commands, command.Spec{
		Path: l.Go, Args: inv.Args, Env: inv.Env, Dir: inv.Dir, Stdout: out, Stderr: out,
		Label: "go test " + o.Suite.Name, Progress: l.Progress, Where: o.Suite.Name,
	})
	if private != nil {
		public := io.Writer(log)
		if l.Out != nil {
			public = io.MultiWriter(log, l.Out)
		}
		err = errors.Join(err, o.publishOutput(private, privateReport, inv.Cucumber, public))
	}
	if errors.Is(err, command.ErrExit) {
		l.line(o.Suite.Name, inv.Entry+" failed after "+evidence.Duration(time.Since(started)))
		return fmt.Errorf("%w; complete evidence retained in %s", ErrFailed, filepath.Dir(inv.Log))
	}
	if err != nil {
		return fmt.Errorf("run %s: %w", o.Suite.Name, err)
	}
	l.line(o.Suite.Name, inv.Entry+" passed after "+evidence.Duration(time.Since(started)))
	return nil
}

func (o Options) publishOutput(raw *os.File, privateReport, cucumber string, out io.Writer) error {
	if err := raw.Close(); err != nil {
		return fmt.Errorf("close private acceptance log: %w", err)
	}
	text, err := os.ReadFile(raw.Name()) //nolint:gosec // the private log written by this run
	if err != nil {
		return fmt.Errorf("read private acceptance log: %w", err)
	}
	if _, err := io.WriteString(out, o.Redactor.Scrub(string(text))); err != nil {
		return fmt.Errorf("publish acceptance log: %w", err)
	}
	if privateReport == "" {
		return nil
	}
	report, err := os.ReadFile(privateReport) //nolint:gosec // the run's private Cucumber report
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read private Cucumber report: %w", err)
	}
	if err := evidence.WritePrivate(cucumber, []byte(o.Redactor.Scrub(string(report)))); err != nil {
		return fmt.Errorf("publish Cucumber report: %w", err)
	}
	return nil
}

func (l Lab) line(where, message string) {
	if l.Progress != nil {
		l.Progress.Line(where, message)
	}
}

// revision is the checked-out commit and the paths where the working tree
// differs from it.
func (l Lab) revision(ctx context.Context, root string) (string, []string, error) {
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
		Path: executable, Args: args, Dir: dir, Env: append(os.Environ(), "GOWORK=off"), Stdout: &out, Bound: queryBound,
	})
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", filepath.Base(executable), strings.Join(args, " "), err)
	}
	return out.String(), nil
}

// Images are the service images result.json records, with the
// keys: the digests test/deps pins.
func Images() map[string]string {
	return map[string]string{
		"postgres_image": deps.ImagePostgres, "objectstore_image": deps.ImageObjectStore,
		"gitea_image": deps.ImageGitea, "k3s_image": deps.ImageK3s,
	}
}
