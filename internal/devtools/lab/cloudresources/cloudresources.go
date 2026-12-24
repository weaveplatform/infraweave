package cloudresources

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// The records a run writes. ProfilesDirectory is where every capability
// profile's records lie, as a managed cloud platform run writes them, so
// one artifact path and one result path serve every cloud run.
const (
	ProfilesDirectory = "profiles"
	// IdentitiesFile lists, per identity, its name, its cloud and the
	// names of the variables that held its principal.
	IdentitiesFile = "identities.json"
	// SignInDirectory, in the run directory and outside ProfilesDirectory,
	// holds each identity's token and credentials files while its go
	// tests run, so the evidence uploaded from ProfilesDirectory never
	// carries a token.
	SignInDirectory = "sign-in"
)

// IdentityVariable tells a go test function which identity it runs as:
// objectstoretest.IdentityEnv, whose contract replaces its delete check
// with one the cloud must refuse when the identity is the writer.
const IdentityVariable = "INFRAWEAVE_TEST_CLOUD_IDENTITY"

var (
	// ErrPreflight is returned for a run that lacks a variable its
	// capability profile file reads.
	ErrPreflight = errors.New("bootstrapped-cloud-resources preflight")
	// ErrRun is returned for a run this infrastructure does not take.
	ErrRun = errors.New("bootstrapped-cloud-resources run")
)

// Provisioner is the bootstrapped-cloud-resources infrastructure: it
// provisions nothing, and its run signs in as each identity of the
// capability profile file in turn and runs every package's go test
// functions as that identity.
type Provisioner struct {
	// Environ is the environment Preflight reads; nil is os.Environ.
	// RunSuite reads the environment its options carry instead.
	Environ func() []string
	// Client sends the sign-ins' token requests; nil is ciidentity's.
	Client *http.Client
}

var (
	_ testinfrastructure.Provisioner = (*Provisioner)(nil)
	_ acceptancerun.SuiteRunner      = (*Provisioner)(nil)
)

// New returns the infrastructure, reading infraweave-lab's environment.
func New() *Provisioner { return &Provisioner{} }

func (p *Provisioner) environ() []string {
	if p.Environ == nil {
		return os.Environ()
	}
	return p.Environ()
}

// Preflight fails, naming every variable the capability profile file
// reads that is unset or empty in one error, and fails with
// ciidentity.ErrNoTokenEndpoint outside a GitHub Actions job that may
// mint tokens. A missing variable never skips the run.
func (p *Provisioner) Preflight(_ context.Context, r testinfrastructure.Run) (testinfrastructure.Prerequisites, error) {
	_, err := preflight(r.Suite, p.environ())
	return testinfrastructure.Prerequisites{}, err
}

// Up provisions nothing: the resources are the one-time bootstrap roots'.
// Its journal has no owner, so a run calls neither Diagnostics nor Down.
func (*Provisioner) Up(context.Context, testinfrastructure.Run) (journal.Deployment, error) {
	return journal.Deployment{}, nil
}

// Attach hands the go test functions no manifest: their inputs are
// variables.
func (*Provisioner) Attach(context.Context, testinfrastructure.Run, journal.Deployment) (deployment.Manifest, error) {
	return deployment.Manifest{}, nil
}

// Diagnostics retains nothing beyond each identity's log.
func (*Provisioner) Diagnostics(context.Context, testinfrastructure.Run) error { return nil }

// Down removes nothing: the one-time roots outlive every run, and each
// bucket's lifecycle rule clears what a failed go test leaves.
func (*Provisioner) Down(context.Context, testinfrastructure.Run) (journal.Cleanup, error) {
	return journal.Cleanup{Passed: true}, nil
}

// lookup returns the value of a variable of environ; a later entry wins,
// as it does in a child process's environment.
func lookup(environ []string) func(string) string {
	values := map[string]string{}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok {
			values[k] = v
		}
	}
	return func(name string) string { return values[name] }
}

