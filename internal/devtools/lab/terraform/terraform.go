package terraform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// Timeout bounds every Terraform command but an apply or a destroy, whose
// bounds the capability profile gives.
const Timeout = 600 * time.Second

// VersionTimeout bounds reading Terraform's version.
const VersionTimeout = 60 * time.Second

// The files a stage keeps in its directory. The state file is the local
// backend's; a stage on a remote backend has none.
const (
	LogFile       = "terraform.log"
	VariablesFile = "variables.tfvars.json"
	PlanFile      = "deployment.tfplan"
	StateFile     = "terraform.tfstate"
	DataDirectory = "terraform-data"
)

var (
	// ErrFailed is what a Failure is.
	ErrFailed = errors.New("terraform failed")
	// ErrOwner is returned for a state whose resources or variables name
	// an owner other than the journal's.
	ErrOwner = errors.New("Terraform state ownership differs from the cleanup journal; refusing destroy") //nolint:staticcheck,revive // the message names Terraform
	// ErrPlan is returned for an apply without a saved plan, or whose
	// saved plan is not the one Plan wrote.
	ErrPlan = errors.New("the saved plan")
	// ErrVariablesRemoved is returned for a destroy of a state that is not
	// empty whose variables file is gone.
	ErrVariablesRemoved = errors.New("state is not empty but its variables were removed")
	// ErrNotJSON is returned for an output Terraform did not print as JSON.
	ErrNotJSON = errors.New("the output is not JSON")
	// ErrBackend is returned for a stage whose root declares no backend
	// block of the stage's backend type. Terraform ignores -backend-config
	// for a root that declares no backend, and keeps the state beside the
	// root, where Destroy never looks, so a destroy would find nothing to
	// remove.
	ErrBackend = errors.New("the root declares no backend block of type")
	// ErrUnstable is returned for a Terraform that is not a stable release.
	ErrUnstable = errors.New("the control-plane Terraform must be an official stable release")
)

// unloggedEnv are the variables Terraform's verbose logs read; those logs
// can print credentials and request bodies.
var unloggedEnv = []string{"TF_LOG", "TF_LOG_CORE", "TF_LOG_PROVIDER", "TF_LOG_PATH"}

// Terraform never starts in Go's FIPS-only mode, which an infraweave-lab
// run under --fips sets for itself: Terraform's S3 backend computes MD5 checksums
// and its provider installer verifies OpenPGP signatures with SHA-1, and
// FIPS-only mode refuses both. GOFIPS140 is dropped and the fips140
// element is removed from GODEBUG, whose other settings stay.
const (
	fipsModeEnv = "GOFIPS140"
	goDebugEnv  = "GODEBUG"
)

// withoutFIPS is the GODEBUG value setting without its fips140 elements.
func withoutFIPS(setting string) string {
	kept := make([]string, 0, strings.Count(setting, ",")+1)
	for element := range strings.SplitSeq(setting, ",") {
		name, _, _ := strings.Cut(strings.TrimSpace(element), "=")
		if name == "fips140" || strings.TrimSpace(element) == "" {
			continue
		}
		kept = append(kept, element)
	}
	return strings.Join(kept, ",")
}

// Stage is one owned Terraform stage: a committed root applied from a
// private directory that holds its provider data, variables, saved plan,
// log and, on the local backend, its state.
type Stage struct {
	// Directory is the stage's private directory, which must exist.
	Directory string
	// Root is the Terraform root the stage applies.
	Root string
	// Terraform is the executable.
	Terraform string
	// Name names the stage in messages; empty is Directory's base name.
	// Where prefixes its progress lines; empty is the base name of
	// Directory's parent.
	Name, Where string
	// Backend holds the -backend-config values of a remote backend, each
	// key=value or a file; nil is the local backend with its state in
	// Directory.
	Backend []string
	// BackendType, when set, is the type of backend block the root must
	// declare for Backend, such as s3, which Init checks against the
	// backend Terraform recorded. A local stage always checks for local.
	BackendType string
	// Runner starts Terraform; nil is command.Exec.
	Runner command.Runner
	// Progress receives the stage's lines; nil prints none.
	Progress *evidence.Progress
	// Redactor redacts failure summaries, log excerpts and plan summaries.
	Redactor *evidence.Redactor
	// Env is the environment Terraform starts from; nil is the process's.
	Env []string
	// Timeout bounds every command but an apply or a destroy; zero is
	// Timeout.
	Timeout time.Duration
	// Heartbeat is the interval between a long command's progress lines;
	// zero is command.HeartbeatInterval.
	Heartbeat time.Duration

	planSHA256 string
}

