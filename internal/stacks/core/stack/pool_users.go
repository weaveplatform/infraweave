package stack

import (
	"context"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// UserFields are what a search of a pool's users filters and orders by,
// named as the reference's used-by search names them: whether the user is
// a module, which a stack never is; any of its labels; its name; its slug;
// and its space, its place in the tree. A search that names no order reads
// by slug.
var UserFields = []search.Field{
	{Name: "isModule", Type: search.Boolean, Orderable: true},
	{Name: "label", Type: search.String},
	{Name: "name", Type: search.String, Orderable: true},
	{Name: "slug", Type: search.String, Orderable: true},
	{Name: "space", Type: search.Hierarchy, Orderable: true},
}

// Users names a pool whose users a search reads: a private pool's ID, or
// nil for the public pool, which a stack naming no private pool selects.
// Modules are the modules in the caller's reach that name the private
// pool, which the search lists beside its stacks.
type Users struct {
	Pool    *kernel.ULID
	Modules []stacksapi.ModuleUser
}

// UserStore reads the stacks that select pools. Each method joins the
// transaction its context carries and reads only acct's stacks in the
// reachable spaces.
type UserStore interface {
	// SearchUsers reads a page of u's stacks that in keeps, by
	// UserFields; an input they cannot answer is a *search.Invalid.
	SearchUsers(ctx context.Context, acct kernel.AccountID, u Users, in search.Input, scope Scope) (search.Result[stacksapi.User], error)
	// SuggestUsers lists the values u's stacks that in keeps hold.
	SuggestUsers(ctx context.Context, acct kernel.AccountID, u Users, in search.SuggestionsInput, scope Scope) (search.Suggestions, error)
	// PoolUsers lists the stacks of each private pool of pools, by slug.
	PoolUsers(ctx context.Context, acct kernel.AccountID, pools, reachable []kernel.ULID) (map[kernel.ULID][]workersapi.PoolUser, error)
	// CountPublicUsers counts the stacks that name no private pool.
	CountPublicUsers(ctx context.Context, acct kernel.AccountID, reachable []kernel.ULID) (int, error)
}

// SearchPoolUsers reads a page of the stacks and modules of p's account
// in the spaces it may read that select u's pool.
func (s *Service) SearchPoolUsers(ctx context.Context, p kernel.Principal, u Users, in search.Input) (search.Result[stacksapi.User], error) {
	scope, err := s.scope(ctx, p)
	if err != nil {
		return search.Result[stacksapi.User]{}, err
	}
	if u, err = s.withModules(ctx, p, u, scope); err != nil {
		return search.Result[stacksapi.User]{}, err
	}
	return s.users.SearchUsers(ctx, p.AccountID, u, in, scope) //nolint:wrapcheck // as the store's
}

// SuggestPoolUsers lists the values those stacks and modules hold under
// in's predicates, and counts them.
func (s *Service) SuggestPoolUsers(ctx context.Context, p kernel.Principal, u Users, in search.SuggestionsInput) (search.Suggestions, error) {
	scope, err := s.scope(ctx, p)
	if err != nil {
		return search.Suggestions{}, err
	}
	if u, err = s.withModules(ctx, p, u, scope); err != nil {
		return search.Suggestions{}, err
	}
	return s.users.SuggestUsers(ctx, p.AccountID, u, in, scope) //nolint:wrapcheck // as the store's
}

// withModules is u with the modules in scope that name its private pool.
func (s *Service) withModules(ctx context.Context, p kernel.Principal, u Users, scope Scope) (Users, error) {
	if u.Pool == nil {
		return u, nil
	}
	modules, err := s.modulesOf(ctx, p.AccountID, []kernel.ULID{*u.Pool}, scope.Reachable)
	u.Modules = modules[*u.Pool]
	return u, err
}

// PoolUsers lists the stacks of p's account in the spaces it may read
// that select each of pools, as workersapi.Users says.
func (s *Service) PoolUsers(ctx context.Context, p kernel.Principal, pools []kernel.ULID) (map[kernel.ULID][]workersapi.PoolUser, error) {
	if len(pools) == 0 {
		return map[kernel.ULID][]workersapi.PoolUser{}, nil
	}
	reach, err := s.authz.Reachable(ctx, p, accessapi.ActionSpaceRead)
	if err != nil {
		return nil, err //nolint:wrapcheck // the snapshot's read names itself
	}
	out, err := s.users.PoolUsers(ctx, p.AccountID, pools, reach)
	if err != nil {
		return nil, err //nolint:wrapcheck // as the store's
	}
	modules, err := s.modulesOf(ctx, p.AccountID, pools, reach)
	if err != nil {
		return nil, err
	}
	for pool, ms := range modules {
		for _, m := range ms {
			out[pool] = append(out[pool], workersapi.PoolUser{Slug: m.Slug, Name: m.Name, Space: m.Space, IsModule: true})
		}
	}
	return out, nil
}

// PublicUsers counts the stacks of p's account in the spaces it may read
// that select the public pool, as workersapi.Users says.
func (s *Service) PublicUsers(ctx context.Context, p kernel.Principal) (int, error) {
	reach, err := s.authz.Reachable(ctx, p, accessapi.ActionSpaceRead)
	if err != nil {
		return 0, err //nolint:wrapcheck // the snapshot's read names itself
	}
	return s.users.CountPublicUsers(ctx, p.AccountID, reach) //nolint:wrapcheck // as the store's
}

var _ workersapi.Users = (*Service)(nil)
