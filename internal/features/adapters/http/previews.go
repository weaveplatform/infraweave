package featureshttp

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/features/core/entitlement"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// FeaturePreview answers the caller's feature previews.
//
// ref: decision 0021 § "Feature previews"
func (s Server) FeaturePreview(ctx context.Context, _ api.FeaturePreviewRequestObject) (api.FeaturePreviewResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	v, err := s.svc.FeaturePreviews(ctx, p)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store marks an unreachable database
	}
	return api.FeaturePreview200JSONResponse{Body: previewBody(v, p)}, nil
}

// AccountSetFeaturePreviewsEnabled sets the account's opt-in, which the
// route table admits for account admins alone.
func (s Server) AccountSetFeaturePreviewsEnabled(
	ctx context.Context,
	req api.AccountSetFeaturePreviewsEnabledRequestObject,
) (api.AccountSetFeaturePreviewsEnabledResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	v, err := s.svc.SetAccountFeaturePreviews(ctx, p, req.Body.Enabled)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return api.AccountSetFeaturePreviewsEnabled200JSONResponse{Body: previewBody(v, p)}, nil
}

// FeaturePreviewSetPersonalEnabled sets the calling member's own setting,
// answering 403 forbidden to a principal that names no member.
func (s Server) FeaturePreviewSetPersonalEnabled(
	ctx context.Context,
	req api.FeaturePreviewSetPersonalEnabledRequestObject,
) (api.FeaturePreviewSetPersonalEnabledResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	v, err := s.svc.SetPersonalFeaturePreviews(ctx, p, req.Body.Enabled)
	if errors.Is(err, entitlement.ErrNoMember) {
		return nil, noMember()
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return api.FeaturePreviewSetPersonalEnabled200JSONResponse{Body: previewBody(v, p)}, nil
}

// FeaturePreviewSetPersonalFeatureEnabled sets the calling member's own
// setting for one preview, answering 403 forbidden to a principal that
// names no member and 404 not-found to a key that names no feature in
// preview.
func (s Server) FeaturePreviewSetPersonalFeatureEnabled(
	ctx context.Context,
	req api.FeaturePreviewSetPersonalFeatureEnabledRequestObject,
) (api.FeaturePreviewSetPersonalFeatureEnabledResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	v, err := s.svc.SetPersonalFeaturePreview(ctx, p, req.Key, req.Body.Enabled)
	switch {
	case errors.Is(err, entitlement.ErrNoMember):
		return nil, noMember()
	case errors.Is(err, entitlement.ErrNoPreview):
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.NotFound.Error(fmt.Sprintf("No feature preview %q.", req.Key))
	case err != nil:
		return nil, err //nolint:wrapcheck // as above
	}
	return api.FeaturePreviewSetPersonalFeatureEnabled200JSONResponse{Body: previewBody(v, p)}, nil
}

// noMember refuses a personal setting to a principal that names no
// member.
func noMember() error {
	//nolint:wrapcheck // a problem, answered as it is
	return problem.Forbidden.Error(
		"Only a member has a personal feature preview setting; " +
			"an API key that is not personal, or a run, has none.")
}

// previewBody is v as p reads it: canManage is whether p is an account
// admin, which the authentication middleware decides at each request.
func previewBody(v entitlement.Previews, p kernel.Principal) api.FeaturePreview {
	body := api.FeaturePreview{
		Account:  api.FeaturePreviewAccountSettings{Enabled: v.Account, CanManage: p.Admin},
		Features: make([]api.FeaturePreviewFeature, 0, len(v.Features)),
		Visible:  len(v.Features) > 0,
	}
	for _, f := range v.Features {
		out := api.FeaturePreviewFeature{
			Key:             f.Name,
			Name:            f.Preview.Name,
			Description:     f.Preview.Description,
			DocsUrl:         f.Preview.DocsURL,
			Active:          f.Active,
			PersonalEnabled: f.PersonalEnabled,
		}
		if !f.Held {
			out.UnavailableReason = new(api.FeaturePreviewUnavailableReasonPLAN)
		}
		if img := f.Preview.ImageURL; img != "" {
			out.ImageUrl = &img
		}
		body.Features = append(body.Features, out)
	}
	if v.Personal != nil {
		body.Personal = &api.FeaturePreviewPersonalSettings{Enabled: *v.Personal}
	}
	return body
}
