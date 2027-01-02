package http

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

// AuditWebhooks is what the operations on the account's audit webhook call.
type AuditWebhooks interface {
	Audit(ctx context.Context, account kernel.AccountID) (webhooks.Webhook, error)
	SetAudit(ctx context.Context, p kernel.Principal, in webhooks.AuditInput) (webhooks.Webhook, error)
	DeleteAudit(ctx context.Context, p kernel.Principal) (webhooks.Webhook, error)
	SetAuditHeaders(ctx context.Context, p kernel.Principal, headers []webhooks.Header) (webhooks.Webhook, error)
	DeleteAuditHeaders(ctx context.Context, p kernel.Principal, names []string) (webhooks.Webhook, error)
}

// AuditTrailWebhook reads the account's audit webhook.
func (s Server) AuditTrailWebhook(ctx context.Context, _ api.AuditTrailWebhookRequestObject) (api.AuditTrailWebhookResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.Audit(ctx, p.AccountID)
	if err != nil {
		return nil, webhookError(err)
	}
	return api.AuditTrailWebhook200JSONResponse{Body: auditWebhookView(w)}, nil
}

// AuditTrailSetWebhook creates the account's audit webhook or replaces its
// settings.
func (s Server) AuditTrailSetWebhook(ctx context.Context, req api.AuditTrailSetWebhookRequestObject) (api.AuditTrailSetWebhookResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	in := webhooks.AuditInput{Endpoint: req.Body.Endpoint, Enabled: req.Body.Enabled, Secret: req.Body.Secret, Headers: headersOf(req.Body.CustomHeaders)}
	if req.Body.RetryOnFailure != nil {
		in.Retry = *req.Body.RetryOnFailure
	}
	if req.Body.IncludeRuns != nil {
		in.Runs = *req.Body.IncludeRuns
	}
	w, err := s.webhooks.SetAudit(ctx, p, in)
	if err != nil {
		return nil, webhookError(err)
	}
	return api.AuditTrailSetWebhook200JSONResponse{Body: auditWebhookView(w)}, nil
}

// AuditTrailDeleteWebhook deletes the account's audit webhook and answers it
// as it was.
func (s Server) AuditTrailDeleteWebhook(ctx context.Context, _ api.AuditTrailDeleteWebhookRequestObject) (api.AuditTrailDeleteWebhookResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.DeleteAudit(ctx, p)
	if err != nil {
		return nil, webhookError(err)
	}
	return api.AuditTrailDeleteWebhook200JSONResponse{Body: auditWebhookView(w)}, nil
}

// AuditTrailWebhookSetHeaders sets secret headers of the audit webhook.
func (s Server) AuditTrailWebhookSetHeaders(ctx context.Context, req api.AuditTrailWebhookSetHeadersRequestObject) (api.AuditTrailWebhookSetHeadersResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.SetAuditHeaders(ctx, p, headersOf(&req.Body.CustomHeaders))
	if err != nil {
		return nil, webhookError(err)
	}
	return api.AuditTrailWebhookSetHeaders200JSONResponse{Body: auditWebhookView(w)}, nil
}

// AuditTrailWebhookDeleteHeaders removes secret headers of the audit webhook.
func (s Server) AuditTrailWebhookDeleteHeaders(ctx context.Context, req api.AuditTrailWebhookDeleteHeadersRequestObject) (api.AuditTrailWebhookDeleteHeadersResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.DeleteAuditHeaders(ctx, p, req.Body.CustomHeaderKeys)
	if err != nil {
		return nil, webhookError(err)
	}
	return api.AuditTrailWebhookDeleteHeaders200JSONResponse{Body: auditWebhookView(w)}, nil
}

// auditWebhookView answers w with the names of its headers only, and its
// secret empty.
func auditWebhookView(w webhooks.Webhook) api.AuditTrailWebhook {
	return api.AuditTrailWebhook{
		CustomHeaders: append([]string{}, w.Headers...), Enabled: w.Enabled, Endpoint: w.Endpoint, IncludeRuns: w.Runs, RetryOnFailure: w.Retry,
	}
}

// AuditTrailWebhookDeliveries lists what was sent to the audit webhook.
func (s Server) AuditTrailWebhookDeliveries(ctx context.Context, req api.AuditTrailWebhookDeliveriesRequestObject) (api.AuditTrailWebhookDeliveriesResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.Audit(ctx, p.AccountID)
	if err != nil {
		return nil, webhookError(err)
	}
	out, err := s.deliveries(ctx, p.AccountID, w.ID, req.Params.Token)
	if err != nil {
		return nil, err
	}
	return api.AuditTrailWebhookDeliveries200JSONResponse{Body: out}, nil
}

// AuditTrailWebhookDeliveryDetails answers one request to the audit webhook
// with its answer.
func (s Server) AuditTrailWebhookDeliveryDetails(
	ctx context.Context,
	req api.AuditTrailWebhookDeliveryDetailsRequestObject,
) (api.AuditTrailWebhookDeliveryDetailsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.Audit(ctx, p.AccountID)
	if err != nil {
		return nil, webhookError(err)
	}
	out, err := s.delivery(ctx, p.AccountID, w.ID, req.Params.Key)
	if err != nil {
		return nil, err
	}
	return api.AuditTrailWebhookDeliveryDetails200JSONResponse{Body: out}, nil
}
