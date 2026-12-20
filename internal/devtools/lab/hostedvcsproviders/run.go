package hostedvcsproviders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// RunSuite runs the vcs-provider-integration capability profile against
// the provisioner's provider: Preflight, then the provider started, its
// webhook path open, its stale repositories swept and its root applied;
// its source contract; each feature file of Phases on a Docker services
// deployment of its own; and Down on every exit once anything was
// started. An optional provider whose prerequisites are missing runs
// nothing: result.json records it skipped and not passed, and RunSuite
// returns no error. It writes result.json into the run directory, which
// must exist.
func (p *Provisioner) RunSuite(ctx context.Context, l acceptancerun.Lab, o acceptancerun.Options) (journal.Result, error) {
	result := journal.Result{CapabilityProfile: o.Suite.ID(), VersionControlProvider: p.Provider, Narrowed: o.Narrowed()}
	if p.Out == nil {
		p.Out = l.Out
	}
	revision, changed, err := l.Revision(ctx, o.Root)
	if err != nil {
		return result, fmt.Errorf("%w: %w", ErrPlatform, err)
	}
	result.Revision, result.Dirty = revision, len(changed) > 0
	if len(o.Features) > 0 {
		return result, fmt.Errorf("%w runs its feature files, %s, each on a deployment of its own; --tags narrows them", ErrPlatform, strings.Join(Phases, ", "))
	}
	r := testinfrastructure.Run{
		Suite:     o.Suite,
		Platform:  capabilityprofile.InfrastructureHostedVCSProviders,
		Directory: o.Directory,
		Owner:     journal.NewOwner(),
		Progress:  l.Progress,
	}
	// The provider root of a run attached to a cloud deployment is a stage
	// of the cloud run, whose engine holds its state to the cloud run's owner.
	if p.attachedRun() {
		r.Owner = p.Deployment.Owner
	}
	pre, err := p.Preflight(ctx, r)
	if errors.Is(err, ErrSkipped) {
		result.Skipped = err.Error()
		p.line(r, "skipped: "+err.Error())
		return result, writeResult(o.Directory, &result)
	}
	var owned bool
	if err == nil {
		result.TerraformVersion = pre.TerraformVersion
		owned, err = p.runProfile(ctx, l, o, r, &result)
	} else {
		err = fmt.Errorf("preflight on %s: %w", capabilityprofile.InfrastructureHostedVCSProviders, err)
	}
	if err != nil {
		result.Error = p.redact(err.Error())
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
	if werr := writeResult(o.Directory, &result); werr != nil {
		result.Passed = false
		err = errors.Join(err, werr)
	}
	return result, err
}

func writeResult(dir string, result *journal.Result) error {
	if err := journal.WriteJSON(filepath.Join(dir, journal.ResultFile), result); err != nil {
		return fmt.Errorf("%w: %w", ErrPlatform, err)
	}
	return nil
}

func (p *Provisioner) line(r testinfrastructure.Run, message string) {
	if r.Progress != nil {
		r.Progress.Line(p.Provider, message)
	}
}

// runProfile starts the provider and runs the source contract and the phases,
// reporting whether the run owns anything Down must remove. Every phase
// runs even after one fails, so a night's run reports them all.
func (p *Provisioner) runProfile(ctx context.Context, l acceptancerun.Lab, o acceptancerun.Options, r testinfrastructure.Run, result *journal.Result) (bool, error) {
	pv, err := p.provider()
	if err != nil {
		return false, err
	}
	s, err := p.up(ctx, r, pv)
	if err != nil {
		return s.owned, fmt.Errorf("up on %s: %w", capabilityprofile.InfrastructureHostedVCSProviders, err)
	}
	phase := p.source(ctx, l, o, pv, s.env)
	result.Phases = append(result.Phases, phase)
	failed := []string{}
	if !phase.Passed {
		failed = append(failed, phase.Name)
	}
	for _, name := range Phases {
		phase := p.phase(ctx, l, o, r, name, s)
		result.Phases = append(result.Phases, phase)
		if !phase.Passed {
			failed = append(failed, phase.Name)
		}
	}
	if len(failed) > 0 {
		return true, fmt.Errorf("%w: %s failed: %s; each phase's records are in its directory", acceptancerun.ErrFailed, p.Provider, strings.Join(failed, ", "))
	}
	census := journal.Census{}
	for _, ph := range result.Phases {
		if ph.Census != nil {
			census.GherkinFeatureScenarios += ph.GherkinFeatureScenarios
			census.Steps += ph.Steps
		}
	}
	result.Census = &census
	return true, nil
}

// started is what up leaves for the phases.
type started struct {
	owned   bool
	section deployment.VCS
	env     map[string]string
	// manifest is the manifest file of a run attached to a cloud
	// deployment, which every phase reads.
	manifest string
}

// up writes the run's journals, starts the provider, opens its webhook
// path, sweeps its stale repositories, applies its root and returns the
// vcs section and environment the phases run with.
func (p *Provisioner) up(ctx context.Context, r testinfrastructure.Run, pv Provider) (started, error) {
	spec := pv.Spec()
	if _, err := os.Lstat(filepath.Join(r.Directory, journal.File)); !errors.Is(err, os.ErrNotExist) {
		return started{}, fmt.Errorf("%w: %s", localdockerservices.ErrAdopt, r.Directory)
	}
	j := journal.Deployment{
		Schema:                        journal.Schema,
		Owner:                         r.Owner,
		HostingEnvironment:            r.Suite.HostingEnvironment,
		CapabilityProfile:             r.Suite.ID(),
		Terraform:                     p.Terraform,
		ProvisionedTestInfrastructure: string(capabilityprofile.InfrastructureHostedVCSProviders),
	}
	if err := journal.Write(r.Directory, &j); err != nil {
		return started{}, fmt.Errorf("deployment journal: %w", err)
	}
	s := started{owned: true}
	rec := &record{Provider: spec.Name, Suffix: p.suffix(r.Owner)}
	if err := writeRecord(r.Directory, rec); err != nil {
		return s, err
	}
	for _, dir := range []string{ProviderDirectory, filepath.Join(ProviderDirectory, StageDirectory), HookDirectory} {
		if err := os.Mkdir(filepath.Join(r.Directory, dir), 0o700); err != nil {
			return s, fmt.Errorf("%w: %w", ErrPlatform, err)
		}
	}
	h := p.host(r, r.Owner)
	rec.Started = true
	if err := writeRecord(r.Directory, rec); err != nil {
		return s, err
	}
	h.Line(spec.Name + ": starting")
	if err := pv.Start(ctx, h); err != nil {
		return s, fmt.Errorf("start %s: %w", spec.Name, err)
	}
	env, err := pv.Environment(h)
	if err != nil {
		return s, fmt.Errorf("%s's environment: %w", spec.Name, err)
	}
	p.secrets(env)
	public, listen, err := p.webhooks(ctx, r, pv, rec)
	if err != nil {
		return s, err
	}
	rec.PublicURL = public
	if err := writeRecord(r.Directory, rec); err != nil {
		return s, err
	}
	swept, err := pv.Sweep(ctx, h)
	if err != nil {
		return s, fmt.Errorf("sweep %s: %w", spec.Name, err)
	}
	if len(swept) > 0 {
		h.Line(fmt.Sprintf("%s: swept %d repositories more than a day old: %s", spec.Name, len(swept), strings.Join(swept, ", ")))
	}
	vars, err := p.variables(pv, r.Owner, rec.Suffix)
	if err != nil {
		return s, fmt.Errorf("apply %s: %w", spec.Name, err)
	}
	rec.Applying = true
	if err := writeRecord(r.Directory, rec); err != nil {
		return s, err
	}
	rt, err := p.rootOf(r, pv, env)
	if err != nil {
		return s, err
	}
	outputs, err := p.apply(ctx, rt, h, pv, vars, rec.Suffix)
	if err != nil {
		return s, err
	}
	tests, err := pv.TestEnv(h, outputs)
	if err != nil {
		return s, fmt.Errorf("%s's tests' environment: %w", spec.Name, err)
	}
	p.secrets(tests)
	s.env = maps.Clone(env)
	maps.Copy(s.env, tests)
	s.section = deployment.VCS{
		PublicURL: public, WebhookListen: listen, HookJournals: filepath.Join(r.Directory, HookDirectory),
		TerraformRoot: p.root(spec), TerraformData: filepath.Join(rt.directory(), terraform.DataDirectory),
		TerraformVariables: filepath.Join(rt.directory(), terraform.VariablesFile),
	}
	if app, ok := pv.(AppHook); ok {
		s.section.GitHub = app.Section(h)
	}
	if p.attachedRun() {
		s.manifest, err = p.attachedManifest(r, s.section)
		return s, err
	}
	if err := s.section.Validate(); err != nil {
		return s, fmt.Errorf("%w: %w", ErrPlatform, err)
	}
	return s, nil
}

// webhooks returns the public URL the provider delivers the run's webhooks
// to and the address the run's listener listens on: for a run attached to
// a cloud deployment the deployment's own public URL and no listener, as
// the deployment receives them itself; otherwise the path deliver opens,
// journalled as delivering before it opens.
func (p *Provisioner) webhooks(ctx context.Context, r testinfrastructure.Run, pv Provider, rec *record) (string, string, error) {
	if p.attachedRun() {
		if p.Deployment.Platform == nil || p.Deployment.Platform.PublicURL == "" {
			return "", "", fmt.Errorf("%w: the cloud deployment's manifest names no public URL", ErrPlatform)
		}
		return p.Deployment.Platform.PublicURL, "", nil
	}
	rec.Delivering = true
	if err := writeRecord(r.Directory, rec); err != nil {
		return "", "", err
	}
	return p.deliver(ctx, r, pv)
}

// deliver opens the provider's webhook path and returns the public URL
// that reaches the run and the address its listener listens on. A tunnel
// that does not open, or that opens but is not proved reachable within
// tunnel.ReachBound, fails the run.
func (p *Provisioner) deliver(ctx context.Context, r testinfrastructure.Run, pv Provider) (string, string, error) {
	spec := pv.Spec()
	h := p.host(r, r.Owner)
	if b, ok := pv.(Bridged); ok {
		gateway, err := Gateway(ctx, h, b.Container(h))
		if err != nil {
			return "", "", err
		}
		return "http://" + gateway + ":" + Listener, "0.0.0.0:" + Listener, nil
	}
	dir := filepath.Join(r.Directory, ProviderDirectory, TunnelDirectory)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrPlatform, err)
	}
	h.Line(spec.Name + ": opening the quick tunnel")
	public, stop, err := p.tunnels().Open(ctx, dir, "http://127.0.0.1:"+Listener)
	if err != nil {
		err = fmt.Errorf("%s's webhooks reach the run through a quick tunnel, which did not open: %w", spec.Name, err)
		// Why cloudflared ended is in its own output, which the tunnel
		// keeps out of errors: the run's evidence keeps the last
		// session's log instead, and the error names where.
		if log, logErr := tunnel.ReadLog(dir); logErr == nil &&
			evidence.Publish(r.Directory, TunnelLog, p.redact(log), nil) == nil {
			err = fmt.Errorf("%w (cloudflared's log of the last session is %s/%s)", err, evidence.Directory, TunnelLog)
		}
		return "", "", err
	}
	p.mu.Lock()
	if p.open == nil {
		p.open = map[string]func(context.Context) error{}
	}
	p.open[dir] = stop
	p.mu.Unlock()
	// The hostname alone aims requests at the run's listener as the URL
	// does, and errors name it bare, so it is kept out of the evidence and
	// masked as the URL is.
	p.tunnelHost(public)
	if u, err := url.Parse(public); err == nil {
		p.tunnelHost(u.Hostname())
	}
	// A provider resolves the hostname itself and refuses or drops a URL
	// it cannot resolve yet, so no hook is set or leased until the
	// tunnel is proved to reach the listener's address. Down stops the
	// tunnel of a run that fails here.
	listen := "127.0.0.1:" + Listener
	h.Line(fmt.Sprintf("%s: waiting up to %s for the quick tunnel to resolve publicly and reach the run", spec.Name, evidence.Duration(tunnel.ReachBound)))
	waited := p.now()
	if err := p.reach(ctx, public, listen); err != nil {
		err = fmt.Errorf("%s's webhooks reach the run through a quick tunnel, which opened but did not reach the run: %w", spec.Name, err)
		// Down stops the tunnel after this, and the metrics server goes
		// with it, so the evidence is kept now.
		if p.keepTunnelEvidence(ctx, r.Directory, dir) {
			err = fmt.Errorf("%w (cloudflared's log and metrics are %s/%s and %s/%s)", err, evidence.Directory, TunnelLog, evidence.Directory, TunnelMetrics)
		}
		return "", "", err
	}
	h.Line(fmt.Sprintf("%s: the quick tunnel reaches the run after %s", spec.Name, evidence.Duration(p.now().Sub(waited))))
	return public, listen, nil
}

