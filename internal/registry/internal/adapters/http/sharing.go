package http

import (
	"context"
	"errors"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/sharing"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// WithSharing is s answering the module sharing operations, and each
// module's moduleShares, through sh.
func (s Server) WithSharing(sh *sharing.Service) Server { s.sharing = sh; return s }

// ModuleShare replaces the whole set of spaces and accounts the module is
// shared to, and answers the shares.
func (s Server) ModuleShare(ctx context.Context, req api.ModuleShareRequestObject) (api.ModuleShareResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, shares, err := s.sharing.Share(ctx, p, req.ModuleId, sharing.Input{
		Spaces: req.Body.Spaces, Accounts: req.Body.Accounts,
	})
	if err != nil {
		return nil, moduleError(err)
	}
	out, err := s.sharesView(ctx, m, shares)
	if err != nil {
		return nil, err
	}
	return api.ModuleShare200JSONResponse{Body: out}, nil
}

// sharesView is each of m's shares as the API answers it.
func (s Server) sharesView(ctx context.Context, m port.Module, shares []port.ModuleShare) ([]api.ModuleShare, error) {
	out := make([]api.ModuleShare, 0, len(shares))
	if len(shares) == 0 {
		return out, nil
	}
	tree, err := s.spaces.Tree(ctx, m.Account)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	owner, err := s.accounts.Slug(ctx, m.Account)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	shared, err := s.sharedModule(ctx, m)
	if err != nil {
		return nil, err
	}
	for _, sh := range shares {
		v, err := s.shareView(ctx, tree, owner, shared, m, sh)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// shareView is sh, a share of m, which the account owner owns and whose
// spaces tree holds, as the API answers it to its owner and its
// consumers alike: of the source account its subdomain, of the source
// space its id, name and parentSpace, and of the module the members of
// shared.
//
// ref: decision 0014 § "Sharing"
func (s Server) shareView(
	ctx context.Context,
	tree []accessapi.SpaceNode,
	owner string,
	shared api.ModuleShareModule,
	m port.Module,
	sh port.ModuleShare,
) (api.ModuleShare, error) {
	v := api.ModuleShare{
		Id:     sh.ID.String(),
		From:   api.ModuleShareScope{Account: api.ModuleShareAccount{Subdomain: owner}, Space: spaceProjection(tree, m.Space)},
		To:     api.ModuleShareScope{Account: api.ModuleShareAccount{Subdomain: owner}},
		Module: shared,
	}
	if !sh.TargetSpace.IsZero() {
		v.To.Space = spaceProjection(tree, sh.TargetSpace)
		return v, nil
	}
	target, err := s.accounts.Slug(ctx, sh.TargetAccount)
	if err != nil {
		return api.ModuleShare{}, err //nolint:wrapcheck // the access domain names the read
	}
	v.To.Account.Subdomain = target
	return v, nil
}

// spaceProjection is the space id of tree as a share names it: its slug,
// its name and its parent's slug; nil for a space tree lacks.
func spaceProjection(tree []accessapi.SpaceNode, id kernel.ULID) *api.ModuleShareSpace {
	slugs := make(map[kernel.ULID]string, len(tree))
	for _, n := range tree {
		slugs[n.ID] = n.Slug
	}
	for _, n := range tree {
		if n.ID != id {
			continue
		}
		out := &api.ModuleShareSpace{Id: n.Slug, Name: n.Name}
		if !n.Parent.IsZero() {
			parent := slugs[n.Parent]
			out.ParentSpace = &parent
		}
		return out
	}
	return nil
}

// sharedModule is m as a share names it: its ID, name, description and
// labels, and its current and latest versions.
func (s Server) sharedModule(ctx context.Context, m port.Module) (api.ModuleShareModule, error) {
	out := api.ModuleShareModule{Id: m.Slug, Name: m.Name, Description: m.Description, Labels: orEmpty(m.Labels)}
	if s.versions == nil {
		return out, nil
	}
	for _, read := range []struct {
		into *(*api.SharedVersion)
		read func(context.Context, kernel.AccountID, kernel.ULID) (version.Version, error)
	}{
		{&out.Current, s.versions.Current},
		{&out.Latest, s.versions.Latest},
	} {
		got, err := read.read(ctx, m.Account, m.ID)
		if errors.Is(err, version.ErrNotFound) {
			continue
		} else if err != nil {
			return api.ModuleShareModule{}, err //nolint:wrapcheck // the store names the read
		}
		v := sharedVersion(got)
		*read.into = &v
	}
	return out, nil
}

// sharedVersion is v as a share names it.
func sharedVersion(v version.Version) api.SharedVersion {
	out := api.SharedVersion{
		Id: v.ID.String(), Number: v.Number.String(), State: api.VersionState(v.State),
		Metadata: metadataView(v.Metadata), Notes: v.Notes, Yanked: v.YankedAt != nil, YankNote: v.YankNote,
	}
	if v.YankedAt != nil && v.YankedBy != "" {
		by := v.YankedBy
		out.YankedBy = &by
	}
	return out
}

// moduleShares fills v's moduleShares with m's shares, which its owner
// reads; none while no sharing service is bound.
func (s Server) moduleShares(ctx context.Context, m port.Module, v *api.Module) error {
	if s.sharing == nil {
		return nil
	}
	shares, err := s.sharing.ModuleShares(ctx, m)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	v.ModuleShares, err = s.sharesView(ctx, m, shares)
	return err
}

// sharedAccounts are the subdomains of the accounts m is shared to, in
// the order of its shares: the account side of the set moduleShare
// replaces.
func (s Server) sharedAccounts(ctx context.Context, m port.Module) ([]string, error) {
	out := []string{}
	if s.sharing == nil {
		return out, nil
	}
	shares, err := s.sharing.ModuleShares(ctx, m)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	for _, sh := range shares {
		if sh.TargetAccount.IsZero() {
			continue
		}
		slug, err := s.accounts.Slug(ctx, sh.TargetAccount)
		if err != nil {
			return nil, err //nolint:wrapcheck // the access domain names the read
		}
		out = append(out, slug)
	}
	return out, nil
}

// consumerView is m as a module search answers it to a consumer of a
// share: the members a consumer reads, its owner's subdomain and its
// space's ID among them, each version as a share names it, and every
// other member empty. The provider and workflow tool are m's own, the
// members whose empty value the schema's enums do not admit.
//
// ref: decision 0014 § "Sharing"; DV-150; capture C355
func (s Server) consumerView(ctx context.Context, m port.Module) (api.Module, error) {
	shared, err := s.sharedModule(ctx, m)
	if err != nil {
		return api.Module{}, err
	}
	owner, err := s.accounts.Slug(ctx, m.Account)
	if err != nil {
		return api.Module{}, err //nolint:wrapcheck // the access domain names the read
	}
	slugs, err := s.spaces.Slugs(ctx, m.Account)
	if err != nil {
		return api.Module{}, err //nolint:wrapcheck // as above
	}
	space := slugs[m.Space]
	return api.Module{
		Id: shared.Id, Name: shared.Name, Description: shared.Description, Labels: shared.Labels,
		TerraformProvider: m.TerraformProvider, OwnerSubdomain: owner,
		Space: space, SpaceDetails: api.SpaceRef{Id: space},
		Provider: api.VCSProvider(m.Provider), WorkflowTool: api.TerraformWorkflowTool(m.WorkflowTool),
		Current: consumerVersion(shared.Current), Latest: consumerVersion(shared.Latest),
		AttachedAzureIntegrations: []api.StackAzureIntegrationAttachment{},
		AttachedContexts:          []api.StackContextAttachment{},
		AttachedPolicies:          []api.StackPolicyAttachment{},
		Config:                    []api.ConfigElement{},
		ModuleShares:              []api.ModuleShare{},
		PullRequests:              []api.PullRequest{},
		RepositoryTags:            []string{},
		RuntimeConfig:             []api.ConfigElementWithSource{},
		SharedAccounts:            []string{},
	}, nil
}

// consumerVersion is v as a module's version answers it, with every
// member a share does not name empty; nil for no version.
func consumerVersion(v *api.SharedVersion) *api.Version {
	if v == nil {
		return nil
	}
	return &api.Version{
		Id: v.Id, Number: v.Number, State: v.State, Metadata: v.Metadata, Notes: v.Notes,
		Yanked: v.Yanked, YankNote: v.YankNote, YankedBy: v.YankedBy,
		Consumers: []api.StackRef{}, Runs: []api.RunRef{},
	}
}
