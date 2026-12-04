package vcsplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
)

// ErrProvider names a provider whose Terraform root is unavailable.
var ErrProvider = errors.New("unknown VCS provider")

// ErrRepositories names an invalid repository stage or its outputs.
var ErrRepositories = errors.New("VCS repositories")

// Repositories are the provider outputs consumed by the source contract
// and the feature scenarios. Some providers also return credentials.
type Repositories struct {
	Namespace  string
	Repository string
	Other      string
	Host       string
	User       string
	Token      string
}

func (Repositories) String() string { return "[VCS repository outputs]" }

func (Repositories) Format(s fmt.State, _ rune) { _, _ = s.Write([]byte("[VCS repository outputs]")) }

// RepositorySettings are the tools and provider environment of the
// repository stage. The environment includes the provider's seed credentials.
type RepositorySettings struct {
	Repository string
	Terraform  string
	Runner     command.Runner
	Env        []string
	Redactor   *evidence.Redactor
	resume     bool
}

// RepositoryStage applies a provider root with a run-specific state file.
type RepositoryStage struct {
	stage terraform.Stage
	owner string
}

// NewRepositoryStage binds one existing run to its provider root. The
// resulting stage can also verify and destroy an interrupted run.
func NewRepositoryStage(name string, r platform.Run, settings RepositorySettings) (*RepositoryStage, error) {
	p, ok := providers[name]
	if !ok {
		return nil, fmt.Errorf("%w %q", ErrProvider, name)
	}
	if settings.resume && name == "bitbucket-dc" {
		// The running instance already holds its licence. Repository cleanup
		// uses the administrator credentials from this run's private inputs.
		p.required = nil
	}
	if err := journal.CheckOwner(r.Owner); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRepositories, err)
	}
	if settings.Terraform == "" {
		settings.Terraform = "terraform"
	}
	redactor := settings.Redactor
	if redactor == nil {
		redactor = &evidence.Redactor{}
	}
	env, err := p.environment(name, settings.Env, r.Suite.Optional, redactor)
	if err != nil {
		return nil, err
	}
	return &RepositoryStage{
		stage: terraform.Stage{
			Directory: filepath.Join(r.Directory, "repositories"),
			Root:      filepath.Join(settings.Repository, "test", "terraform", "vcs", p.root),
			Terraform: settings.Terraform, Runner: settings.Runner, Env: env,
			Name: "repositories", Where: name, Progress: r.Progress, Redactor: redactor,
		},
		owner: r.Owner,
	}, nil
}

// Up applies the root and reads its outputs without publishing their
// values. A fresh directory prevents adopting an earlier run's state.
func (s *RepositoryStage) Up(ctx context.Context, started time.Time) (Repositories, error) {
	if err := os.Mkdir(s.stage.Directory, 0o700); err != nil {
		return Repositories{}, fmt.Errorf("%w: create a fresh state directory: %w", ErrRepositories, err)
	}
	suffix := fmt.Sprintf("%d-%s", started.Unix(), strings.TrimPrefix(s.owner, "iw-lab-"))
	if _, err := s.stage.Up(ctx, terraform.Up{
		Variables: map[string]string{"owner": s.owner, "suffix": suffix},
		Bound:     terraform.Timeout,
		Output:    "namespace",
	}); err != nil {
		return Repositories{}, fmt.Errorf("%w: %w", ErrRepositories, err)
	}
	raw, err := s.stage.Outputs(ctx)
	if err != nil {
		return Repositories{}, fmt.Errorf("%w: %w", ErrRepositories, err)
	}
	return readRepositories(raw)
}

func readRepositories(raw map[string]json.RawMessage) (Repositories, error) {
	var r Repositories
	for _, output := range []struct {
		name string
		dst  *string
	}{
		{"namespace", &r.Namespace},
		{"repository", &r.Repository},
		{"other", &r.Other},
		{"host", &r.Host},
		{"user", &r.User},
		{"token", &r.Token},
	} {
		if value, ok := raw[output.name]; ok && json.Unmarshal(value, output.dst) != nil {
			return Repositories{}, fmt.Errorf("%w: output %s is not a string", ErrRepositories, output.name)
		}
	}
	if r.Namespace == "" || r.Repository == "" || r.Other == "" || r.Repository == r.Other {
		return Repositories{}, fmt.Errorf("%w: expected a namespace and two distinct repositories", ErrRepositories)
	}
	return r, nil
}

// Down destroys the stage after verifying its owner and then reads its
// Terraform state back. Providers perform the remote absence readback.
func (s *RepositoryStage) Down(ctx context.Context) error {
	destroyed, err := s.stage.Destroy(ctx, s.owner, terraform.Timeout)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRepositories, err)
	}
	if !destroyed.EmptyState {
		return fmt.Errorf("%w: Terraform state is still populated", ErrRepositories)
	}
	return nil
}

var runSuffix = regexp.MustCompile(`^[0-9]+-[0-9a-f]{32}$`)

func (s *RepositoryStage) repositoryNames() ([2]string, bool, error) {
	file := filepath.Join(s.stage.Directory, terraform.VariablesFile)
	var vars map[string]string
	if err := journal.ReadJSON(file, &vars); errors.Is(err, os.ErrNotExist) {
		return [2]string{}, false, nil
	} else if err != nil {
		return [2]string{}, false, fmt.Errorf("read VCS repository names: %w", err)
	}
	suffix := vars["suffix"]
	if vars["owner"] != s.owner || !runSuffix.MatchString(suffix) || !strings.HasSuffix(suffix, strings.TrimPrefix(s.owner, "iw-lab-")) {
		return [2]string{}, false, fmt.Errorf("%w: repository names do not match the run's owner", ErrRepositories)
	}
	name := "infraweave-lab-" + suffix
	return [2]string{name, name + "-other"}, true, nil
}
