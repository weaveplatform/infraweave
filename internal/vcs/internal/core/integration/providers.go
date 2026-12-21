package integration

import (
	"context"
	"slices"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
)

// Showcase is the managed provider of the onboarding showcase, which a
// source names without an integration, as it names raw Git.
const Showcase = "SHOWCASE"

// providersPage is how many integrations one read of Providers takes.
const providersPage = 100

// Providers are the VCS providers a source in p's account may name, over
// the spaces p can read.
func (s *Service) Providers(ctx context.Context, p kernel.Principal) ([]string, error) {
	scope, err := s.scope(ctx, p, nil)
	if err != nil {
		return nil, err
	}
	return s.providersIn(ctx, p, scope)
}

// ProvidersInSpace are the VCS providers a source in p's space slug may
// name: those of the integrations held in it or in a space it inherits
// from, among the spaces p can read. A space p cannot read is a
// *Missing.
func (s *Service) ProvidersInSpace(ctx context.Context, p kernel.Principal, slug string) ([]string, error) {
	space, err := s.readable(ctx, p, slug)
	if err != nil {
		return nil, err
	}
	tree, err := s.spaces.Tree(ctx, p.AccountID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	scope, err := s.scope(ctx, p, tree)
	if err != nil {
		return nil, err
	}
	// A new slice, so the authorizer's answer is never written over.
	var in []kernel.ULID
	for _, id := range Reach(tree, space) {
		if slices.Contains(scope.Reachable, id) {
			in = append(in, id)
		}
	}
	scope.Reachable = in
	return s.providersIn(ctx, p, scope)
}

// providersIn names the providers of the integrations in scope's spaces:
// GITHUB for the account's default GitHub App integration, which a source
// names by that alias, then GIT and SHOWCASE, which need no integration,
// then each other provider once, by name.
func (s *Service) providersIn(ctx context.Context, p kernel.Principal, scope Scope) ([]string, error) {
	github := false
	var others []string
	first := int32(providersPage)
	for in := (search.Input{First: &first}); ; {
		res, err := s.store.Search(ctx, p.AccountID, in, scope)
		if err != nil {
			return nil, err //nolint:wrapcheck // the store names the read
		}
		for _, e := range res.Edges {
			switch n := e.Node; {
			case n.Provider == GitHubEnterprise && n.IsDefault:
				github = true
			case !slices.Contains(others, n.Provider):
				others = append(others, n.Provider)
			}
		}
		// A page that ends where the last one did would read it again.
		if !res.HasNext || res.End == "" || res.End == in.After {
			break
		}
		in.After = res.End
	}
	slices.Sort(others)
	out := make([]string, 0, len(others)+3)
	if github {
		out = append(out, GitHub)
	}
	return append(append(out, Git, Showcase), others...), nil
}
