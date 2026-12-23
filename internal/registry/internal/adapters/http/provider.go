package http

import (
	"context"
	"errors"
	"fmt"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/page"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/provider"
)

// WithProviders is s serving the account's Terraform providers through
// providers.
func (s Server) WithProviders(providers *provider.Service) Server {
	s.providers = providers
	return s
}

// providersList names the provider list's cursors.
const providersList = "terraform-providers"

// TerraformProviders lists the account's providers in the spaces the
// caller reads, by type.
func (s Server) TerraformProviders(ctx context.Context, req api.TerraformProvidersRequestObject) (api.TerraformProvidersResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	after := ""
	if req.Params.Cursor != nil {
		c, err := page.Decode[string](providersList, *req.Params.Cursor)
		if err != nil {
			return nil, err //nolint:wrapcheck // a problem, answered as it is
		}
		after = c.Key
	}
	all, err := s.providers.List(ctx, p.AccountID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store marks an unreachable database
	}
	readable, err := s.authz.Reachable(ctx, p, accessapi.ActionSpaceRead)
	if err != nil {
		return nil, err //nolint:wrapcheck // the snapshot's read names itself
	}
	limit := int(kernel.PageLimit(req.Params.Limit))
	body := api.TerraformProviderPage{Items: []api.TerraformProvider{}}
	for _, tp := range all {
		if tp.Type <= after || !slices.Contains(readable, tp.Space) {
			continue
		}
		if len(body.Items) == limit {
			last := body.Items[limit-1].Id
			next, err := page.Encode(providersList, kernel.Cursor[string]{Key: last, ID: last})
			if err != nil {
				return nil, err //nolint:wrapcheck // encoding a string cannot fail
			}
			body.NextCursor = &next
			break
		}
		v, err := s.providerView(ctx, p, tp)
		if err != nil {
			return nil, err
		}
		body.Items = append(body.Items, v)
	}
	return api.TerraformProviders200JSONResponse{Body: body}, nil
}

// TerraformProviderCreate creates a provider in the space its input
// names.
func (s Server) TerraformProviderCreate(ctx context.Context, req api.TerraformProviderCreateRequestObject) (api.TerraformProviderCreateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var labels []string
	if req.Body.Labels != nil {
		labels = *req.Body.Labels
	}
	tp, err := s.providers.Create(ctx, p, req.Body.Type, provider.Input{
		Space: req.Body.Space, Description: req.Body.Description, Labels: labels,
	})
	if err != nil {
		return nil, providerError(err)
	}
	v, err := s.providerView(ctx, p, tp)
	if err != nil {
		return nil, err
	}
	return api.TerraformProviderCreate201JSONResponse{Body: v}, nil
}

// TerraformProvider reads one provider. The route has answered 404 for
// a provider the caller cannot read.
func (s Server) TerraformProvider(ctx context.Context, req api.TerraformProviderRequestObject) (api.TerraformProviderResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	tp, err := s.providers.Get(ctx, p.AccountID, req.TerraformProviderId)
	if err != nil {
		return nil, providerError(err)
	}
	v, err := s.providerView(ctx, p, tp)
	if err != nil {
		return nil, err
	}
	return api.TerraformProvider200JSONResponse{
		Body: v, Headers: api.TerraformProvider200ResponseHeaders{ETag: new(strict.ETag(tp.Version))},
	}, nil
}

// TerraformProviderDelete deletes a provider and answers it with deleted
// true.
func (s Server) TerraformProviderDelete(ctx context.Context, req api.TerraformProviderDeleteRequestObject) (api.TerraformProviderDeleteResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	tp, err := s.providers.Delete(ctx, p.AccountID, req.TerraformProviderId, strict.IfMatch(req.Params.IfMatch))
	if err != nil {
		return nil, providerError(err)
	}
	v, err := s.providerView(ctx, p, tp)
	if err != nil {
		return nil, err
	}
	v.Deleted = true
	return api.TerraformProviderDelete200JSONResponse{Body: v}, nil
}

// TerraformProviderSetVisibility makes a provider public or private.
func (s Server) TerraformProviderSetVisibility(ctx context.Context, req api.TerraformProviderSetVisibilityRequestObject) (api.TerraformProviderSetVisibilityResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	tp, err := s.providers.SetVisibility(ctx, p.AccountID, req.TerraformProviderId, req.Body.Public)
	if err != nil {
		return nil, providerError(err)
	}
	v, err := s.providerView(ctx, p, tp)
	if err != nil {
		return nil, err
	}
	return api.TerraformProviderSetVisibility200JSONResponse{Body: v}, nil
}

// TerraformProviderUpdate replaces a provider's description and labels
// and moves it to the space its body names.
func (s Server) TerraformProviderUpdate(ctx context.Context, req api.TerraformProviderUpdateRequestObject) (api.TerraformProviderUpdateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	tp, err := s.providers.Update(ctx, p, req.TerraformProviderId, strict.IfMatch(req.Params.IfMatch), providerInput(*req.Body))
	if err != nil {
		return nil, providerError(err)
	}
	v, err := s.providerView(ctx, p, tp)
	if err != nil {
		return nil, err
	}
	return api.TerraformProviderUpdate200JSONResponse{
		Body: v, Headers: api.TerraformProviderUpdate200ResponseHeaders{ETag: new(strict.ETag(tp.Version))},
	}, nil
}

