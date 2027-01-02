package integration_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
)

// listStore searches its integrations in the scope's spaces, one per
// page, failing every call with fail when it is set.
type listStore struct {
	integration.Store

	rows []integration.Integration
	fail error
}

func (s *listStore) Search(_ context.Context, acct kernel.AccountID, in search.Input, scope integration.Scope) (search.Result[integration.Integration], error) {
	if s.fail != nil {
		return search.Result[integration.Integration]{}, s.fail
	}
	var hits []integration.Integration
	for _, r := range s.rows {
		if r.Account == acct && slices.Contains(scope.Reachable, r.Space) {
			hits = append(hits, r)
		}
	}
	from := 0
	if in.After != "" {
		from = slices.IndexFunc(hits, func(r integration.Integration) bool { return r.ID.String() == in.After }) + 1
	}
	if from >= len(hits) {
		return search.Result[integration.Integration]{}, nil
	}
	n := hits[from]
	return search.Result[integration.Integration]{
		Edges: []search.Edge[integration.Integration]{{Node: n}}, End: n.ID.String(), HasNext: from+1 < len(hits),
	}, nil
}

// listSpaces is the top space with the children team, which inherits
// from it, and secret, which does not; the caller reads the spaces in
// readable.
type listSpaces struct {
	accessapi.Spaces
	accessapi.Authorizer

	top, team, secret kernel.ULID
	readable          []kernel.ULID
}

func (s listSpaces) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	switch slug {
	case "team":
		return s.team, nil
	case "secret":
		return s.secret, nil
	}
	return kernel.ULID{}, accessapi.ErrNoSpace
}

func (s listSpaces) Tree(context.Context, kernel.AccountID) ([]accessapi.SpaceNode, error) {
	return []accessapi.SpaceNode{
		{ID: s.top, Slug: "acme"},
		{ID: s.team, Slug: "team", Parent: s.top, Inherit: true},
		{ID: s.secret, Slug: "secret", Parent: s.top},
	}, nil
}

func (s listSpaces) Authorize(_ context.Context, _ kernel.Principal, _ accessapi.Action, space kernel.ULID) (bool, error) {
	return slices.Contains(s.readable, space), nil
}

func (s listSpaces) Reachable(context.Context, kernel.Principal, accessapi.Action) ([]kernel.ULID, error) {
	return s.readable, nil
}

// TestUnitVCSProviders lists GIT and SHOWCASE for an account without
// integrations; GITHUB first for its default GitHub App integration, as
// the reference answers one GitHub integration; a space the providers
// of the integrations it and the spaces it inherits from hold; and the
// account those of the spaces the caller reads.
func TestUnitVCSProviders(t *testing.T) {
	ctx := t.Context()
	p := kernel.Principal{AccountID: kernel.NewAccountID(), Source: "api", Identity: "admin"}
	top := p.AccountID.ULID
	spaces := listSpaces{top: top, team: kernel.NewULID(), secret: kernel.NewULID()}
	spaces.readable = []kernel.ULID{top, spaces.team, spaces.secret}
	store := &listStore{}
	svc := integration.New(integration.Deps{Store: store, Spaces: spaces, Authz: spaces})
	providers := func(slug string) []string {
		t.Helper()
		var got []string
		var err error
		if slug == "*" {
			got, err = svc.Providers(ctx, p)
		} else {
			got, err = svc.ProvidersInSpace(ctx, p, slug)
		}
		if err != nil {
			t.Fatalf("providers of %s: %v", slug, err)
		}
		return got
	}
	if got := providers("*"); !slices.Equal(got, []string{"GIT", "SHOWCASE"}) {
		t.Errorf("an account without integrations lists %q", got)
	}

	of := func(provider string, space kernel.ULID, def bool) integration.Integration {
		return integration.Integration{Account: p.AccountID, ID: kernel.NewULID(), Provider: provider, Space: space, IsDefault: def}
	}
	store.rows = []integration.Integration{
		of(integration.GitHubEnterprise, top, true),
		of(integration.GitLab, top, false),
		of(integration.GitLab, top, false),
		of(integration.GitHubEnterprise, spaces.team, false),
		of(integration.GitHubEnterprise, spaces.secret, false),
	}
	for slug, want := range map[string][]string{
		"*":      {"GITHUB", "GIT", "SHOWCASE", "GITHUB_ENTERPRISE", "GITLAB"},
		"":       {"GITHUB", "GIT", "SHOWCASE", "GITLAB"},
		"team":   {"GITHUB", "GIT", "SHOWCASE", "GITHUB_ENTERPRISE", "GITLAB"},
		"secret": {"GIT", "SHOWCASE", "GITHUB_ENTERPRISE"},
	} {
		if got := providers(slug); !slices.Equal(got, want) {
			t.Errorf("providers of %q = %q, want %q", slug, got, want)
		}
	}

	spaces.readable = []kernel.ULID{spaces.secret}
	svc = integration.New(integration.Deps{Store: store, Spaces: spaces, Authz: spaces})
	if got := providers("*"); !slices.Equal(got, []string{"GIT", "SHOWCASE", "GITHUB_ENTERPRISE"}) {
		t.Errorf("a reader of secret alone lists %q", got)
	}
	if got := providers("secret"); !slices.Equal(got, []string{"GIT", "SHOWCASE", "GITHUB_ENTERPRISE"}) {
		t.Errorf("a reader of secret alone lists %q in secret", got)
	}
	for _, slug := range []string{"absent", "team", ""} {
		if _, err := svc.ProvidersInSpace(ctx, p, slug); !errors.As(err, new(*integration.Missing)) {
			t.Errorf("ProvidersInSpace(%q) = %v, want a *integration.Missing", slug, err)
		}
	}
	store.fail = errors.New("search failed")
	if _, err := svc.Providers(ctx, p); !errors.Is(err, store.fail) {
		t.Errorf("Providers when the store fails = %v, want its error", err)
	}
}