// apply plans and applies the stage with vars, retrying a transient
// failure, and returns its outputs as strings. Before each plan an
// Adopter names the run's repositories its root imports.
func (p *Provisioner) apply(ctx context.Context, rt root, h Host, pv Provider, vars map[string]any, suffix string) (map[string]string, error) {
	err := p.retry(ctx, rt.where(), h.Progress, func() error {
		if err := rt.init(ctx); err != nil {
			return err
		}
		if a, ok := pv.(Adopter); ok {
			adopt, err := adoption(ctx, rt, h, a, suffix)
			if err != nil {
				return err
			}
			vars["adopt"] = adopt
		}
		return rt.apply(ctx, vars)
	})
	if err != nil {
		return nil, fmt.Errorf("apply %s: %w", rt.where(), err)
	}
	raw, err := rt.outputs(ctx)
	if err != nil {
		return nil, fmt.Errorf("the outputs of %s: %w", rt.where(), err)
	}
	outputs := make(map[string]string, len(raw))
	for name, value := range raw {
		var s string
		if json.Unmarshal(value, &s) != nil {
			s = string(value)
		}
		outputs[name] = s
	}
	return outputs, nil
}

// adoption is a's adopt variable for stage: the run's repositories the
// service holds that the stage's state, when it has one, lacks.
func adoption(ctx context.Context, rt root, h Host, a Adopter, suffix string) ([]string, error) {
	managed, err := rt.managed(ctx)
	if err != nil {
		return nil, fmt.Errorf("the repositories of %s: %w", rt.where(), err)
	}
	adopt, err := a.Adopt(ctx, h, suffix, managed)
	if err != nil {
		return nil, fmt.Errorf("the repositories %s holds: %w", rt.where(), err)
	}
	if len(adopt) > 0 {
		h.Line(fmt.Sprintf("%s holds %s, which the state lacks; the apply imports it", rt.where(), strings.Join(adopt, ", ")))
	}
	if adopt == nil {
		adopt = []string{}
	}
	return adopt, nil
}