func (s *Stage) name() string {
	if s.Name != "" {
		return s.Name
	}
	return filepath.Base(s.Directory)
}

func (s *Stage) where() string {
	if s.Where != "" {
		return s.Where
	}
	return filepath.Base(filepath.Dir(s.Directory))
}

func (s *Stage) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return Timeout
}

func (s *Stage) runner() command.Runner {
	if s.Runner != nil {
		return s.Runner
	}
	return command.Exec{}
}

func (s *Stage) line(message string) {
	if s.Progress != nil {
		s.Progress.Line(s.where(), message)
	}
}

func (s *Stage) path(file string) string { return filepath.Join(s.Directory, file) }

// environment is Env without Terraform's verbose logging or Go's FIPS-only
// mode, in automation, with input refused and the stage's own provider
// directory.
func (s *Stage) environment() []string {
	base := s.Env
	if base == nil {
		base = os.Environ()
	}
	set := map[string]string{"TF_IN_AUTOMATION": "1", "TF_INPUT": "0", "TF_DATA_DIR": s.path(DataDirectory)}
	env := make([]string, 0, len(base)+len(set))
	for _, kv := range base {
		key, value, _ := strings.Cut(kv, "=")
		if _, ok := set[key]; ok || slices.Contains(unloggedEnv, key) || key == fipsModeEnv {
			continue
		}
		if key == goDebugEnv {
			value = withoutFIPS(value)
			if value == "" {
				continue
			}
			kv = key + "=" + value
		}
		env = append(env, kv)
	}
	for _, key := range []string{"TF_IN_AUTOMATION", "TF_INPUT", "TF_DATA_DIR"} {
		env = append(env, key+"="+set[key])
	}
	return env
}

// noStateFile is the line a state command writes, without an "Error:"
// prefix, when the stage's remote backend holds no state object.
const noStateFile = "No state file was found!"

// errNoState is a state command's failure for a backend without state,
// which run returns without reporting it as a failure.
var errNoState = errors.New("the backend holds no state")

// run runs Terraform in the stage's root within bound, appending its
// output to the stage's log, and returns its standard output when capture
// is set. A command that fails returns a *Failure, but a state command
// on a backend without state returns errNoState.
func (s *Stage) run(ctx context.Context, bound time.Duration, capture bool, args ...string) ([]byte, error) {
	logPath := s.path(LogFile)
	log, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600) //nolint:gosec // the stage's own log
	if err != nil {
		return nil, fmt.Errorf("terraform log: %w", err)
	}
	defer func() { _ = log.Close() }()
	start, err := log.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, fmt.Errorf("terraform log: %w", err)
	}
	var stdout bytes.Buffer
	spec := command.Spec{
		Path: s.Terraform, Args: append([]string{"-chdir=" + s.Root}, args...), Env: s.environment(),
		Stdout: log, Stderr: log, Bound: bound, Label: s.name() + " " + args[0],
		Progress: s.Progress, Where: s.where(), ActivityLog: logPath, Heartbeat: s.Heartbeat,
	}
	if capture {
		spec.Stdout = &stdout
	}
	started := time.Now()
	err = command.Run(ctx, s.runner(), spec)
	if errors.Is(err, command.ErrExit) {
		summary, excerpt := ReadFailure(logPath, start)
		if args[0] == "state" && slices.ContainsFunc(excerpt, func(l string) bool { return strings.Contains(l, noStateFile) }) {
			return nil, errNoState
		}
		f := &Failure{
			Verb: args[0], Where: s.where(), Stage: s.name(),
			Summary: s.Redactor.Scrub(summary), Excerpt: make([]string, len(excerpt)),
		}
		for i, l := range excerpt {
			f.Excerpt[i] = s.Redactor.Scrub(l)
		}
		for _, d := range readDiagnostics(logPath, start) {
			d.Text = s.Redactor.Scrub(d.Text)
			f.Errors = append(f.Errors, d)
		}
		detail := ""
		if f.Summary != "" {
			detail = ": " + f.Summary
		}
		s.line(spec.Label + " failed after " + evidence.Duration(time.Since(started)) + detail)
		if len(f.Excerpt) > 0 && s.Progress != nil {
			s.Progress.Group(s.where()+" "+spec.Label+": Terraform log excerpt", f.Excerpt)
		}
		return nil, f
	}
	if err != nil {
		return nil, fmt.Errorf("terraform %s in %s %s: %w", args[0], s.where(), s.name(), err)
	}
	return stdout.Bytes(), nil
}

