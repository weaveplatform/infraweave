package http

import (
	"context"
	"errors"
	"fmt"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/apihealth"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/apisearch"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbound/health"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/ignored"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/intake"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/push"
)

// Describe is a provider's details of an integration, which only a
// caller with SPACE_ADMIN in its space sees.
type Describe func(in integration.Integration) (api.VCSIntegrationDetails, error)

// Server is the vcs domain's partial of the API's strict server. The
// route table has decided each operation's action on the integration's
// space, or on the space an attachable list names, before its handler
// runs, and answered 404 for one the caller cannot read.
type Server struct {
	svc        *integration.Service
	spaces     accessapi.Spaces
	describe   map[string]Describe
	limits     *push.Limits
	deliveries *intake.Service
	ignored    *ignored.Service
	modules    registryapi.Modules
	health     *health.Store
}

// WithIgnored binds the VCS-owned search without putting VCS business logic in
// the stacks partial that happens to own the operation's served path.
func (s Server) WithIgnored(service *ignored.Service) Server { s.ignored = service; return s }

// New returns the partial over the service, naming spaces through
// spaces, with each provider's details by its served VCSProvider value.
func New(svc *integration.Service, spaces accessapi.Spaces, describe map[string]Describe, limits *push.Limits) Server {
	return Server{svc: svc, spaces: spaces, describe: describe, limits: limits}
}

// WithHealth is s answering the health each integration has in kept.
func (s Server) WithHealth(kept *health.Store) Server {
	s.health = kept
	return s
}

// VcsIntegrations lists the integrations of the caller's account in the
// spaces it may read, by name.
func (s Server) VcsIntegrations(ctx context.Context, req api.VcsIntegrationsRequestObject) (api.VcsIntegrationsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.svc.Search(ctx, p, page(req.Params.Cursor, req.Params.Limit))
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read; a bad cursor is a problem
	}
	out, err := s.page(ctx, p, res)
	if err != nil {
		return nil, err
	}
	return api.VcsIntegrations200JSONResponse{Body: out}, nil
}

// AttachableVCSIntegrationsForProviderInSpace lists the integrations of a
// provider that a stack in the space may bind and the caller may read.
func (s Server) AttachableVCSIntegrationsForProviderInSpace(
	ctx context.Context,
	req api.AttachableVCSIntegrationsForProviderInSpaceRequestObject,
) (api.AttachableVCSIntegrationsForProviderInSpaceResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.svc.Attachable(ctx, p, req.Params.Id, string(req.Params.Provider),
		page(req.Params.Cursor, req.Params.Limit))
	if err != nil {
		return nil, integrationError(err)
	}
	out, err := s.page(ctx, p, res)
	if err != nil {
		return nil, err
	}
	return api.AttachableVCSIntegrationsForProviderInSpace200JSONResponse{Body: out}, nil
}

// SearchVCSIntegrations searches the integrations of the caller's account
// in the spaces it may read.
func (s Server) SearchVCSIntegrations(ctx context.Context, req api.SearchVCSIntegrationsRequestObject) (api.SearchVCSIntegrationsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.svc.Search(ctx, p, apisearch.Input(*req.Body))
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read; a refusal is answered as it is
	}
	out := api.SearchVCSIntegrationsOutput{
		Edges:    make([]api.VCSIntegrationsConnection, 0, len(res.Edges)),
		PageInfo: apisearch.PageInfo(res),
	}
	for _, e := range res.Edges {
		out.Edges = append(out.Edges, api.VCSIntegrationsConnection{
			Cursor: e.Cursor, Node: api.VCSIntegrationRef{Id: e.Node.ID.String()},
		})
	}
	return api.SearchVCSIntegrations200JSONResponse{Body: out}, nil
}

// SearchVCSIntegrationsSuggestions lists the values the integrations of
// the caller's account in the spaces it may read hold.
func (s Server) SearchVCSIntegrationsSuggestions(
	ctx context.Context,
	req api.SearchVCSIntegrationsSuggestionsRequestObject,
) (api.SearchVCSIntegrationsSuggestionsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	got, err := s.svc.Suggest(ctx, p, apisearch.SuggestionsInput(*req.Body))
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return api.SearchVCSIntegrationsSuggestions200JSONResponse{
		Body: apisearch.Suggestions(got),
	}, nil
}

