package http

import (
	"context"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/calling"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/page"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// Attempts reads the requests sent to webhooks; *calling.Log is one.
type Attempts interface {
	List(ctx context.Context, account kernel.AccountID, webhook kernel.ULID, after *kernel.Cursor[time.Time]) ([]calling.Attempt, bool, error)
	Read(ctx context.Context, account kernel.AccountID, webhook, id kernel.ULID) (calling.Details, error)
}

// deliveriesList names the list its tokens belong to.
const deliveriesList = "webhook-deliveries"

// deliveries is the page of webhook's deliveries after token.
func (s Server) deliveries(ctx context.Context, account kernel.AccountID, webhook kernel.ULID, token *string) (api.WebhookDeliveries, error) {
	var after *kernel.Cursor[time.Time]
	if token != nil && *token != "" {
		c, err := page.Decode[time.Time](deliveriesList, *token)
		if err != nil {
			return api.WebhookDeliveries{}, err //nolint:wrapcheck // the refusal is answered as it is
		}
		after = &c
	}
	found, more, err := s.attempts.List(ctx, account, webhook, after)
	if err != nil {
		return api.WebhookDeliveries{}, err //nolint:wrapcheck // the store names the read
	}
	out := api.WebhookDeliveries{Nodes: make([]api.WebhookDelivery, 0, len(found))}
	for _, a := range found {
		out.Nodes = append(out.Nodes, api.WebhookDelivery{Id: a.ID.String(), Status: int32(a.Status), Timestamp: unix(a.At)}) //nolint:gosec // an HTTP status
	}
	if more {
		last := found[len(found)-1]
		next, err := page.Encode(deliveriesList, kernel.Cursor[time.Time]{Key: last.At, ID: last.ID.String()})
		if err != nil {
			return api.WebhookDeliveries{}, err //nolint:wrapcheck // names the encoding
		}
		out.NextToken = &next
	}
	return out, nil
}

// delivery is webhook's delivery key with what was sent and answered.
func (s Server) delivery(ctx context.Context, account kernel.AccountID, webhook kernel.ULID, key string) (api.WebhookDeliveryDetails, error) {
	missing := problem.NotFound.Error("No such delivery of this webhook.")
	id, err := kernel.ParseULID(key)
	if err != nil {
		return api.WebhookDeliveryDetails{}, missing //nolint:wrapcheck // the answer itself
	}
	d, err := s.attempts.Read(ctx, account, webhook, id)
	if errors.Is(err, calling.ErrNoAttempt) {
		return api.WebhookDeliveryDetails{}, missing //nolint:wrapcheck // the answer itself
	}
	if err != nil {
		return api.WebhookDeliveryDetails{}, err //nolint:wrapcheck // names the read
	}
	out := api.WebhookDeliveryDetails{
		RequestBody: d.RequestBody, ResponseBody: d.ResponseBody,
		RequestHeaders: headerViews(d.Exchange.Request), ResponseHeaders: headerViews(d.Exchange.Response),
	}
	if d.Exchange.Error != "" {
		out.ResponseError = &d.Exchange.Error
	}
	return out, nil
}

func headerViews(headers []calling.Header) []api.WebhookDeliveryHeader {
	out := make([]api.WebhookDeliveryHeader, 0, len(headers))
	for _, h := range headers {
		out = append(out, api.WebhookDeliveryHeader{Name: h.Name, Values: h.Values})
	}
	return out
}

// NamedWebhooksIntegrationDeliveries lists what was sent to a webhook.
func (s Server) NamedWebhooksIntegrationDeliveries(
	ctx context.Context,
	req api.NamedWebhooksIntegrationDeliveriesRequestObject,
) (api.NamedWebhooksIntegrationDeliveriesResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.Get(ctx, p.AccountID, req.NamedWebhooksIntegrationId)
	if err != nil {
		return nil, webhookError(err)
	}
	out, err := s.deliveries(ctx, p.AccountID, w.ID, req.Params.Token)
	if err != nil {
		return nil, err
	}
	return api.NamedWebhooksIntegrationDeliveries200JSONResponse{Body: out}, nil
}

// NamedWebhooksIntegrationDeliveryDetails answers one request to a webhook
// with its answer.
func (s Server) NamedWebhooksIntegrationDeliveryDetails(
	ctx context.Context,
	req api.NamedWebhooksIntegrationDeliveryDetailsRequestObject,
) (api.NamedWebhooksIntegrationDeliveryDetailsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.Get(ctx, p.AccountID, req.NamedWebhooksIntegrationId)
	if err != nil {
		return nil, webhookError(err)
	}
	out, err := s.delivery(ctx, p.AccountID, w.ID, req.Params.Key)
	if err != nil {
		return nil, err
	}
	return api.NamedWebhooksIntegrationDeliveryDetails200JSONResponse{Body: out}, nil
}