// transient are the marks of a failure a provider's service or network
// causes and a later attempt can pass: a server error, a reset or timed
// out connection, the bare "(failed)" a push rejected mid-stream reports,
// and a resource whose read straight after its create found nothing,
// which an Adopter's next attempt imports.
var transient = []string{
	"500 Internal Server Error", "502 Bad Gateway", "503 Service Unavailable", "504 Gateway Timeout",
	"status code 500", "status code 502", "status code 503", "status code 504",
	"HTTP 500", "HTTP 502", "HTTP 503", "HTTP 504", "Internal Server Error",
	"connection reset by peer", "i/o timeout", "TLS handshake timeout", "unexpected EOF",
	"(failed)", "the remote end hung up unexpectedly",
	"Root object was present, but now absent",
}

// Transient reports whether err is a Terraform failure whose summary or
// log excerpt carries a mark of a transient failure.
func Transient(err error) bool {
	var f *terraform.Failure
	if !errors.As(err, &f) {
		return false
	}
	text := f.Summary + "\n" + strings.Join(f.Excerpt, "\n")
	return slices.ContainsFunc(transient, func(mark string) bool { return strings.Contains(text, mark) })
}

// retry runs attempt on stage up to ApplyAttempts times while it fails
// with a transient error, waiting ApplyBackoff and then twice that
// between attempts. Applying again re-creates what a failed attempt left
// tainted, such as a seed whose push failed.
func (p *Provisioner) retry(ctx context.Context, where string, progress *evidence.Progress, attempt func() error) error {
	wait := ApplyBackoff
	for n := 1; ; n++ {
		err := attempt()
		if err == nil || !Transient(err) || n == ApplyAttempts {
			if err != nil && n > 1 {
				return fmt.Errorf("after %d attempts: %w", n, err)
			}
			return err
		}
		if progress != nil {
			progress.Line(where, fmt.Sprintf("attempt %d failed transiently; trying again in %s", n, evidence.Duration(wait)))
		}
		if err := p.wait(ctx, wait); err != nil {
			return err
		}
		wait *= 2
	}
}

