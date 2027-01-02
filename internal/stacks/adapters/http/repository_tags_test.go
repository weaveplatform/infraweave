package stackshttp

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
)

type tagReader struct {
	tags  map[kernel.ULID][]string
	err   error
	calls int
}

func (r *tagReader) RepositoryTags(_ context.Context, _ kernel.AccountID, _ []stacksapi.Settings) (map[kernel.ULID][]string, error) {
	r.calls++
	return r.tags, r.err
}

// TestUnitStackViewsReadTheirTagsOnce checks that a page of stacks reads its
// tags in one call, that a stack with none answers an empty list, and that a
// failed read is no empty list.
func TestUnitStackViewsReadTheirTagsOnce(t *testing.T) {
	t.Parallel()
	server := New(stack.New(stack.Deps{Store: requestViewStore{}}), nil, requestViewAuth{}, requestViewSpaces{}, nil)
	account := kernel.NewAccountID()
	stack := func(slug string) stack.Stack {
		return stack.Stack{Settings: stacksapi.Settings{
			Stack: stacksapi.Stack{ID: kernel.NewULID(), Slug: slug, Space: account.ULID}, Provider: "GITLAB", VendorConfig: []byte(`{}`),
		}}
	}
	one, two := stack("one"), stack("two")
	reader := &tagReader{tags: map[kernel.ULID][]string{one.ID: {"b", "a"}}}
	server.BindRepositoryTags(reader)
	views, err := server.views(t.Context(), kernel.Principal{AccountID: account}, one, two)
	if err != nil || reader.calls != 1 {
		t.Fatalf("views = %v after %d reads", err, reader.calls)
	}
	if !slices.Equal(views[0].RepositoryTags, []string{"b", "a"}) || views[1].RepositoryTags == nil || len(views[1].RepositoryTags) != 0 {
		t.Errorf("repositoryTags = %v and %v", views[0].RepositoryTags, views[1].RepositoryTags)
	}
	reader.err = errors.New("tags unavailable")
	if _, err := server.views(t.Context(), kernel.Principal{AccountID: account}, one); !errors.Is(err, reader.err) {
		t.Errorf("a failed read = %v", err)
	}
}
