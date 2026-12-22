package bootstrap

import (
	"bufio"
	"cmp"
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
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

// ApplyBound bounds an apply: landing-zone's account and subscription
// creation takes the longest.
const ApplyBound = 60 * time.Minute

// RecordFile is the record bootstrap writes to its directory.
const RecordFile = "bootstrap.json"

var (
	// ErrCI is returned when bootstrap runs in CI, which never applies a
	// one-time root.
	ErrCI = errors.New("bootstrap applies only from a maintainer's machine, never in CI")
	// ErrPreflight is returned for a preflight check that fails; the error
	// names the check.
	ErrPreflight = errors.New("preflight")
	// ErrNotConfirmed is returned when the maintainer does not type the
	// root's name.
	ErrNotConfirmed = errors.New("not confirmed; nothing applied")
	// ErrOutput is returned for a mapped output the root does not have, or
	// whose value is not a nonempty string.
	ErrOutput = errors.New("output")
	// ErrNotOperator is returned when the backend profile signs in as
	// anyone but the operator user.
	ErrNotOperator = errors.New("the backend profile is not the operator")
	// ErrNoState is returned for a prerequisite whose state is not in the
	// bucket.
	ErrNoState = errors.New("no state")
	// ErrMissing is returned by check when an environment lacks a secret or a
	// root has no state.
	ErrMissing = errors.New("secrets or states missing")
	// ErrShadowed is returned by check when an environment holds a secret
	// of a repository secret's name: GitHub gives the environment's value
	// to every job that waits on it, so the repository's never reaches
	// them.
	ErrShadowed = errors.New("environment secrets shadow repository secrets")
	// ErrStateBucket is returned for a state bucket setting that is not an
	// S3 bucket name.
	ErrStateBucket = errors.New("state bucket")
)

// Settings are bootstrap's settings, the bootstrap section of
// infraweave-lab's configuration.
type Settings struct {
	// Directory holds the stage's provider data, log, saved plan and
	// record; empty is a new private temporary directory.
	Directory string `mapstructure:"directory"`
	// Repo is the GitHub repository, owner/name, whose environments get
	// the secrets; empty is DefaultRepository.
	Repo string `mapstructure:"repo"`
	// Terraform is the Terraform executable; empty is terraform on the
	// PATH.
	Terraform string `mapstructure:"terraform"`
	// StateBucket is the state bucket every root's backend is initialized
	// with and check and preflight read; empty is the mapping's
	// state.bucket. S3 bucket names are global, so a fork's test
	// infrastructure names its own.
	StateBucket string `mapstructure:"state-bucket"`
}

// Tools are what bootstrap reaches the world through; tests substitute
// fakes.
type Tools struct {
	// Runner runs Terraform and gh.
	Runner command.Runner
	// Repository returns the repository's root directory.
	Repository func() (string, error)
	// Getenv reads the environment, for the CI refusal.
	Getenv func(string) string
	// AWS returns the state backend's Backend.
	AWS func(ctx context.Context, s State) (Backend, error)
	// GitHub returns repository's Secrets as token.
	GitHub func(token, repository string) (Secrets, error)
	// GH is the gh executable.
	GH string
}

// DefaultTools are the real tools, finding the repository with repository.
func DefaultTools(repository func() (string, error)) Tools {
	return Tools{
		Runner: command.Exec{}, Repository: repository, Getenv: os.Getenv, GH: "gh",
		AWS: func(ctx context.Context, s State) (Backend, error) { return NewAWS(ctx, s, AWSOptions{}) },
		GitHub: func(token, repository string) (Secrets, error) {
			return NewGitHub(token, repository, "")
		},
	}
}

// Record is bootstrap.json: what one bootstrap planned and applied and the
// secrets it wrote, by name alone.
type Record struct {
	Root        string            `json:"root"`
	Plan        terraform.Summary `json:"plan"`
	Applied     bool              `json:"applied"`
	Environment string            `json:"environment,omitempty"`
	Repository  bool              `json:"repository,omitempty"`
	Secrets     []string          `json:"secrets"`
	Error       string            `json:"error,omitempty"`
}

// session is one bootstrap or check.
type session struct {
	settings       Settings
	tools          Tools
	mapping        *Mapping
	repository     string
	stdin          *bufio.Reader
	stdout, stderr io.Writer
	// values are every value to redact, with what replaces it.
	values   map[string]string
	redactor *evidence.Redactor
}

func newSession(s Settings, t Tools, stdin io.Reader, stdout, stderr io.Writer) (*session, error) {
	repository, err := t.Repository()
	if err != nil {
		return nil, fmt.Errorf("repository: %w", err)
	}
	m, err := ReadMapping(filepath.Join(repository, MappingFile))
	if err != nil {
		return nil, err
	}
	if s.StateBucket != "" {
		if !bucketName.MatchString(s.StateBucket) {
			return nil, fmt.Errorf("%w: %q is not an S3 bucket name", ErrStateBucket, s.StateBucket)
		}
		m.State.Bucket = s.StateBucket
	}
	if s.Repo == "" {
		s.Repo = DefaultRepository
	}
	if s.Terraform == "" {
		s.Terraform = "terraform"
	}
	return &session{
		settings: s, tools: t, mapping: m, repository: repository, stdin: bufio.NewReader(stdin),
		stdout: stdout, stderr: stderr, values: map[string]string{}, redactor: &evidence.Redactor{},
	}, nil
}

// redact adds value, replaced by with, to what the session redacts. The
// redactor is rebuilt longest value first, so a value that holds another,
// such as an ARN holding an account ID, is replaced whole.
func (s *session) redact(value, with string) {
	if value == "" {
		return
	}
	if _, ok := s.values[value]; ok && with == "[redacted output]" {
		return
	}
	s.values[value] = with
	values := make([]string, 0, len(s.values))
	for v := range s.values {
		values = append(values, v)
	}
	slices.SortFunc(values, func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) })
	*s.redactor = evidence.Redactor{}
	for _, v := range values {
		s.redactor.Secret(v, s.values[v])
	}
}