// variables are the names of every variable d reads, inputs before
// identities, each once.
func variables(d capabilityprofile.Definition) []string {
	var out []string
	add := func(name string) {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	for _, in := range d.Inputs {
		add(in.From)
	}
	for _, id := range d.Identities {
		for _, name := range id.Variables() {
			add(name)
		}
	}
	return out
}

// preflight returns the token endpoint of environ when every variable d
// reads is set there and the endpoint is too, and otherwise an error that
// names every one missing.
func preflight(d capabilityprofile.Definition, environ []string) (ciidentity.Source, error) {
	values := lookup(environ)
	var missing []string
	for _, name := range variables(d) {
		if values(name) == "" {
			missing = append(missing, name)
		}
	}
	var errs []error
	if len(missing) > 0 {
		errs = append(errs, fmt.Errorf("%w: %s reads %s, unset or empty: each is a secret of the hosting environment's GitHub environment, "+
			"which infraweave-lab bootstrap writes", ErrPreflight, d.ID(), strings.Join(missing, ", ")))
	}
	src, err := ciidentity.FromEnviron(environ)
	if err != nil {
		errs = append(errs, fmt.Errorf("%w: %w", ErrPreflight, err))
	}
	return src, errors.Join(errs...)
}

// identityRecord is one entry of IdentitiesFile: names alone, never a
// value.
type identityRecord struct {
	Name      string   `json:"name"`
	Cloud     string   `json:"cloud"`
	Variables []string `json:"variables"`
}

// RunSuite runs the capability profile: preflight, then, for each
// identity in the file's order, a sign-in through the job's token endpoint
// and go test -count=1 -v -run <run> <path> of each package in the file's
// order, in the repository, with the environment infraweave-lab was started
// with, cleaned of every cloud credential, plus GOWORK=off, each input,
// the sign-in and IdentityVariable. Every package of an identity runs; a
// failed identity ends the run before the next. Each identity is one
// phase, with its output in profiles/<capability profile>/<identity>.log
// and on infraweave-lab's output, the values of every variable the file reads
// replaced by the variable's name. result.json and identities.json go
// beside the logs.
func (p *Provisioner) RunSuite(ctx context.Context, l acceptancerun.Lab, o acceptancerun.Options) (journal.Result, error) {
	result := journal.Result{CapabilityProfile: o.Suite.ID(), Narrowed: o.Narrowed()}
	dir := filepath.Join(o.Directory, ProfilesDirectory, o.Suite.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return result, fmt.Errorf("%w: %w", ErrRun, err)
	}
	err := p.run(ctx, l, o, dir, &result)
	if err != nil {
		result.Error = err.Error()
	}
	result.Passed = err == nil
	if werr := journal.WriteJSON(filepath.Join(dir, journal.ResultFile), result); werr != nil {
		result.Passed = false
		err = errors.Join(err, werr)
	}
	return result, err
}

func (p *Provisioner) run(ctx context.Context, l acceptancerun.Lab, o acceptancerun.Options, dir string, result *journal.Result) error {
	if len(o.Features) > 0 || o.Tags != "" {
		return fmt.Errorf("%w: %s runs go test functions, which --features and --tags do not narrow", ErrRun, o.Suite.ID())
	}
	revision, changed, err := l.Revision(ctx, o.Root)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRun, err)
	}
	result.Revision, result.Dirty = revision, len(changed) > 0
	src, err := preflight(o.Suite, o.Environ)
	if err != nil {
		return fmt.Errorf("preflight on %s: %w", capabilityprofile.InfrastructureBootstrappedCloudResources, err)
	}
	src.Client = p.Client
	records := make([]identityRecord, 0, len(o.Suite.Identities))
	for _, id := range o.Suite.Identities {
		records = append(records, identityRecord{Name: id.Name, Cloud: id.Cloud(), Variables: id.Variables()})
	}
	if err := journal.WriteJSON(filepath.Join(dir, IdentitiesFile), records); err != nil {
		return fmt.Errorf("%w: %w", ErrRun, err)
	}
	values := lookup(o.Environ)
	redactor := &evidence.Redactor{}
	names := variables(o.Suite)
	// A longer value first, so a value that holds a shorter one is replaced
	// whole.
	slices.SortStableFunc(names, func(a, b string) int { return cmp.Compare(len(values(b)), len(values(a))) })
	for _, name := range names {
		redactor.Secret(values(name), "["+name+"]")
	}
	// A cloud's refusal names the account of a role or a key apart from it.
	for _, name := range names {
		for _, id := range evidence.IdentifiersIn(values(name)) {
			redactor.Identifiers(map[string]string{id.Key: id.Value})
		}
	}
	for _, id := range o.Suite.Identities {
		phase := p.phase(ctx, l, o, phaseRun{src: src, id: id, dir: dir, values: values, redactor: redactor})
		result.Phases = append(result.Phases, phase)
		if !phase.Passed {
			return fmt.Errorf("%w: %s failed as %s: %s", acceptancerun.ErrFailed, o.Suite.ID(), id.Name, phase.Error)
		}
	}
	return nil
}

