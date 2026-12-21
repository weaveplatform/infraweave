package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// attachmentSteps read what the module view lists as attached to a
// module.
type attachmentSteps struct{ w *harness.World }

func (s *attachmentSteps) register(sc *godog.ScenarioContext) {
	sc.Step(
		`^the module "([^"]+)" read through (A|B) with token "(\w+)" eventually attaches the contexts "([^"]*)"$`,
		s.contexts)
	sc.Step(
		`^the module "([^"]+)" read through (A|B) with token "(\w+)" eventually attaches the policies "([^"]*)"$`,
		s.policies)
	sc.Step(`^the answer's attached context "([^"]+)" has the priority (-?\d+)$`, s.priority)
	sc.Step(`^the answer's sample holds "([^"]+)" with isModule (true|false)$`, s.sample)
}

// sample checks the last answer, an autoattachment preview, for an entry
// id whose isModule is module.
func (s *attachmentSteps) sample(id, module string) error {
	var v struct {
		Sample []struct {
			ID       string `json:"id"`
			IsModule bool   `json:"isModule"`
		} `json:"sample"`
	}
	r := s.w.Last()
	if err := json.Unmarshal(r.Body, &v); err != nil || r.Status != http.StatusOK {
		return fmt.Errorf("%w: not a preview: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	for _, e := range v.Sample {
		if e.ID == id {
			if e.IsModule != (module == "true") {
				return fmt.Errorf("%w: %s has isModule %t, want %s", harness.ErrStep, id, e.IsModule, module)
			}
			return nil
		}
	}
	return fmt.Errorf("%w: the sample holds no %s: %s", harness.ErrStep, id, r.Body)
}

// attached is the module view's attachment lists.
type attached struct {
	Contexts []struct {
		ContextID      string `json:"contextId"`
		Priority       int32  `json:"priority"`
		IsAutoattached bool   `json:"isAutoattached"`
	} `json:"attachedContexts"`
	Policies []struct {
		PolicyID       string `json:"policyId"`
		IsAutoattached bool   `json:"isAutoattached"`
	} `json:"attachedPolicies"`
}

// contexts waits until the module slug, read through replica with the
// token tok, lists the contexts want names, comma-separated, in order,
// each one attached automatically prefixed auto:.
func (s *attachmentSteps) contexts(ctx context.Context, slug, replica, tok, want string) error {
	return s.eventually(ctx, slug, replica, tok, "contexts", want, func(v attached) []string {
		got := make([]string, 0, len(v.Contexts))
		for _, a := range v.Contexts {
			got = append(got, label(a.ContextID, a.IsAutoattached))
		}
		return got
	})
}

// policies waits until the module slug lists the policies want names by
// ID, as contexts waits for its contexts.
func (s *attachmentSteps) policies(ctx context.Context, slug, replica, tok, want string) error {
	return s.eventually(ctx, slug, replica, tok, "policies", s.w.Resolve(want), func(v attached) []string {
		got := make([]string, 0, len(v.Policies))
		for _, a := range v.Policies {
			got = append(got, label(a.PolicyID, a.IsAutoattached))
		}
		return got
	})
}

func label(id string, auto bool) string {
	if auto {
		return "auto:" + id
	}
	return id
}

func (s *attachmentSteps) eventually(ctx context.Context, slug, replica, tok, what, want string, list func(attached) []string) error {
	w := []string{}
	if want != "" {
		w = strings.Split(want, ", ")
	}
	var got []string
	err := deps.Eventually(ctx, "module "+slug+" to attach the "+what+" "+want,
		func(ctx context.Context) (bool, error) {
			r, err := s.w.Do(ctx, replica, tok, http.MethodGet, "/api/v1/modules/"+slug, nil)
			if err != nil {
				return false, err //nolint:wrapcheck // the harness names the request
			}
			var v attached
			if err := json.Unmarshal(r.Body, &v); err != nil || r.Status != http.StatusOK {
				return false, fmt.Errorf("%w: not a module: %d %s", harness.ErrStep, r.Status, r.Body)
			}
			got = list(v)
			return reflect.DeepEqual(got, w), nil
		})
	if err != nil {
		return fmt.Errorf("%w (last %v)", err, got)
	}
	return nil
}

// priority checks the last answer, a module view, for the priority of the
// context slug's attachment.
func (s *attachmentSteps) priority(slug string, want int32) error {
	var v attached
	r := s.w.Last()
	if err := json.Unmarshal(r.Body, &v); err != nil || r.Status != http.StatusOK {
		return fmt.Errorf("%w: not a module: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	for _, a := range v.Contexts {
		if a.ContextID == slug {
			if a.Priority != want {
				return fmt.Errorf("%w: context %s has the priority %d, want %d", harness.ErrStep, slug,
					a.Priority, want)
			}
			return nil
		}
	}
	return fmt.Errorf("%w: the module attaches no context %s: %s", harness.ErrStep, slug, r.Body)
}