// minimumRedacted is the shortest output value redacted when no secret
// is mapped to it; shorter ones are words a log needs, such as true.
const minimumRedacted = 6

// redactOutputs redacts every string in outputs of minimumRedacted bytes
// or more: outputs name the test infrastructure's accounts.
func (s *session) redactOutputs(outputs map[string]json.RawMessage) {
	for _, raw := range outputs {
		var v any
		if json.Unmarshal(raw, &v) != nil {
			continue
		}
		for _, str := range leaves(v) {
			if len(str) >= minimumRedacted {
				s.redact(str, "[redacted output]")
			}
		}
	}
}

// leaves returns every string in a decoded JSON value.
func leaves(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, e := range v {
			out = append(out, leaves(e)...)
		}
		return out
	case map[string]any:
		var out []string
		for _, e := range v {
			out = append(out, leaves(e)...)
		}
		return out
	}
	return nil
}

func preflight(check string, err error) error {
	return fmt.Errorf("%w: %s: %w", ErrPreflight, check, err)
}

// principal is the part of an ARN after its account, such as
// user/infraweave-lab-operator, which names no account.
func principal(arn string) string {
	parts := strings.SplitN(arn, ":", 6)
	return parts[len(parts)-1]
}

// preflight checks, in order, that the root's inputs are set, that the
// backend profile signs in as the operator, and that the state bucket and
// every prerequisite's state exist.
func (s *session) preflight(ctx context.Context, root Root, dir string) error {
	missing, err := MissingInputs(dir)
	if err != nil {
		return preflight("inputs", err)
	}
	if len(missing) > 0 {
		return preflight("inputs", fmt.Errorf("%w: %s sets no %s", ErrInputs, VariablesFile, strings.Join(missing, ", ")))
	}
	state := s.mapping.State
	backend, err := s.tools.AWS(ctx, state)
	if err != nil {
		return preflight("operator identity", err)
	}
	arn, err := backend.Caller(ctx)
	if err != nil {
		return preflight("operator identity", err)
	}
	if !strings.HasSuffix(arn, ":user/"+state.Operator) {
		return preflight("operator identity", fmt.Errorf("%w: profile %s signs in as %s, not user/%s",
			ErrNotOperator, state.Profile, principal(arn), state.Operator))
	}
	if err := backend.Bucket(ctx); err != nil {
		return preflight("state bucket", err)
	}
	for _, name := range root.Requires {
		req, err := s.mapping.Lookup(name)
		if err != nil {
			return preflight("prerequisite "+name, err)
		}
		ok, err := backend.Object(ctx, req.Key)
		if err != nil {
			return preflight("prerequisite "+name, err)
		}
		if !ok {
			return preflight("prerequisite "+name, fmt.Errorf("%w at %s; bootstrap %s first", ErrNoState, req.Key, name))
		}
	}
	return nil
}