// source runs the provider's source contract, TestE2E<Provider>SourceContract, in its
// adapter's package, with its coverage in source/coverage and its output
// in source/evidence.
func (p *Provisioner) source(ctx context.Context, l acceptancerun.Lab, o acceptancerun.Options, pv Provider, env map[string]string) journal.Phase {
	spec := pv.Spec()
	phase := journal.Phase{Name: SourcePhase, Directory: SourcePhase}
	dir := filepath.Join(o.Directory, SourcePhase)
	cover := filepath.Join(dir, acceptancerun.CoverProvisioned)
	fail := func(err error) journal.Phase {
		phase.Error = p.redact(err.Error())
		return phase
	}
	for _, d := range []string{dir, cover, filepath.Join(dir, evidence.Directory)} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return fail(fmt.Errorf("%w: %w", ErrPlatform, err))
		}
	}
	log, err := os.OpenFile(filepath.Join(dir, evidence.Directory, SourceLog), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the run's own log
	if err != nil {
		return fail(fmt.Errorf("%w: %w", ErrPlatform, err))
	}
	defer func() { _ = log.Close() }()
	out := io.Writer(&redacting{p: p, w: log})
	if l.Out != nil {
		out = io.MultiWriter(&redacting{p: p, w: l.Out}, out)
	}
	args := []string{
		"test", "-count=1", "-v", "-run", "^" + spec.Test + "$", "-timeout", sourceBound.String(),
		"-covermode=atomic", "-cover", "-coverpkg=" + acceptancerun.Module + "/...",
		"./" + Adapters + "/" + spec.Adapter, "-args", "-test.gocoverdir=" + cover,
	}
	environ := append(slices.Clone(o.Environ), "GOWORK=off")
	for _, k := range slices.Sorted(maps.Keys(env)) {
		environ = append(environ, k+"="+env[k])
	}
	started := time.Now()
	p.line(testinfrastructure.Run{Progress: l.Progress}, spec.Test+" started; output in "+filepath.Join(dir, evidence.Directory, SourceLog))
	err = command.Run(ctx, l.Commands, command.Spec{
		Path: l.Go, Args: args, Env: environ, Dir: o.Root, Stdout: out, Stderr: out,
		Bound: sourceBound + time.Minute, Label: "go test " + spec.Test, Progress: l.Progress, Where: spec.Name,
	})
	if err != nil {
		p.line(testinfrastructure.Run{Progress: l.Progress}, spec.Test+" failed after "+evidence.Duration(time.Since(started)))
		return fail(fmt.Errorf("the source contract %s: %w", spec.Test, err))
	}
	p.line(testinfrastructure.Run{Progress: l.Progress}, spec.Test+" passed after "+evidence.Duration(time.Since(started)))
	phase.Passed = true
	return phase
}

