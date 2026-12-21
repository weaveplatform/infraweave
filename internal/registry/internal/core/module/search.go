package module

import (
	"context"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// Fields are the fields a module search filters and orders on, the
// twenty the console's module list offers. folder is the paths of the
// module's folder:<path> labels, each under the path that leads to it;
// commit is the short form of the tracked branch's head; role is the
// highest of SPACE_ADMIN, SPACE_WRITE and SPACE_READ the caller holds on
// the module's space; synced is true and tag is "" for every module, as
// the list answers them; starred is the caller's own star, which no
// module carries yet. A search that names no order reads by slug.
var Fields = []search.Field{
	{Name: "administrative", Type: search.Boolean, Orderable: true},
	{Name: "branch", Type: search.String, Orderable: true},
	{Name: "commit", Type: search.String},
	{Name: "createdAt", Type: search.Ordering, Orderable: true},
	{Name: "enabled", Type: search.Boolean, Orderable: true},
	{Name: "folder", Type: search.Hierarchy},
	{Name: "integration", Type: search.String},
	{Name: "label", Type: search.String},
	{Name: "moduleProvider", Type: search.String, Orderable: true},
	{Name: "name", Type: search.String, Orderable: true},
	{Name: "projectRoot", Type: search.String, Orderable: true},
	{Name: "provider", Type: search.Enum, Values: providers()},
	{Name: "repository", Type: search.String, Orderable: true},
	{Name: "role", Type: search.String},
	{Name: "slug", Type: search.String, Orderable: true},
	{Name: "space", Type: search.Hierarchy, Orderable: true},
	{Name: "starred", Type: search.Boolean, Orderable: true},
	{Name: "synced", Type: search.Boolean},
	{Name: "tag", Type: search.String, Orderable: true},
	{Name: "workerPool", Type: search.String, Orderable: true},
}

// providers are the VCS providers a module's source names, the values of
// the reference's VCSProvider.
func providers() []string {
	return []string{
		"AZURE_DEVOPS", "BITBUCKET_CLOUD", "BITBUCKET_DATACENTER", "BLOB", "GIT", "GITHUB",
		"GITHUB_ENTERPRISE", "GITLAB", "INFRAWEAVE", "ORIGIN", "SHOWCASE",
	}
}

// Search reads a page of the modules of p's account in the spaces it may
// read that in keeps.
func (s *Service) Search(ctx context.Context, p kernel.Principal, in search.Input) (search.Result[port.Module], error) {
	scope, err := s.scope(ctx, p)
	if err != nil {
		return search.Result[port.Module]{}, err
	}
	return s.store.Search(ctx, p.AccountID, in, scope) //nolint:wrapcheck // the store names the read
}

// Suggest lists the values the modules of p's account in the spaces it
// may read hold, so no value or count names a module p cannot read.
func (s *Service) Suggest(ctx context.Context, p kernel.Principal, in search.SuggestionsInput) (search.Suggestions, error) {
	scope, err := s.scope(ctx, p)
	if err != nil {
		return search.Suggestions{}, err
	}
	return s.store.Suggest(ctx, p.AccountID, in, scope) //nolint:wrapcheck // as above
}

// scope is the modules p may search, with the spaces its role reads.
func (s *Service) scope(ctx context.Context, p kernel.Principal) (port.Scope, error) {
	var out port.Scope
	for _, r := range []struct {
		action accessapi.Action
		into   *[]kernel.ULID
	}{
		{accessapi.ActionSpaceRead, &out.Reachable},
		{accessapi.ActionSpaceAdmin, &out.Admin},
		{accessapi.ActionSpaceWrite, &out.Write},
	} {
		reach, err := s.authz.Reachable(ctx, p, r.action)
		if err != nil {
			return port.Scope{}, err //nolint:wrapcheck // the snapshot's read names itself
		}
		*r.into = reach
	}
	tree, err := s.spaces.Tree(ctx, p.AccountID)
	if err != nil {
		return port.Scope{}, err //nolint:wrapcheck // the access domain names the read
	}
	out.Spaces = tree
	return out, nil
}