// environment signs in to GitHub and checks that the root's environment
// exists, the last checks of preflight.
func (s *session) environment(ctx context.Context, root Root) (Secrets, error) {
	secrets, err := s.github(ctx)
	if err != nil {
		return nil, preflight("GitHub sign-in", err)
	}
	if err := secrets.Environment(ctx, root.Environment); err != nil {
		return nil, preflight("GitHub environment "+root.Environment, err)
	}
	return secrets, nil
}

// github signs in with the maintainer's gh login.
func (s *session) github(ctx context.Context) (Secrets, error) {
	token, err := Token(ctx, s.tools.Runner, s.tools.GH)
	if err != nil {
		return nil, err
	}
	s.redact(token, "[redacted token]")
	return s.tools.GitHub(token, s.settings.Repo)
}

// directory returns the stage's directory, private to its owner.
func (s *session) directory() (string, error) {
	if s.settings.Directory == "" {
		dir, err := os.MkdirTemp("", "infraweave-lab-bootstrap-")
		if err != nil {
			return "", fmt.Errorf("directory: %w", err)
		}
		return dir, nil
	}
	if err := os.MkdirAll(s.settings.Directory, 0o700); err != nil {
		return "", fmt.Errorf("directory: %w", err)
	}
	if err := os.Chmod(s.settings.Directory, 0o700); err != nil {
		return "", fmt.Errorf("directory: %w", err)
	}
	return s.settings.Directory, nil
}

// bootstrap runs preflight for the root named name, prints its plan, and
// applies it once the maintainer types the root's name, then writes the
// root's secrets from its outputs.
func (s *session) bootstrap(ctx context.Context, name string) (err error) {
	getenv := s.tools.Getenv
	if getenv("CI") != "" || getenv("GITHUB_ACTIONS") != "" {
		return ErrCI
	}
	root, err := s.mapping.Lookup(name)
	if err != nil {
		return err
	}
	rootDir := filepath.Join(s.repository, RootsDirectory, root.Name)
	if err := s.preflight(ctx, root, rootDir); err != nil {
		return err
	}
	var secrets Secrets
	switch {
	case root.Environment != "":
		if secrets, err = s.environment(ctx, root); err != nil {
			return err
		}
	case root.Repository:
		if secrets, err = s.github(ctx); err != nil {
			return preflight("GitHub sign-in", err)
		}
	}
	dir, err := s.directory()
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(s.stderr, "bootstrap %s in %s\n", root.Name, dir)
	stage := &terraform.Stage{
		Directory: dir, Root: rootDir, Terraform: s.settings.Terraform, Name: root.Name, Where: "bootstrap",
		Backend: []string{"bucket=" + s.mapping.State.Bucket}, Runner: s.tools.Runner, Progress: evidence.NewProgress(s.stderr, s.redactor), Redactor: s.redactor,
	}
	record := Record{Root: root.Name, Environment: root.Environment, Repository: root.Repository, Secrets: []string{}}
	defer func() {
		_ = os.Remove(filepath.Join(dir, terraform.PlanFile))
		err = errors.Join(err, s.scrubLog(filepath.Join(dir, terraform.LogFile)), s.writeRecord(filepath.Join(dir, RecordFile), record, err))
	}()
	if err := stage.Init(ctx); err != nil {
		return fmt.Errorf("init: %w", err)
	}
	// The outputs already in state are redacted before anything prints.
	outputs, err := stage.Outputs(ctx)
	if err != nil {
		return fmt.Errorf("outputs: %w", err)
	}
	s.redactOutputs(outputs)
	if err := stage.Plan(ctx, nil); err != nil {
		return fmt.Errorf("plan: %w", err)
	}
	if record.Plan, err = stage.PlanSummary(ctx); err != nil {
		return fmt.Errorf("plan summary: %w", err)
	}
	_, _ = io.WriteString(s.stdout, record.Plan.String())
	if record.Plan.Add+record.Plan.Change+record.Plan.Destroy+len(record.Plan.Outputs) == 0 {
		_, _ = fmt.Fprintln(s.stdout, "No changes; nothing to apply.")
	} else {
		if err := s.confirm(root.Name); err != nil {
			return err
		}
		if err := stage.Apply(ctx, ApplyBound); err != nil {
			return fmt.Errorf("apply: %w", err)
		}
		record.Applied = true
		if outputs, err = stage.Outputs(ctx); err != nil {
			return fmt.Errorf("outputs: %w", err)
		}
		s.redactOutputs(outputs)
	}
	if secrets == nil {
		return nil
	}
	return s.writeSecrets(ctx, root, outputs, secrets, &record)
}

