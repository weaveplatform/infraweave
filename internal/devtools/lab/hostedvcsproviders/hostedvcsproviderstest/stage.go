package hostedvcsproviderstest

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

// Stage is a fake of the cloud run's stage of a provider root: a local
// Terraform stage in Dir over Runner, the fake Commands, applying Root. It
// adds "stage apply" and "stage destroy" to Events, and destroys the state
// of Owner.
type Stage struct {
	Dir    string
	Root   string
	Owner  string
	Runner command.Runner
	Events *Events
}

var _ hostedvcsproviders.Stage = (*Stage)(nil)

func (s *Stage) stage(env map[string]string) *terraform.Stage {
	base := make([]string, 0, len(env))
	for _, k := range slices.Sorted(maps.Keys(env)) {
		base = append(base, k+"="+env[k])
	}
	return &terraform.Stage{
		Directory: s.Dir, Root: s.Root, Terraform: "terraform", Name: "repositories", Where: "the cloud run's stage",
		Runner: s.Runner, Env: base,
	}
}

// Directory is the stage's directory.
func (s *Stage) Directory() string { return s.Dir }

// Apply initializes, plans and applies the root and returns its outputs.
func (s *Stage) Apply(ctx context.Context, env map[string]string, variables map[string]any) (map[string]json.RawMessage, error) {
	s.event("stage apply")
	st := s.stage(env)
	if err := st.Init(ctx); err != nil {
		return nil, err //nolint:wrapcheck // the fake stage names Terraform's failure
	}
	if err := st.Plan(ctx, variables); err != nil {
		return nil, err //nolint:wrapcheck // the fake stage names Terraform's failure
	}
	if err := st.Apply(ctx, 0); err != nil {
		return nil, err //nolint:wrapcheck // the fake stage names Terraform's failure
	}
	return st.Outputs(ctx) //nolint:wrapcheck // the fake stage names Terraform's failure
}

// StateList lists the stage's state, none before its first apply.
func (s *Stage) StateList(ctx context.Context, env map[string]string) ([]string, error) {
	if _, err := os.Stat(filepath.Join(s.Dir, terraform.StateFile)); err != nil {
		return nil, nil //nolint:nilerr // a stage without state manages nothing
	}
	st := s.stage(env)
	if err := st.Init(ctx); err != nil {
		return nil, err //nolint:wrapcheck // the fake stage names Terraform's failure
	}
	return st.StateList(ctx) //nolint:wrapcheck // the fake stage names Terraform's failure
}

// Destroy destroys the stage of Owner.
func (s *Stage) Destroy(ctx context.Context, env map[string]string) (terraform.Destroyed, error) {
	s.event("stage destroy")
	st := s.stage(env)
	if err := st.Init(ctx); err != nil {
		return terraform.Destroyed{}, err //nolint:wrapcheck // the fake stage names Terraform's failure
	}
	return st.Destroy(ctx, s.Owner, 0) //nolint:wrapcheck // the fake stage names Terraform's failure
}

func (s *Stage) event(e string) {
	if s.Events != nil {
		s.Events.Add(e)
	}
}