// Init initializes the stage's root against its backend, refusing to
// change the root's lock file. It then reads back the backend Terraform
// recorded in the stage's data directory and refuses a root that declares
// another backend: on the local backend one whose state would not be kept
// in the stage's directory, and on a remote backend with a BackendType
// one whose backend block is of another type.
func (s *Stage) Init(ctx context.Context) error {
	args := []string{"init", "-input=false", "-no-color", "-lockfile=readonly"}
	if s.Backend == nil {
		args = append(args, "-backend-config=path="+s.path(StateFile))
	}
	for _, b := range s.Backend {
		args = append(args, "-backend-config="+b)
	}
	if _, err := s.run(ctx, s.timeout(), false, args...); err != nil {
		return err
	}
	if s.Backend == nil || s.BackendType != "" {
		return s.verifyBackend()
	}
	return nil
}

// BackendFile is the file of the stage's data directory in which
// Terraform's init records the backend it configured. Terraform writes
// it only for a root that declares a backend block, and ignores
// -backend-config for one that does not.
const BackendFile = "terraform.tfstate"

// verifyBackend fails unless Terraform recorded the stage's backend: the
// local backend with the stage's state file as its path, or a remote
// backend of BackendType.
func (s *Stage) verifyBackend() error {
	var recorded struct {
		Backend struct {
			Type   string `json:"type"`
			Config struct {
				Path string `json:"path"`
			} `json:"config"`
		} `json:"backend"`
	}
	raw, err := os.ReadFile(filepath.Join(s.path(DataDirectory), BackendFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s %s: read the backend init recorded: %w", s.where(), s.name(), err)
	}
	if err == nil {
		if err := json.Unmarshal(raw, &recorded); err != nil {
			return fmt.Errorf("%s %s: read the backend init recorded: %w", s.where(), s.name(), err)
		}
	}
	if s.Backend != nil {
		if recorded.Backend.Type != s.BackendType {
			return fmt.Errorf("%s %s: %w %q, so Terraform would not keep its state in the backend the stage configures", s.where(), s.name(), ErrBackend, s.BackendType)
		}
		return nil
	}
	if recorded.Backend.Type != "local" || recorded.Backend.Config.Path != s.path(StateFile) {
		return fmt.Errorf("%s %s: %w %q, so Terraform would not keep its state in %s", s.where(), s.name(), ErrBackend, "local", s.path(StateFile))
	}
	return nil
}

// Plan writes variables, when not nil, as the stage's private variables
// file, and writes the saved plan that Apply applies.
func (s *Stage) Plan(ctx context.Context, variables any) error {
	if variables != nil {
		if err := s.writeVariables(variables); err != nil {
			return err
		}
	}
	return s.plan(ctx, variables != nil)
}

func (s *Stage) writeVariables(variables any) error {
	if err := journal.WriteJSON(s.path(VariablesFile), variables); err != nil {
		return fmt.Errorf("terraform variables: %w", err)
	}
	return nil
}

// plan writes the saved plan, from the stage's variables file when
// withVariables is set.
func (s *Stage) plan(ctx context.Context, withVariables bool) error {
	s.planSHA256 = ""
	args := []string{"plan", "-input=false", "-no-color"}
	if withVariables {
		args = append(args, "-var-file="+s.path(VariablesFile))
	}
	if _, err := s.run(ctx, s.timeout(), false, append(args, "-out="+s.path(PlanFile))...); err != nil {
		return err
	}
	sum, err := fileSHA256(s.path(PlanFile))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPlan, err)
	}
	s.planSHA256 = sum
	return nil
}