// TerraformProviderPatch changes what its merge patch names and keeps
// the rest, writing the result as TerraformProviderUpdate writes its
// body.
func (s Server) TerraformProviderPatch(ctx context.Context, req api.TerraformProviderPatchRequestObject) (api.TerraformProviderPatchResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var patch map[string]any
	if req.Body != nil {
		patch = *req.Body
	}
	read := func() (api.TerraformProviderUpdateRequest, int64, error) {
		tp, err := s.providers.Get(ctx, p.AccountID, req.TerraformProviderId)
		if err != nil {
			return api.TerraformProviderUpdateRequest{}, 0, err //nolint:wrapcheck // answered by providerError
		}
		slugs, err := s.spaces.Slugs(ctx, p.AccountID)
		return api.TerraformProviderUpdateRequest{
			Space: slugs[tp.Space], Description: tp.Description, Labels: new(slices.Clone(tp.Labels)),
		}, tp.Version, err //nolint:wrapcheck // the access domain names the read
	}
	write := func(in api.TerraformProviderUpdateRequest, expect kernel.Expect) (port.Provider, error) {
		return s.providers.Update(ctx, p, req.TerraformProviderId, expect, providerInput(in)) //nolint:wrapcheck // as above
	}
	tp, err := strict.Apply(strict.IfMatch(req.Params.IfMatch), patch, read, write)
	if err != nil {
		return nil, providerError(err)
	}
	v, err := s.providerView(ctx, p, tp)
	if err != nil {
		return nil, err
	}
	return api.TerraformProviderPatch200JSONResponse{
		Body: v, Headers: api.TerraformProviderPatch200ResponseHeaders{ETag: new(strict.ETag(tp.Version))},
	}, nil
}

// providerInput is a provider update's body as the service takes it.
func providerInput(in api.TerraformProviderUpdateRequest) provider.Input {
	var labels []string
	if in.Labels != nil {
		labels = *in.Labels
	}
	return provider.Input{Space: in.Space, Description: in.Description, Labels: labels}
}

// providerActions are the actions a provider's allowedActions may name:
// the four the reference lists for an account admin. The other actions
// on a provider's subject, creating a provider and every version write
// but creating a version, are left out although the caller may hold them.
var providerActions = []accessapi.Action{
	accessapi.ActionTerraformProviderSetVisibility, accessapi.ActionTerraformProviderDelete,
	accessapi.ActionTerraformProviderUpdate, accessapi.ActionTerraformProviderVersionCreate,
}

// providerView is tp as the API answers it to p, with its versions, oldest
// first.
func (s Server) providerView(ctx context.Context, p kernel.Principal, tp port.Provider) (api.TerraformProvider, error) {
	slugs, err := s.spaces.Slugs(ctx, p.AccountID)
	if err != nil {
		return api.TerraformProvider{}, err //nolint:wrapcheck // the access domain names the read
	}
	held, err := s.authz.Actions(ctx, p, tp.Space)
	if err != nil {
		return api.TerraformProvider{}, err //nolint:wrapcheck // the snapshot's read names itself
	}
	versions, latest, err := s.providerVersionViews(ctx, p, tp)
	if err != nil {
		return api.TerraformProvider{}, err
	}
	space := slugs[tp.Space]
	return api.TerraformProvider{
		AllowedActions: allowed(held), Id: tp.Type, Space: space, SpaceDetails: api.SpaceRef{Id: space},
		Description: tp.Description, Labels: slices.Clone(tp.Labels), Public: tp.Public,
		CreatedAt: unix(tp.CreatedAt.Unix()), UpdatedAt: unix(tp.UpdatedAt.Unix()),
		Versions: versions, LatestVersionNumber: latest,
	}, nil
}

// providerError is err as the API answers it: a missing space or
// provider as 404, a type the account has as 409, and anything else as
// it is.
func providerError(err error) error {
	if d, ok := errors.AsType[*provider.Denied](err); ok {
		p := problem.Forbidden.New(fmt.Sprintf("You may not perform %s here.", d.Action))
		p.Action = string(d.Action)
		return &problem.Error{Problem: p}
	}
	if errors.Is(err, provider.ErrAlreadyPrivate) || errors.Is(err, provider.ErrAlreadyPublic) {
		return problem.InvalidState.Error(err.Error()) //nolint:wrapcheck // a problem, answered as it is
	}
	if errors.Is(err, port.ErrExists) {
		//nolint:wrapcheck // a problem, answered as it is
		return problem.AlreadyExists.Error("this provider already exists in this account")
	}
	if _, ok := errors.AsType[*provider.Missing](err); ok {
		return problem.NotFound.Error("not found") //nolint:wrapcheck // a problem, answered as it is
	}
	return err
}

// allowed are the providerActions among held, as the API names them.
func allowed(held []accessapi.Action) []api.Action {
	out := []api.Action{}
	for _, a := range providerActions {
		if slices.Contains(held, a) {
			out = append(out, api.Action(a))
		}
	}
	return out
}