// VcsIntegration answers one integration of the caller's account, with
// its provider's details when the caller administers its space.
func (s Server) VcsIntegration(ctx context.Context, req api.VcsIntegrationRequestObject) (api.VcsIntegrationResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	in, admin, err := s.svc.Read(ctx, p, req.VcsIntegrationId, string(req.Params.Provider))
	if err != nil {
		return nil, integrationError(err)
	}
	slugs, err := s.spaces.Slugs(ctx, p.AccountID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	kept, err := s.health.Of(ctx, p.AccountID, internalerror.VCSIntegration, in.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the read
	}
	v := viewOf(in, slugs, kept)
	if admin {
		if v.Details, err = s.details(ctx, p, in, slugs); err != nil {
			return nil, err
		}
	}
	return api.VcsIntegration200JSONResponse{Body: v}, nil
}

// details are in's provider details as its provider's own read answers
// them to an admin of its space; nil for a provider with none.
func (s Server) details(ctx context.Context, p kernel.Principal, in integration.Integration, slugs map[kernel.ULID]string) (*api.VCSIntegrationDetails, error) {
	var out api.VCSIntegrationDetails
	var err error
	switch in.Provider {
	case integration.GitHubEnterprise:
		d, derr := s.svc.Details(ctx, in)
		if derr != nil {
			return nil, derr //nolint:wrapcheck // the store names the read
		}
		err = out.FromGithubEnterpriseIntegration(enterpriseView(in, slugs, &d, true))
	case integration.GitLab:
		d, derr := s.svc.Details(ctx, in)
		if derr != nil {
			return nil, derr //nolint:wrapcheck // the store names the read
		}
		err = out.FromGitlabIntegration(gitlabView(in, slugs, &d))
	case integration.BitbucketCloud:
		d, derr := s.svc.Details(ctx, in)
		if derr != nil {
			return nil, derr //nolint:wrapcheck // the store names the read
		}
		err = out.FromBitbucketCloudIntegration(bitbucketCloudView(in, slugs, &d))
	case integration.BitbucketDC:
		d, derr := s.svc.Details(ctx, in)
		if derr != nil {
			return nil, derr //nolint:wrapcheck // the store names the read
		}
		err = out.FromBitbucketDatacenterIntegration(bitbucketDCView(in, slugs, &d))
	case integration.AzureDevOps:
		d, derr := s.svc.Details(ctx, in)
		if derr != nil {
			return nil, derr //nolint:wrapcheck // the store names the read
		}
		err = out.FromAzureDevOpsRepoIntegration(azureDevOpsView(in, slugs, &d))
	default:
		d, ok := s.describe[in.Provider]
		if !ok {
			return nil, nil //nolint:nilnil // a provider with no details answers none
		}
		out, err = d(in)
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// VcsIntegrationTest runs the connection test of an integration's
// provider.
func (s Server) VcsIntegrationTest(ctx context.Context, req api.VcsIntegrationTestRequestObject) (api.VcsIntegrationTestResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	checks, err := s.svc.Test(ctx, p, req.VcsIntegrationId, string(req.Params.Provider))
	if err != nil {
		return nil, integrationError(err)
	}
	return api.VcsIntegrationTest200JSONResponse{Body: testResult(checks)}, nil
}

// testResult is checks as the API answers them, failed when any is.
func testResult(checks []port.Check) api.VCSIntegrationTestResult {
	out := api.VCSIntegrationTestResult{
		Checks: make([]api.VCSIntegrationCheck, 0, len(checks)), Status: api.SUCCESS,
	}
	for _, c := range checks {
		check := api.VCSIntegrationCheck{
			Type: api.VCSIntegrationTestType(c.Type), Status: api.SUCCESS,
		}
		if !c.Passed {
			check.Status, out.Status = api.FAIL, api.FAIL
			reason := c.Reason
			check.Metadata = &api.VCSIntegrationTestResultMetadata{
				GithubAppEvents: append([]string{}, c.GithubAppEvents...), Permissions: append([]string{}, c.Permissions...), Reason: &reason,
			}
			if c.WebHooks != nil {
				check.Metadata.WebHooks = &api.VCSIntegrationTestResultMetadataWebhooks{Expected: c.WebHooks.Expected, Actual: c.WebHooks.Actual}
			}
		}
		out.Checks = append(out.Checks, check)
	}
	return out
}

// viewOf is in as the API answers it to any reader of its space, its
// space named by its slug in slugs, with its health in kept.
func viewOf(in integration.Integration, slugs map[kernel.ULID]string, kept map[kernel.ULID]health.Health) api.VCSIntegration {
	labels := in.Labels
	if labels == nil {
		labels = []string{}
	}
	return api.VCSIntegration{
		Id: in.ID.String(), Name: in.Name, Description: in.Description, Labels: labels,
		IsDefault: in.IsDefault, Provider: api.VCSProvider(in.Provider),
		Space:     api.SpaceRef{Id: slugs[in.Space]},
		Health:    apihealth.View(kept[in.ID]),
		CreatedAt: int32(in.CreatedAt.Unix()), //nolint:gosec // the API's seconds are int32
		UpdatedAt: int32(in.UpdatedAt.Unix()), //nolint:gosec // as above
	}
}

// page is a list's cursor and limit as a search's input.
func page(cursor *api.Cursor, limit *api.Limit) search.Input {
	in := search.Input{First: limit}
	if cursor != nil {
		in.After = *cursor
	}
	return in
}

// page is res as a page of views.
func (s Server) page(ctx context.Context, p kernel.Principal, res search.Result[integration.Integration]) (api.VCSIntegrationPage, error) {
	slugs, err := s.spaces.Slugs(ctx, p.AccountID)
	if err != nil {
		return api.VCSIntegrationPage{}, err //nolint:wrapcheck // the access domain names the read
	}
	ids := make([]kernel.ULID, len(res.Edges))
	for i, e := range res.Edges {
		ids[i] = e.Node.ID
	}
	kept, err := s.health.Of(ctx, p.AccountID, internalerror.VCSIntegration, ids...)
	if err != nil {
		return api.VCSIntegrationPage{}, err //nolint:wrapcheck // names the read
	}
	out := api.VCSIntegrationPage{Items: make([]api.VCSIntegration, 0, len(res.Edges))}
	for _, e := range res.Edges {
		out.Items = append(out.Items, viewOf(e.Node, slugs, kept))
	}
	if res.HasNext {
		out.NextCursor = &res.End
	}
	return out, nil
}

func principal(ctx context.Context) (kernel.Principal, error) {
	p, ok := kernel.PrincipalFrom(ctx)
	if !ok {
		//nolint:wrapcheck // a problem, answered as it is
		return kernel.Principal{}, problem.Unauthenticated.Error(
			"The request carries no valid credential.")
	}
	return p, nil
}

// integrationError answers the service's refusals. A *kernel.Invalid is
// answered as it is.
func integrationError(err error) error {
	if r, ok := errors.AsType[*featuresapi.Refusal](err); ok {
		p := problem.FeatureNotInTier.New(fmt.Sprintf("The organization's tier does not include %s.", r.Feature))
		p.Feature, p.Tiers = r.Feature, r.Tiers
		if r.Disabled {
			p = problem.FeatureDisabled.New(fmt.Sprintf("The operator has switched off %s for this installation.", r.Feature))
			p.Feature = r.Feature
		}
		if r.Preview {
			p = problem.PreviewNotEnabled.New(fmt.Sprintf(
				"%s is in preview, and this account has not opted in to feature previews.", r.Feature))
			p.Feature = r.Feature
		}
		return &problem.Error{Problem: p}
	}
	if m, ok := errors.AsType[*integration.Missing](err); ok {
		//nolint:wrapcheck // a problem, answered as it is
		return problem.NotFound.Error(fmt.Sprintf("No %s %q in this account.", m.Kind, m.ID))
	}
	if errors.Is(err, integration.ErrNotFound) {
		//nolint:wrapcheck // as above
		return problem.NotFound.Error("No such VCS integration in this account.")
	}
	if d, ok := errors.AsType[*integration.Denied](err); ok {
		p := problem.Forbidden.New(fmt.Sprintf("You may not perform %s here.", d.Action))
		p.Action = string(d.Action)
		return &problem.Error{Problem: p}
	}
	if errors.Is(err, integration.ErrNotConfigured) {
		//nolint:wrapcheck // a problem, answered as it is
		return problem.ServiceUnavailable.Error(
			"GitHub App registration is unavailable.")
	}
	if rl, ok := errors.AsType[*port.RateLimited](err); ok {
		//nolint:wrapcheck // as above
		return problem.UpstreamError.Error(fmt.Sprintf(
			"The provider's rate limit refuses the call until %s.",
			rl.Reset.UTC().Format(time.RFC3339)))
	}
	if errors.Is(err, integration.ErrNoTester) {
		//nolint:wrapcheck // as above
		return problem.NotImplemented.Error(
			"infraweave has no connection test for this integration's provider yet.")
	}
	return err
}
