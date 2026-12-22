package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// versionSteps keep the module versions a scenario releases and read the
// members of a version that a scenario cannot state as a literal.
type versionSteps struct{ w *harness.World }

func (s *versionSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the answer's id is kept as the version "(\w+)"$`, s.keep)
	sc.Step(`^the answer's (triggeredBy|yankedBy) is the login of the (\w+) key$`, s.login)
	sc.Step(`^the answer lists the versions "([^"]*)"$`, s.lists)
	sc.Step(`^the answer lists the version "([^"]+)" as "([A-Z]+)"$`, s.listsAs)
	sc.Step(`^the versions' next cursor is kept as "(\w+)"$`, s.keepCursor)
	sc.Step(`^the problem's detail names '([^']+)'$`, s.detailNames)
	sc.Step(`^token "(\w+)" eventually reads the version "(\w+)" of "([^"]+)" as "([A-Z]+)" through ([AB])$`, s.eventually)
}

// eventually reads module's version name until its state is state; the
// archive job that moves it runs after the release answers.
func (s *versionSteps) eventually(ctx context.Context, token, name, module, state, replica string) error {
	target := "/api/v1/modules/" + module + "/version?id=" + s.w.IDs[name]
	return deps.Eventually(ctx, "version "+name+" to be "+state, func(ctx context.Context) (bool, error) {
		r, err := s.w.Do(ctx, replica, token, http.MethodGet, target, nil)
		if err != nil {
			return false, err //nolint:wrapcheck // the harness names the request
		}
		var v struct {
			State string `json:"state"`
		}
		if r.Status != http.StatusOK || json.Unmarshal(r.Body, &v) != nil || v.State != state {
			return false, fmt.Errorf("%w: version %s is not %s: %d %s", harness.ErrStep, name, state, r.Status, r.Body)
		}
		return true, nil
	})
}

// detailNames checks that the problem's detail holds want, with each
// {name} resolved, for a detail that quotes with double quotes.
func (s *versionSteps) detailNames(want string) error {
	r := s.w.Last()
	var p struct {
		Detail string `json:"detail"`
	}
	want = s.w.Resolve(want)
	if json.Unmarshal(r.Body, &p) != nil || !strings.Contains(p.Detail, want) {
		return fmt.Errorf("%w: the problem's detail does not name %q: %d %s", harness.ErrStep, want, r.Status, r.Body)
	}
	return nil
}

// versionPage is the members of a page of versions the steps read.
type versionPage struct {
	Items []struct {
		Number string `json:"number"`
		State  string `json:"state"`
	} `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

// page is the last answer as a versionPage.
func (s *versionSteps) page() (versionPage, error) {
	var p versionPage
	r := s.w.Last()
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &p) != nil {
		return versionPage{}, fmt.Errorf("%w: not a page of versions: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return p, nil
}

// lists checks the numbers of the page's versions, in order.
func (s *versionSteps) lists(want string) error {
	p, err := s.page()
	if err != nil {
		return err
	}
	got := make([]string, len(p.Items))
	for i, v := range p.Items {
		got[i] = v.Number
	}
	if w := s.w.SlugList(want); !slices.Equal(got, w) {
		return fmt.Errorf("%w: the page lists %v, want %v", harness.ErrStep, got, w)
	}
	return nil
}

// listsAs checks that the page lists number in state.
func (s *versionSteps) listsAs(number, state string) error {
	p, err := s.page()
	if err != nil {
		return err
	}
	for _, v := range p.Items {
		if v.Number == number && v.State == state {
			return nil
		}
	}
	return fmt.Errorf("%w: the page lists no %s %s: %+v", harness.ErrStep, state, number, p.Items)
}

// keepCursor keeps the page's next cursor as {name}.
func (s *versionSteps) keepCursor(name string) error {
	p, err := s.page()
	if err != nil {
		return err
	}
	if p.NextCursor == nil {
		return fmt.Errorf("%w: the page has no next cursor", harness.ErrStep)
	}
	s.w.IDs[name] = url.QueryEscape(*p.NextCursor)
	return nil
}

// member is the last answer's top-level member name as a string.
func (s *versionSteps) member(name string) (string, error) {
	r := s.w.Last()
	var body map[string]any
	if err := json.Unmarshal(r.Body, &body); err != nil {
		return "", fmt.Errorf("%w: not a version: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	v, ok := body[name].(string)
	if !ok {
		return "", fmt.Errorf("%w: %s is no string: %d %s", harness.ErrStep, name, r.Status, r.Body)
	}
	return v, nil
}

// keep keeps the answered version's ID as {name}.
func (s *versionSteps) keep(name string) error {
	id, err := s.member("id")
	if err != nil {
		return err
	}
	s.w.IDs[name] = id
	return nil
}

// login checks that member names the tenant's key, whose ID is the login
// an API key's session records.
func (s *versionSteps) login(ctx context.Context, member, tenant string) error {
	got, err := s.member(member)
	if err != nil {
		return err
	}
	t, err := s.w.Tenant(ctx, tenant)
	if err != nil {
		return err //nolint:wrapcheck // the harness names the tenant
	}
	if got != t.Key {
		return fmt.Errorf("%w: %s is %q, want the %s key %q", harness.ErrStep, member, got, tenant, t.Key)
	}
	return nil
}
