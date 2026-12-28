package http

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
)

// OwnedWebhooks is what the operations of stacks' and modules' webhooks
// call; *webhooks.Service is one.
type OwnedWebhooks interface {
	GetOwned(ctx context.Context, account kernel.AccountID, owner, id string) (webhooks.Webhook, error)
	CreateOwned(ctx context.Context, p kernel.Principal, owner string, in webhooks.OwnedInput) (webhooks.Webhook, error)
	UpdateOwned(ctx context.Context, p kernel.Principal, owner, id string, expect kernel.Expect, in webhooks.OwnedInput) (webhooks.Webhook, error)
	DeleteOwned(ctx context.Context, p kernel.Principal, owner, id string, expect kernel.Expect) (webhooks.Webhook, error)
}

// ownedView is w as the API answers it. The deprecated secret is always
// empty.
func ownedView(w webhooks.Webhook) api.WebhooksIntegration {
	return api.WebhooksIntegration{Id: w.ID.String(), Endpoint: w.Endpoint, Enabled: w.Enabled, RetryOnFailure: w.Retry}
}

func ownedInput(b api.WebhooksIntegrationInput) webhooks.OwnedInput {
	return webhooks.OwnedInput{Endpoint: b.Endpoint, Enabled: b.Enabled, Secret: b.Secret, Retry: b.RetryOnFailure != nil && *b.RetryOnFailure}
}

// WebhooksIntegration answers one webhook of a stack or module.
func (s Server) WebhooksIntegration(ctx context.Context, req api.WebhooksIntegrationRequestObject) (api.WebhooksIntegrationResponseObject, error) {
	_, w, err := s.owned(ctx, req.StackId, req.WebhooksIntegrationId)
	if err != nil {
		return nil, err
	}
	return api.WebhooksIntegration200JSONResponse{Body: ownedView(w), Headers: api.WebhooksIntegration200ResponseHeaders{ETag: webhookETag(w)}}, nil
}

// owned is the webhook id of the caller's account's stack or module owner.
func (s Server) owned(ctx context.Context, owner, id string) (kernel.Principal, webhooks.Webhook, error) {
	p, err := principal(ctx)
	if err != nil {
		return p, webhooks.Webhook{}, err
	}
	w, err := s.webhooks.GetOwned(ctx, p.AccountID, owner, id)
	return p, w, webhookError(err)
}

// WebhooksIntegrationCreate adds a webhook to a stack or module.
func (s Server) WebhooksIntegrationCreate(ctx context.Context, req api.WebhooksIntegrationCreateRequestObject) (api.WebhooksIntegrationCreateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.CreateOwned(ctx, p, req.StackId, ownedInput(*req.Body))
	if err != nil {
		return nil, webhookError(err)
	}
	return api.WebhooksIntegrationCreate201JSONResponse{Body: ownedView(w)}, nil
}

// WebhooksIntegrationUpdate replaces the settings of a stack's or module's
// webhook.
func (s Server) WebhooksIntegrationUpdate(ctx context.Context, req api.WebhooksIntegrationUpdateRequestObject) (api.WebhooksIntegrationUpdateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.UpdateOwned(ctx, p, req.StackId, req.WebhooksIntegrationId, strict.IfMatch(req.Params.IfMatch), ownedInput(*req.Body))
	if err != nil {
		return nil, webhookError(err)
	}
	return api.WebhooksIntegrationUpdate200JSONResponse{Body: ownedView(w), Headers: api.WebhooksIntegrationUpdate200ResponseHeaders{ETag: webhookETag(w)}}, nil
}

// WebhooksIntegrationPatch changes the settings its merge patch names.
func (s Server) WebhooksIntegrationPatch(ctx context.Context, req api.WebhooksIntegrationPatchRequestObject) (api.WebhooksIntegrationPatchResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var patch map[string]any
	if req.Body != nil {
		patch = *req.Body
	}
	read := func() (api.WebhooksIntegrationInput, int64, error) {
		w, err := s.webhooks.GetOwned(ctx, p.AccountID, req.StackId, req.WebhooksIntegrationId)
		return api.WebhooksIntegrationInput{Endpoint: w.Endpoint, Enabled: w.Enabled, RetryOnFailure: &w.Retry}, w.Version, err //nolint:wrapcheck // answered by webhookError
	}
	write := func(body api.WebhooksIntegrationInput, expect kernel.Expect) (webhooks.Webhook, error) {
		return s.webhooks.UpdateOwned(ctx, p, req.StackId, req.WebhooksIntegrationId, expect, ownedInput(body)) //nolint:wrapcheck // as above
	}
	w, err := strict.Apply(strict.IfMatch(req.Params.IfMatch), patch, read, write)
	if err != nil {
		return nil, webhookError(err)
	}
	return api.WebhooksIntegrationPatch200JSONResponse{Body: ownedView(w), Headers: api.WebhooksIntegrationPatch200ResponseHeaders{ETag: webhookETag(w)}}, nil
}

// WebhooksIntegrationDelete deletes a stack's or module's webhook and
// answers it as it was.
func (s Server) WebhooksIntegrationDelete(ctx context.Context, req api.WebhooksIntegrationDeleteRequestObject) (api.WebhooksIntegrationDeleteResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.DeleteOwned(ctx, p, req.StackId, req.WebhooksIntegrationId, strict.IfMatch(req.Params.IfMatch))
	if err != nil {
		return nil, webhookError(err)
	}
	v := ownedView(w)
	v.Deleted = true
	return api.WebhooksIntegrationDelete200JSONResponse{Body: v}, nil
}

// WebhooksIntegrationDeliveries lists what was sent to a stack's or
// module's webhook.
func (s Server) WebhooksIntegrationDeliveries(ctx context.Context, req api.WebhooksIntegrationDeliveriesRequestObject) (api.WebhooksIntegrationDeliveriesResponseObject, error) {
	p, w, err := s.owned(ctx, req.StackId, req.WebhooksIntegrationId)
	if err != nil {
		return nil, err
	}
	out, err := s.deliveries(ctx, p.AccountID, w.ID, req.Params.Token)
	if err != nil {
		return nil, err
	}
	return api.WebhooksIntegrationDeliveries200JSONResponse{Body: out}, nil
}

// WebhooksIntegrationDeliveryDetails answers one request to a stack's or
// module's webhook with its answer.
func (s Server) WebhooksIntegrationDeliveryDetails(
	ctx context.Context,
	req api.WebhooksIntegrationDeliveryDetailsRequestObject,
) (api.WebhooksIntegrationDeliveryDetailsResponseObject, error) {
	p, w, err := s.owned(ctx, req.StackId, req.WebhooksIntegrationId)
	if err != nil {
		return nil, err
	}
	out, err := s.delivery(ctx, p.AccountID, w.ID, req.Params.Key)
	if err != nil {
		return nil, err
	}
	return api.WebhooksIntegrationDeliveryDetails200JSONResponse{Body: out}, nil
}