// Apply applies the saved plan Plan wrote, and nothing else, within bound:
// it refuses when no plan was written or the plan file has changed since.
func (s *Stage) Apply(ctx context.Context, bound time.Duration) error {
	if s.planSHA256 == "" {
		return fmt.Errorf("%w: %s %s has no saved plan to apply", ErrPlan, s.where(), s.name())
	}
	if sum, err := fileSHA256(s.path(PlanFile)); err != nil || sum != s.planSHA256 {
		return fmt.Errorf("%w of %s %s changed since it was written; refusing apply", ErrPlan, s.where(), s.name())
	}
	_, err := s.run(ctx, bound, false, "apply", "-input=false", "-no-color", s.path(PlanFile))
	return err
}

// Output returns the stage's output name as JSON.
func (s *Stage) Output(ctx context.Context, name string) (json.RawMessage, error) {
	out, err := s.run(ctx, s.timeout(), true, "output", "-no-color", "-json", name)
	if err != nil {
		return nil, err
	}
	if !json.Valid(out) {
		return nil, fmt.Errorf("terraform output %s of %s %s: %w", name, s.where(), s.name(), ErrNotJSON)
	}
	return json.RawMessage(bytes.TrimSpace(out)), nil
}

// Outputs returns every output of the stage's state, sensitive ones
// included, as JSON values by name. Terraform's standard output, which
// holds the values, is captured and never reaches the log.
func (s *Stage) Outputs(ctx context.Context) (map[string]json.RawMessage, error) {
	return s.outputs(ctx, false)
}

// SensitiveMarker is the value OutputsWithoutSensitive gives an output
// Terraform marks sensitive.
const SensitiveMarker = "[sensitive]"

// OutputsWithoutSensitive returns every output of the stage's state by name,
// each output Terraform marks sensitive with SensitiveMarker as its value: for
// values that leave the machine, where no redactor can know every secret an
// output holds.
func (s *Stage) OutputsWithoutSensitive(ctx context.Context) (map[string]json.RawMessage, error) {
	return s.outputs(ctx, true)
}

func (s *Stage) outputs(ctx context.Context, hideSensitive bool) (map[string]json.RawMessage, error) {
	out, err := s.run(ctx, s.timeout(), true, "output", "-no-color", "-json")
	if err != nil {
		return nil, err
	}
	var all map[string]struct {
		Sensitive bool            `json:"sensitive"`
		Value     json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("terraform outputs of %s %s: %w", s.where(), s.name(), ErrNotJSON)
	}
	values := make(map[string]json.RawMessage, len(all))
	for name, o := range all {
		values[name] = o.Value
		if hideSensitive && o.Sensitive {
			values[name] = json.RawMessage(`"` + SensitiveMarker + `"`)
		}
	}
	return values, nil
}

// Up is what Stage.Up applies.
type Up struct {
	// Variables are the stage's variables; nil writes no variables file.
	Variables any
	// Bound bounds the apply.
	Bound time.Duration
	// Output is the output Up returns.
	Output string
	// Written runs once the variables file is written and before init, so
	// a copy of the variables can be kept before Terraform reaches a
	// cloud.
	Written func() error
	// Applying runs before the apply, so a cleanup after any partial apply
	// reads the stage back; Applied runs after it passed. Attempted runs
	// after every apply, passed or failed, so the state a failed apply
	// left can be kept. Any of them may be nil.
	Applying, Applied, Attempted func() error
}

