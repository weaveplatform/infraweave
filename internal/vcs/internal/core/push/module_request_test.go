package push

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
)

// attachedPolicies answers whether a module has a push policy.
type attachedPolicies struct {
	policyapi.Selection
	attached bool
	err      error
}

func (a attachedPolicies) HasPolicies(_ context.Context, r policyapi.SelectionRequest) (bool, error) {
	if r.Type != policyapi.Push || r.Target.Kind != policyapi.ModuleTarget {
		return false, errors.New("the module's push policies were not asked for")
	}
	return a.attached, a.err
}

// newRequestWorld is an evaluation of a pull request opened from feature
// into a module's tracked branch.
func newRequestWorld(t *testing.T) *moduleWorld {
	t.Helper()
	w := newModuleWorld(t)
	w.s.d.PolicySelection = attachedPolicies{}
	w.events = []Prepared{{Event: vcsapi.Event{
		Type: "pull_request", Action: "opened", Branch: "feature", Head: w.push,
		Repository:  vcsapi.Repository{Namespace: "acme", Name: "infra"},
		PullRequest: &vcsapi.PullRequest{Number: 7, HeadBranch: "feature", BaseBranch: "main", State: "open"},
	}}}
	return w
}

// TestUnitModuleBranchCreation checks that a push creating a branch
// proposes to a module whatever files it changes, and that one updating a
// branch, one creating the tracked branch and a stack's keep the default.
//
// ref: Spacelift as observed, 2026-12-19: "Creating the branch ref itself started one too"
func TestUnitModuleBranchCreation(t *testing.T) {
	zero := strings.Repeat("0", 40)
	for name, tc := range map[string]struct {
		before, branch string
		want           registryapi.PushOutcome
	}{
		"a created branch":           {zero, "second", registryapi.PushPropose},
		"an updated branch":          {strings.Repeat("2", 40), "second", registryapi.PushIgnore},
		"the created tracked branch": {zero, "main", registryapi.PushIgnore},
	} {
		w := newModuleWorld(t)
		w.events[0].Files, w.events[0].Event.Before, w.events[0].Event.Branch = nil, tc.before, tc.branch
		if err := w.s.Evaluated(t.Context(), w.job); err != nil || len(w.modules.pushed) != 1 || w.modules.pushed[0].Outcome != tc.want {
			t.Errorf("%s: Evaluated = %v, handed %+v; want %s", name, err, w.modules.pushed, tc.want)
		}
	}
	created := vcsapi.Event{Type: "push", Branch: "second", Before: zero, Head: strings.Repeat("1", 40)}
	if d := Default(created, Project{Branch: "main"}, nil); d.Outcome != NoAction {
		t.Errorf("a stack's default for a created branch that changes nothing = %+v, want none", d)
	}
}

// TestUnitModulePullRequest checks that a pull request opened into the
// module's tracked branch asks for the tests of its head when nothing
// tested it, and that every other request event asks for none.
//
// ref: Spacelift as observed, 2026-12-23
func TestUnitModulePullRequest(t *testing.T) {
	for name, tc := range map[string]struct {
		setup  func(w *moduleWorld)
		handed bool
	}{
		"opened":                      {func(*moduleWorld) {}, true},
		"updated":                     {func(w *moduleWorld) { w.events[0].Event.Action = "synchronize" }, false},
		"closed":                      {func(w *moduleWorld) { w.events[0].Event.Action = "closed" }, false},
		"into another branch":         {func(w *moduleWorld) { w.events[0].Event.PullRequest.BaseBranch = "next" }, false},
		"from a fork":                 {func(w *moduleWorld) { w.events[0].Event.PullRequest.Fork = true }, false},
		"without a head":              {func(w *moduleWorld) { w.events[0].Event.Head = "" }, false},
		"a comment":                   {func(w *moduleWorld) { w.events[0].Event.Type = "comment" }, false},
		"a module with a push policy": {func(w *moduleWorld) { w.s.d.PolicySelection = attachedPolicies{attached: true} }, false},
		"a push policy the account has no right to": {func(w *moduleWorld) {
			w.s.d.PolicySelection = attachedPolicies{attached: true}
			w.s.d.PolicyAllowed = func(context.Context, kernel.AccountID) (bool, error) { return false, nil }
		}, true},
	} {
		w := newRequestWorld(t)
		tc.setup(w)
		if err := w.s.Evaluated(t.Context(), w.job); err != nil || w.complete != 1 {
			t.Errorf("%s: Evaluated = %v, completed %d times", name, err, w.complete)
		}
		want := []registryapi.Push{{
			Account: w.input.Account, Module: w.input.Module, Branch: "feature", Commit: w.push, Outcome: registryapi.PushPropose, Untested: true,
		}}
		if !tc.handed {
			want = nil
			w.modules.pushed = slices.DeleteFunc(w.modules.pushed, func(p registryapi.Push) bool { return p.Outcome == registryapi.PushIgnore })
		}
		if len(w.modules.pushed) != len(want) || tc.handed && w.modules.pushed[0] != want[0] {
			t.Errorf("%s: handed %+v, want %+v", name, w.modules.pushed, want)
		}
	}
}

// TestUnitModulePullRequestFailures checks that a request whose policies
// cannot be read keeps its job.
func TestUnitModulePullRequestFailures(t *testing.T) {
	cause := errors.New("boundary unavailable")
	for name, tc := range map[string]struct {
		setup func(w *moduleWorld)
		want  error
	}{
		"no selection":              {func(w *moduleWorld) { w.s.d.PolicySelection = nil }, kernel.ErrUnavailable},
		"the selection is unread":   {func(w *moduleWorld) { w.s.d.PolicySelection = attachedPolicies{err: cause} }, cause},
		"the tests are not started": {func(w *moduleWorld) { w.modules.pushErr = cause }, cause},
		"the entitlement is unread": {func(w *moduleWorld) {
			w.s.d.PolicyAllowed = func(context.Context, kernel.AccountID) (bool, error) { return false, cause }
		}, cause},
	} {
		w := newRequestWorld(t)
		tc.setup(w)
		if err := w.s.Evaluated(t.Context(), w.job); !errors.Is(err, tc.want) || w.complete != 0 {
			t.Errorf("%s: Evaluated = %v, completed %d times; want %v and the job kept", name, err, w.complete, tc.want)
		}
	}
}