// confirm prompts for the root's name and refuses anything else, and the
// end of the input.
func (s *session) confirm(name string) error {
	_, _ = fmt.Fprintf(s.stderr, "Type %s to apply this plan: ", name)
	line, err := s.stdin.ReadString('\n')
	if err != nil {
		return fmt.Errorf("%w: the input ended", ErrNotConfirmed)
	}
	if strings.TrimSpace(line) != name {
		return fmt.Errorf("%w: typed something other than %s", ErrNotConfirmed, name)
	}
	return nil
}

// writeSecrets writes each secret of root from outputs. Every value is
// resolved and redacted before the first is written, so a mapping error
// writes nothing.
func (s *session) writeSecrets(ctx context.Context, root Root, outputs map[string]json.RawMessage, secrets Secrets, record *Record) error {
	names := root.SecretNames()
	values := make([]string, len(names))
	for i, name := range names {
		v, err := outputValue(outputs, root.Secrets[name])
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		s.redact(v, "[redacted "+name+"]")
		values[i] = v
	}
	where := root.Environment
	put := func(name, value string) error { return secrets.Put(ctx, root.Environment, name, value) }
	if root.Repository {
		where = "the repository"
		put = func(name, value string) error { return secrets.PutRepository(ctx, name, value) }
	}
	for i, name := range names {
		if err := put(name, values[i]); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		record.Secrets = append(record.Secrets, name)
	}
	_, _ = fmt.Fprintf(s.stdout, "Wrote %d secrets to %s: %s\n", len(names), where, strings.Join(names, ", "))
	return nil
}

// outputValue resolves path, an output's name and then keys into its
// object, to a nonempty string. Errors name the path, never a value.
func outputValue(outputs map[string]json.RawMessage, path string) (string, error) {
	parts := strings.Split(path, ".")
	raw, ok := outputs[parts[0]]
	if !ok {
		return "", fmt.Errorf("%w %s: the root has no such output", ErrOutput, parts[0])
	}
	for i, key := range parts[1:] {
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) != nil {
			return "", fmt.Errorf("%w %s: not an object", ErrOutput, strings.Join(parts[:i+1], "."))
		}
		if raw, ok = object[key]; !ok {
			return "", fmt.Errorf("%w %s: no key %s", ErrOutput, strings.Join(parts[:i+1], "."), key)
		}
	}
	var v string
	if json.Unmarshal(raw, &v) != nil || v == "" {
		return "", fmt.Errorf("%w %s: not a nonempty string", ErrOutput, path)
	}
	return v, nil
}

// scrubLog rewrites the stage's log redacted: an apply prints its
// outputs' values.
func (s *session) scrubLog(path string) error {
	raw, err := os.ReadFile(path) //nolint:gosec // the stage's own log
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("scrub log: %w", err)
	}
	if err := evidence.WritePrivate(path, []byte(s.redactor.Scrub(string(raw)))); err != nil {
		return fmt.Errorf("scrub log: %w", err)
	}
	return nil
}

// writeRecord writes the record, redacted, with the error that ended the
// bootstrap.
func (s *session) writeRecord(path string, record Record, failure error) error {
	if failure != nil {
		record.Error = failure.Error()
	}
	text, err := s.redactor.RedactJSON(record)
	if err != nil {
		return fmt.Errorf("record: %w", err)
	}
	if err := evidence.WritePrivate(path, []byte(s.redactor.Scrub(text)+"\n")); err != nil {
		return fmt.Errorf("record: %w", err)
	}
	return nil
}