// Up writes the stage's variables file, then initializes, plans and
// applies the stage and returns its output u.Output.
func (s *Stage) Up(ctx context.Context, u Up) (json.RawMessage, error) {
	started := time.Now()
	if u.Variables != nil {
		if err := s.writeVariables(u.Variables); err != nil {
			return nil, err
		}
	}
	if u.Written != nil {
		if err := u.Written(); err != nil {
			return nil, err
		}
	}
	s.line(s.name() + ": init and plan")
	if err := s.Init(ctx); err != nil {
		return nil, err
	}
	if err := s.plan(ctx, u.Variables != nil); err != nil {
		return nil, err
	}
	if u.Applying != nil {
		if err := u.Applying(); err != nil {
			return nil, err
		}
	}
	s.line(s.name() + ": apply (bound " + evidence.Duration(u.Bound) + ")")
	err := s.Apply(ctx, u.Bound)
	if u.Attempted != nil {
		if aerr := u.Attempted(); aerr != nil {
			err = errors.Join(err, aerr)
		}
	}
	if err != nil {
		return nil, err
	}
	if u.Applied != nil {
		if err := u.Applied(); err != nil {
			return nil, err
		}
	}
	s.line(s.name() + ": applied in " + evidence.Duration(time.Since(started)))
	return s.Output(ctx, u.Output)
}

// StateList returns the addresses in the stage's state: none on a remote
// backend that holds no state object for the stage, where Terraform fails
// with "No state file was found!".
func (s *Stage) StateList(ctx context.Context) ([]string, error) {
	out, err := s.run(ctx, s.timeout(), true, "state", "list")
	if errors.Is(err, errNoState) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

// Destroyed is what Destroy did: never-applied, empty or destroyed, and
// whether the state is empty after it.
type Destroyed struct {
	State      string `json:"state"`
	EmptyState bool   `json:"emptyState"`
}

// Destroy destroys the stage within bound once its state shows it is
// owner's: a stage on the local backend without a state file was never
// applied, and an empty state needs nothing.
func (s *Stage) Destroy(ctx context.Context, owner string, bound time.Duration) (Destroyed, error) {
	if s.Backend == nil {
		if _, err := os.Stat(s.path(StateFile)); errors.Is(err, os.ErrNotExist) {
			return Destroyed{State: "never-applied", EmptyState: true}, nil
		}
	}
	listed, err := s.StateList(ctx)
	if err != nil {
		return Destroyed{}, err
	}
	if len(listed) == 0 {
		return Destroyed{State: "empty", EmptyState: true}, nil
	}
	if err := s.VerifyStateOwner(ctx, owner); err != nil {
		return Destroyed{}, err
	}
	if _, err := os.Stat(s.path(VariablesFile)); err != nil {
		return Destroyed{}, fmt.Errorf("%s %s %w", s.where(), s.name(), ErrVariablesRemoved)
	}
	s.line(fmt.Sprintf("%s: destroy (%d resources in state)", s.name(), len(listed)))
	started := time.Now()
	if _, err := s.run(ctx, bound, false, "destroy", "-input=false", "-auto-approve", "-no-color",
		"-var-file="+s.path(VariablesFile)); err != nil {
		return Destroyed{}, err
	}
	listed, err = s.StateList(ctx)
	if err != nil {
		return Destroyed{}, err
	}
	remain := ""
	if len(listed) > 0 {
		remain = fmt.Sprintf("; %d resources remain in state", len(listed))
	}
	s.line(s.name() + ": destroyed in " + evidence.Duration(time.Since(started)) + remain)
	return Destroyed{State: "destroyed", EmptyState: len(listed) == 0}, nil
}

// stableVersion is an official stable release's version.
var stableVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// Version returns the version of the Terraform at executable, refusing
// one that is not an official stable release.
func Version(ctx context.Context, r command.Runner, executable string) (string, error) {
	if r == nil {
		r = command.Exec{}
	}
	var out bytes.Buffer
	if err := command.Run(ctx, r, command.Spec{
		Path: executable, Args: []string{"version", "-json"}, Stdout: &out, Bound: VersionTimeout,
	}); err != nil {
		return "", fmt.Errorf("terraform version: %w", err)
	}
	var v struct {
		Version string `json:"terraform_version"` //nolint:tagliatelle // Terraform's key
	}
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		return "", fmt.Errorf("terraform version: %w", err)
	}
	if !stableVersion.MatchString(v.Version) {
		return "", fmt.Errorf("%w: %q", ErrUnstable, v.Version)
	}
	return v.Version, nil
}

func fileSHA256(path string) (string, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the stage's own plan
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
