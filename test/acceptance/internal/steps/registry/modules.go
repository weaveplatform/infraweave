package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// accountAdmin is the tenant whose account the accountAdmin key belongs
// to, which owns every module its token creates.
const accountAdmin = "accountAdmin"

// moduleSteps create modules from a scenario's repositories and read the
// module view's members that a scenario cannot state as a literal.
type moduleSteps struct{ w *harness.World }

func (s *moduleSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^token "([^"]+)" creates a module from the Git repository "([^"]+)" in the space "([^"]+)" through (A|B)$`,
		s.create)
	sc.Step(`^the answer's ulid is a ULID other than its id, kept as "(\w+)"$`, s.ulid)
	sc.Step(`^the answer's moduleSource is the registry address of the module "([^"]+)" for the provider "([^"]+)"$`,
		s.source)
	sc.Step(`^the answer's ownerSubdomain is the account's slug$`, s.owner)
}

// create creates the module that tracks the branch main of the
// repository name, which the scenario served, in space.
func (s *moduleSteps) create(ctx context.Context, token, name, space, replica string) error {
	body := fmt.Sprintf(
		`{"provider":"GIT","repository":%q,"repositoryURL":"{%s.url}","updateInput":{"branch":"main","space":%q}}`,
		name, name, space)
	if err := s.w.SendAs(ctx, `token "`+token+`"`, http.MethodPost, "/api/v1/modules", body, replica); err != nil {
		return err //nolint:wrapcheck // the harness names the request
	}
	if r := s.w.Last(); r.Status != http.StatusCreated {
		return fmt.Errorf("%w: the module create answered %d: %s", harness.ErrStep, r.Status, r.Body)
	}
	return nil
}

// moduleView is the module members the steps read.
type moduleView struct {
	ID     string `json:"id"`
	ULID   string `json:"ulid"`
	Source string `json:"moduleSource"`
	Owner  string `json:"ownerSubdomain"`
}

// view is the last answer as a moduleView.
func (s *moduleSteps) view() (moduleView, error) {
	var m moduleView
	r := s.w.Last()
	if err := json.Unmarshal(r.Body, &m); err != nil {
		return moduleView{}, fmt.Errorf("%w: not a module: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return m, nil
}

// ulid checks that the module's ulid is a ULID, not its ID, and keeps it
// as name.
func (s *moduleSteps) ulid(name string) error {
	m, err := s.view()
	if err != nil {
		return err
	}
	if _, err := kernel.ParseULID(m.ULID); err != nil || m.ULID == m.ID {
		return fmt.Errorf("%w: ulid %q is no ULID other than the id %q", harness.ErrStep, m.ULID, m.ID)
	}
	s.w.IDs[name] = m.ULID
	return nil
}

// source checks the module's source address: the installation's host,
// the owning account's slug, then the module's name and provider.
func (s *moduleSteps) source(ctx context.Context, name, provider string) error {
	m, err := s.view()
	if err != nil {
		return err
	}
	u, err := url.Parse(s.w.Origin())
	if err != nil {
		return fmt.Errorf("%w: the installation's origin: %w", harness.ErrStep, err)
	}
	t, err := s.w.Tenant(ctx, accountAdmin)
	if err != nil {
		return err //nolint:wrapcheck // the harness names the tenant
	}
	if want := u.Host + "/" + t.Slug + "/" + name + "/" + provider; m.Source != want {
		return fmt.Errorf("%w: moduleSource is %q, want %q", harness.ErrStep, m.Source, want)
	}
	return nil
}

// owner checks that the module names the account that owns it.
func (s *moduleSteps) owner(ctx context.Context) error {
	m, err := s.view()
	if err != nil {
		return err
	}
	t, err := s.w.Tenant(ctx, accountAdmin)
	if err != nil {
		return err //nolint:wrapcheck // the harness names the tenant
	}
	if m.Owner != t.Slug {
		return fmt.Errorf("%w: ownerSubdomain is %q, want %q", harness.ErrStep, m.Owner, t.Slug)
	}
	return nil
}
