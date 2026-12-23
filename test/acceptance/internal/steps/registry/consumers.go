package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// consumerSteps read the module versions a stack uses and the stacks that
// consume a module version, each from every operation that serves it.
type consumerSteps struct{ w *harness.World }

func (s *consumerSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^token "(\w+)" reads the stack "([^"]+)" using the module versions "([^"]*)" through ([AB])$`, s.uses)
	sc.Step(`^token "(\w+)" reads the version "([\w.-]+)" of "([^"]+)" consumed by "([^"]*)" and counting (\d+) through ([AB])$`,
		s.consumed)
}

// usedVersions are the versions a served stack uses.
type usedVersions struct {
	Used []struct {
		Number string `json:"number"`
		Module struct {
			ID string `json:"id"`
		} `json:"module"`
	} `json:"moduleVersionsUsed"`
}

// check refuses versions other than want, each a module's ID and a number.
func (u usedVersions) check(what string, want []string) error {
	if u.Used == nil {
		return fmt.Errorf("%w: %s answers no moduleVersionsUsed", harness.ErrStep, what)
	}
	got := make([]string, len(u.Used))
	for i, v := range u.Used {
		got[i] = v.Module.ID + " " + v.Number
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("%w: %s uses %q, want %q", harness.ErrStep, what, got, want)
	}
	return nil
}

// uses checks the versions stack and searchStacks answer for slug.
func (s *consumerSteps) uses(ctx context.Context, token, slug, want, replica string) error {
	list := s.w.SlugList(want)
	var st usedVersions
	if err := s.read(ctx, token, http.MethodGet, "/api/v1/stacks/"+slug, nil, replica, &st); err != nil {
		return err
	}
	if err := st.check("stack "+slug, list); err != nil {
		return err
	}
	var page struct {
		Edges []struct {
			Node struct {
				ID string `json:"id"`
				usedVersions
			} `json:"node"`
		} `json:"edges"`
	}
	if err := s.read(ctx, token, http.MethodPost, "/api/v1/stacks/search", json.RawMessage(`{"first":50}`), replica, &page); err != nil {
		return err
	}
	for _, e := range page.Edges {
		if e.Node.ID == slug {
			return e.Node.check("the searched stack "+slug, list)
		}
	}
	return fmt.Errorf("%w: the search finds no stack %s", harness.ErrStep, slug)
}

// consumedVersion is what a served version says of its consumers.
type consumedVersion struct {
	ID        string `json:"id"`
	Number    string `json:"number"`
	Consumers []struct {
		ID string `json:"id"`
	} `json:"consumers"`
	Count *int `json:"consumerCount"`
}

// check refuses consumers other than want, or another count than n.
func (v consumedVersion) check(what string, want []string, n int) error {
	got := make([]string, len(v.Consumers))
	for i, c := range v.Consumers {
		got[i] = c.ID
	}
	if v.Consumers == nil || !slices.Equal(got, want) {
		return fmt.Errorf("%w: %s lists version %s consumed by %q, want %q", harness.ErrStep, what, v.Number, got, want)
	}
	if v.Count == nil || *v.Count != n {
		count := "none"
		if v.Count != nil {
			count = fmt.Sprint(*v.Count)
		}
		return fmt.Errorf("%w: %s answers version %s's consumerCount %s, want %d", harness.ErrStep, what, v.Number, count, n)
	}
	return nil
}

// consumed checks the consumers moduleVersions and moduleVersion answer
// for module's version number.
func (s *consumerSteps) consumed(ctx context.Context, token, number, module, want string, n int, replica string) error {
	list := s.w.SlugList(want)
	var page struct {
		Items []consumedVersion `json:"items"`
	}
	if err := s.read(ctx, token, http.MethodGet, "/api/v1/modules/"+module+"/versions?limit=50", nil, replica, &page); err != nil {
		return err
	}
	i := slices.IndexFunc(page.Items, func(v consumedVersion) bool { return v.Number == number })
	if i < 0 {
		return fmt.Errorf("%w: %s lists no version %s", harness.ErrStep, module, number)
	}
	if err := page.Items[i].check("moduleVersions", list, n); err != nil {
		return err
	}
	var v consumedVersion
	if err := s.read(ctx, token, http.MethodGet, "/api/v1/modules/"+module+"/version?id="+page.Items[i].ID, nil, replica, &v); err != nil {
		return err
	}
	return v.check("moduleVersion", list, n)
}

// read sends body to target and decodes its 200 answer into out.
func (s *consumerSteps) read(ctx context.Context, token, method, target string, body any, replica string, out any) error {
	r, err := s.w.Do(ctx, replica, token, method, target, body)
	if err != nil && r.Status == 0 {
		return err //nolint:wrapcheck // the harness names the request
	}
	if r.Status != http.StatusOK {
		return fmt.Errorf("%w: %s %s answered %d %s", harness.ErrStep, method, target, r.Status, r.Body)
	}
	if err := json.Unmarshal(r.Body, out); err != nil {
		return fmt.Errorf("%w: %s %s: %w: %s", harness.ErrStep, method, target, err, r.Body)
	}
	return nil
}
