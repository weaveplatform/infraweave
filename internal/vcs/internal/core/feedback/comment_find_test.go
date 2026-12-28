package feedback

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

type moduleSource struct {
	registryapi.Modules
	src registryapi.ModuleSource
	err error
}

func (m *moduleSource) Source(context.Context, kernel.AccountID, kernel.ULID) (registryapi.ModuleSource, error) {
	return m.src, m.err
}

func (f *commentFacts) OpenPullRequests(_ context.Context, _ kernel.AccountID, filter PullRequestFilter) ([]kernel.ULID, error) {
	f.filters = append(f.filters, filter)
	if f.afterRead != nil {
		f.afterRead()
	}
	return []kernel.ULID{f.requests[0].ID}, f.readErr
}

func TestUnitPullRequestsAreLookedForWhereTheOwnersSourceIs(t *testing.T) {
	s, f, _ := commentTargetWorld(t)
	modules := &moduleSource{src: registryapi.ModuleSource{Provider: f.stack.Provider, Namespace: "acme", Repository: "vpc"}}
	s.comments.Modules = modules
	number, acct := int64(7), kernel.NewAccountID()
	find := func(module bool) ([]kernel.ULID, error) {
		return s.Find(t.Context(), acct, vcsapi.PullRequestMatch{Owner: f.stack.ID, Module: module, ID: &number, Commit: "abc", Branch: "main"})
	}
	for _, tc := range []struct {
		module bool
		want   PullRequestFilter
	}{
		{false, PullRequestFilter{Integration: f.binding, Namespace: f.stack.Namespace, Repository: f.stack.Repository, Number: "7", Head: "abc", Base: "main"}},
		{true, PullRequestFilter{Integration: f.binding, Namespace: "acme", Repository: "vpc", Number: "7", Head: "abc", Base: "main"}},
	} {
		if got, err := find(tc.module); err != nil || !slices.Equal(got, []kernel.ULID{f.requests[0].ID}) || f.filters[len(f.filters)-1] != tc.want {
			t.Errorf("found %v, %v by %+v; want %+v", got, err, f.filters, tc.want)
		}
	}
	failure := errors.New("a read failed")
	for name, tc := range map[string]struct {
		module bool
		change func()
		undo   func()
		want   error
	}{
		"a stack that is gone":         {false, func() { f.stackError = stacksapi.ErrNotFound }, func() { f.stackError = nil }, nil},
		"a stack that can't be read":   {false, func() { f.stackError = failure }, func() { f.stackError = nil }, failure},
		"a detached stack":             {false, func() { f.stack.VCSDetached = true }, func() { f.stack.VCSDetached = false }, nil},
		"a module that is gone":        {true, func() { modules.err = registryapi.ErrNotFound }, func() { modules.err = nil }, nil},
		"a module that can't be read":  {true, func() { modules.err = failure }, func() { modules.err = nil }, failure},
		"plain Git":                    {true, func() { modules.src.Provider = "GIT" }, func() { modules.src.Provider = f.stack.Provider }, nil},
		"an integration read failure":  {false, func() { f.bindingError = failure }, func() { f.bindingError = nil }, failure},
		"a pull request read failure":  {false, func() { f.readErr = failure }, func() { f.readErr = nil }, failure},
		"a stack moved while it looks": {false, func() { f.afterRead = func() { f.stack.Version++ } }, func() { f.afterRead = nil }, kernel.ErrUnavailable},
	} {
		tc.change()
		if got, err := find(tc.module); len(got) != 0 || (tc.want == nil) != (err == nil) || !errors.Is(err, tc.want) {
			t.Errorf("%s finds %v, %v", name, got, err)
		}
		tc.undo()
	}
	f.binding = kernel.ULID{}
	if got, err := find(true); err != nil || len(got) != 0 {
		t.Errorf("without an integration: %v, %v", got, err)
	}
	if got, err := New(nil, nil).Find(t.Context(), acct, vcsapi.PullRequestMatch{ID: &number}); err != nil || got != nil {
		t.Errorf("without comments: %v, %v", got, err)
	}
}

func TestUnitANotificationCommentFitsItsProvider(t *testing.T) {
	const key = "notification:one"
	limit := port.CommentPresentation{MaxBytes: 200}
	marker, _ := port.CommentMarker(key)
	if got, err := fitComment("short\n", key, false, limit); err != nil || got != "short\n\n"+marker {
		t.Errorf("a short one is %q, %v", got, err)
	}
	if got, err := fitComment("own\n\n"+marker, key, false, limit); err != nil || got != "own\n\n"+marker {
		t.Errorf("one with its marker is %q, %v", got, err)
	}
	long := strings.Repeat("ü", 200)
	if _, err := fitComment(long, key, false, limit); !errors.Is(err, vcsapi.ErrCommentTooLong) {
		t.Errorf("a long one: %v", err)
	}
	got, err := fitComment(long, key, true, limit)
	if err != nil || len(got) > 200 || len(got) < 199 || !strings.HasSuffix(got, commentCut+"\n\n"+marker) || !strings.HasPrefix(got, "üü") || strings.Contains(got, "\ufffd") {
		t.Errorf("a cut one is %d bytes %q, %v", len(got), got, err)
	}
	if _, err := fitComment(long, key, true, port.CommentPresentation{MaxBytes: 20}); !errors.Is(err, errCommentBudget) {
		t.Errorf("no room at all: %v", err)
	}
	if _, err := fitComment("\xff", key, true, limit); !errors.Is(err, vcsapi.ErrCommentInput) {
		t.Errorf("no text: %v", err)
	}
}