// check prints the repository secrets the mapping expects that the
// repository lacks, then, per environment, the secrets the mapping
// expects that the environment lacks and those it holds under a
// repository secret's name, then, per root, whether its state is in the
// state bucket, for the root named name or, when name is empty, every
// root and the repository. A named environment root's check skips the
// repository's secrets but still reports its environment's shadows; a
// named repository root's checks the repository for its own. It returns
// ErrMissing when a secret or a state is missing and ErrShadowed when an
// environment shadows a repository secret. It reads the bucket as the
// state profile, so it needs that profile even for a root whose
// environment has no secrets to write.
func (s *session) check(ctx context.Context, name string) error {
	order, roots := s.mapping.Environments()
	checked := s.mapping.Roots
	shared := s.mapping.RepositorySecrets()
	expectedShared := shared
	if name != "" {
		root, err := s.mapping.Lookup(name)
		if err != nil {
			return err
		}
		checked = []Root{root}
		order, roots, expectedShared = nil, map[string][]Root{}, nil
		switch {
		case root.Environment != "":
			order, roots = []string{root.Environment}, map[string][]Root{root.Environment: {root}}
		case root.Repository:
			expectedShared = root.Expected()
		}
	}
	repository := len(expectedShared) > 0
	missingTotal, shadowedTotal := 0, 0
	var secrets Secrets
	if len(order) > 0 || repository {
		var err error
		if secrets, err = s.github(ctx); err != nil {
			return err
		}
	}
	if repository {
		have, err := secrets.RepositoryNames(ctx)
		if err != nil {
			return fmt.Errorf("check the repository: %w", err)
		}
		expected := slices.Sorted(slices.Values(expectedShared))
		missing := absent(expected, have)
		missingTotal += len(missing)
		s.report("repository", expected, missing)
	}
	for _, env := range order {
		var expected []string
		for _, r := range roots[env] {
			expected = append(expected, r.Expected()...)
		}
		slices.Sort(expected)
		var have []string
		err := secrets.Environment(ctx, env)
		if err == nil {
			have, err = secrets.Names(ctx, env)
		}
		switch {
		case errors.Is(err, ErrNoEnvironment):
			_, _ = fmt.Fprintf(s.stdout, "%s: no such environment; missing %s\n", env, strings.Join(expected, ", "))
			missingTotal += len(expected)
			continue
		case err != nil:
			return fmt.Errorf("check %s: %w", env, err)
		}
		missing := absent(expected, have)
		missingTotal += len(missing)
		s.report(env, expected, missing)
		var shadowed []string
		for _, n := range slices.Sorted(slices.Values(have)) {
			if slices.Contains(shared, n) {
				shadowed = append(shadowed, n)
			}
		}
		if len(shadowed) > 0 {
			shadowedTotal += len(shadowed)
			_, _ = fmt.Fprintf(s.stdout, "%s: shadows the repository secrets %s; delete the environment's copies\n", env, strings.Join(shadowed, ", "))
		}
	}
	state := s.mapping.State
	backend, err := s.tools.AWS(ctx, state)
	if err != nil {
		return fmt.Errorf("check state: profile %s: %w", state.Profile, err)
	}
	for _, r := range checked {
		ok, err := backend.Object(ctx, r.Key)
		if err != nil {
			return fmt.Errorf("check state of %s: profile %s: %w", r.Name, state.Profile, err)
		}
		if ok {
			_, _ = fmt.Fprintf(s.stdout, "%s: applied\n", r.Name)
			continue
		}
		_, _ = fmt.Fprintf(s.stdout, "%s: not applied (no state at %s)\n", r.Name, r.Key)
		missingTotal++
	}
	var errs []error
	if missingTotal > 0 {
		errs = append(errs, fmt.Errorf("%w: %d", ErrMissing, missingTotal))
	}
	if shadowedTotal > 0 {
		errs = append(errs, fmt.Errorf("%w: %d", ErrShadowed, shadowedTotal))
	}
	return errors.Join(errs...)
}

// absent returns each name of expected that have lacks, in expected's
// order.
func absent(expected, have []string) []string {
	var missing []string
	for _, n := range expected {
		if !slices.Contains(have, n) {
			missing = append(missing, n)
		}
	}
	return missing
}

// report prints scope's line of check: every expected secret present, or
// the missing ones.
func (s *session) report(scope string, expected, missing []string) {
	if len(missing) == 0 {
		_, _ = fmt.Fprintf(s.stdout, "%s: all %d secrets present\n", scope, len(expected))
		return
	}
	_, _ = fmt.Fprintf(s.stdout, "%s: missing %s\n", scope, strings.Join(missing, ", "))
}