// redacting writes through p's redactor, a write at a time.
type redacting struct {
	p *Provisioner
	w io.Writer
}

func (r *redacting) Write(b []byte) (int, error) {
	if _, err := io.WriteString(r.w, r.p.redact(string(b))); err != nil {
		return 0, fmt.Errorf("%w: %w", ErrPlatform, err)
	}
	return len(b), nil
}

// phase runs one feature file on a Docker services deployment of its own,
// in the run directory's subdirectory of the phase's name, with the
// provider's environment and the @version-control-provider: tag of the
// provider; a run attached to a cloud deployment runs it against that
// deployment instead.
func (p *Provisioner) phase(ctx context.Context, l acceptancerun.Lab, o acceptancerun.Options, r testinfrastructure.Run, name string, s started) journal.Phase {
	phase := journal.Phase{Name: name, Directory: name}
	dir := filepath.Join(o.Directory, name)
	rec, err := readRecord(r.Directory)
	if err == nil {
		rec.Phases = append(rec.Phases, name)
		err = writeRecord(r.Directory, rec)
	}
	if err == nil {
		err = os.Mkdir(dir, 0o700)
	}
	if err != nil {
		phase.Error = err.Error()
		return phase
	}
	if p.attachedRun() {
		po := p.attachedOptions(o, name, s.manifest)
		po.Environ = environ(o.Environ, s.env)
		res, err := p.profile(ctx, l, po)
		phase.Census = res.Census
		if err != nil {
			phase.Error = p.redact(err.Error())
		} else {
			phase.Passed = res.Passed
		}
		return phase
	}
	po := o
	po.Directory = dir
	po.Platform = capabilityprofile.InfrastructureHostedVCSProviders
	po.Features = []string{FeatureFile(name)}
	po.Tags = "@version-control-provider:" + p.Provider
	if o.Tags != "" {
		po.Tags = "(" + po.Tags + ") and (" + o.Tags + ")"
	}
	po.Environ = slices.Clone(o.Environ)
	for _, k := range slices.Sorted(maps.Keys(s.env)) {
		po.Environ = append(po.Environ, k+"="+s.env[k])
	}
	section := s.section
	run := p.RunPhase
	if run == nil {
		run = func(ctx context.Context, l acceptancerun.Lab, pl testinfrastructure.Provisioner, o acceptancerun.Options) (journal.Result, error) {
			return l.Run(ctx, pl, o)
		}
	}
	res, err := run(ctx, l, p.services(&section), po)
	phase.Census = res.Census
	if err != nil {
		phase.Error = p.redact(err.Error())
	} else {
		phase.Passed = res.Passed
	}
	// Only a run delivered through a quick tunnel has a session to read.
	tunnelDir := filepath.Join(r.Directory, ProviderDirectory, TunnelDirectory)
	if _, statErr := os.Stat(filepath.Join(tunnelDir, "session.json")); !phase.Passed && statErr == nil {
		_ = p.keepTunnelEvidence(ctx, dir, tunnelDir)
	}
	return phase
}

// keepTunnelEvidence copies the quick tunnel's log and one scrape of its
// metrics, read while the tunnel still runs, into the evidence of the
// directory dir: a failed phase's, or the run's when the tunnel never
// became reachable. Each is kept on its own: a scrape that fails is recorded
// in its file, since the log alone still serves and a missing file would
// hide why. It reports whether both files were published, so an error names only
// evidence that exists.
func (p *Provisioner) keepTunnelEvidence(ctx context.Context, dir, tunnelDir string) bool {
	logged := false
	if log, err := tunnel.ReadLog(tunnelDir); err == nil {
		logged = evidence.Publish(dir, TunnelLog, p.redact(log), nil) == nil
	}
	scrape, err := tunnel.ScrapeMetrics(ctx, tunnelDir)
	if err != nil {
		scrape = "no metrics scrape: " + err.Error() + "\n"
	}
	return evidence.Publish(dir, TunnelMetrics, p.redact(scrape), nil) == nil && logged
}