// phaseRun is what one identity's phase runs with.
type phaseRun struct {
	src      ciidentity.Source
	id       capabilityprofile.Identity
	dir      string
	values   func(string) string
	redactor *evidence.Redactor
}

// phase signs in as the identity and runs every package as it, removing
// the sign-in's files once the packages have run.
func (p *Provisioner) phase(ctx context.Context, l acceptancerun.Lab, o acceptancerun.Options, pr phaseRun) journal.Phase {
	phase := journal.Phase{Name: pr.id.Name, Directory: path.Join(ProfilesDirectory, o.Suite.Name)}
	where := o.Suite.ID() + " as " + pr.id.Name
	signIn := filepath.Join(o.Directory, SignInDirectory, pr.id.Name)
	defer func() { _ = os.RemoveAll(signIn) }()
	additions, err := pr.src.SignIn(ctx, signIn, pr.id, pr.values)
	if err != nil {
		phase.Error = pr.redactor.Redact(err.Error())
		return phase
	}
	env := append(ciidentity.Clean(o.Environ), "GOWORK=off")
	for _, in := range o.Suite.Inputs {
		env = append(env, in.To+"="+pr.values(in.From))
	}
	env = append(env, additions...)
	env = append(env, IdentityVariable+"="+pr.id.Name)
	logFile := filepath.Join(pr.dir, pr.id.Name+".log")
	log, err := os.OpenFile(logFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the run's own log
	if err != nil {
		phase.Error = fmt.Sprintf("%v: %v", ErrRun, err)
		return phase
	}
	defer func() { _ = log.Close() }()
	sink := io.Writer(log)
	if l.Out != nil {
		sink = io.MultiWriter(l.Out, log)
	}
	out := &redacting{redactor: pr.redactor, w: sink}
	var failed []string
	for _, pkg := range o.Suite.Packages {
		started := time.Now()
		line(l, where, "go test -run '"+pkg.Run+"' "+pkg.Path+" started; output in "+logFile)
		err := command.Run(ctx, l.Commands, command.Spec{
			Path: l.Go, Args: []string{"test", "-count=1", "-v", "-run", pkg.Run, pkg.Path}, Env: env, Dir: o.Root,
			Stdout: out, Stderr: out, Label: "go test " + pkg.Path, Progress: l.Progress, Where: where,
		})
		outcome := "passed"
		if err != nil {
			outcome = "failed"
			failed = append(failed, pkg.Path+": "+pr.redactor.Redact(err.Error()))
		}
		line(l, where, "go test "+pkg.Path+" "+outcome+" after "+evidence.Duration(time.Since(started)))
	}
	if err := out.Flush(); err != nil {
		failed = append(failed, err.Error())
	}
	if len(failed) > 0 {
		phase.Error = fmt.Sprintf("go test failed in %s; output in %s", strings.Join(failed, "; "), path.Join(phase.Directory, pr.id.Name+".log"))
		return phase
	}
	phase.Passed = true
	return phase
}

func line(l acceptancerun.Lab, where, message string) {
	if l.Progress != nil {
		l.Progress.Line(where, message)
	}
}

// redacting writes whole lines through its redactor, so a value split
// across two writes of a command's output is still replaced; Flush
// writes what follows the last newline.
type redacting struct {
	mu       sync.Mutex
	redactor *evidence.Redactor
	w        io.Writer
	pending  []byte
}

func (r *redacting) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending = append(r.pending, b...)
	if i := bytes.LastIndexByte(r.pending, '\n'); i >= 0 {
		if _, err := io.WriteString(r.w, r.redactor.Redact(string(r.pending[:i+1]))); err != nil {
			return 0, fmt.Errorf("%w: %w", ErrRun, err)
		}
		r.pending = r.pending[i+1:]
	}
	return len(b), nil
}

// Flush writes the output that follows the last newline.
func (r *redacting) Flush() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pending) == 0 {
		return nil
	}
	_, err := io.WriteString(r.w, r.redactor.Redact(string(r.pending)))
	r.pending = nil
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRun, err)
	}
	return nil
}
