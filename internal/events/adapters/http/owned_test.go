package eventshttp_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	eventshttp "github.com/weaveplatform/infraweave/internal/events/adapters/http"
	"github.com/weaveplatform/infraweave/internal/events/core/calling"
	"github.com/weaveplatform/infraweave/internal/events/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

func (h hooks) GetOwned(context.Context, kernel.AccountID, string, string) (webhooks.Webhook, error) {
	return hook, h.err
}

func (h hooks) CreateOwned(context.Context, kernel.Principal, string, webhooks.OwnedInput) (webhooks.Webhook, error) {
	return hook, h.err
}

func (h hooks) UpdateOwned(_ context.Context, _ kernel.Principal, _, _ string, _ kernel.Expect, in webhooks.OwnedInput) (webhooks.Webhook, error) {
	if h.updated != nil {
		*h.updated = webhooks.Input{Endpoint: in.Endpoint, Enabled: in.Enabled, Retry: in.Retry, Secret: in.Secret}
	}
	return hook, h.err
}

func (h hooks) DeleteOwned(context.Context, kernel.Principal, string, string, kernel.Expect) (webhooks.Webhook, error) {
	return hook, h.err
}

// ownedCalls are the operations of a stack's webhook; key names a delivery.
func ownedCalls(s eventshttp.Server, key string) map[string]func(context.Context) (any, error) {
	id := hook.ID.String()
	body := api.WebhooksIntegrationInput{Endpoint: hook.Endpoint, Enabled: true}
	return map[string]func(context.Context) (any, error){
		"get": func(ctx context.Context) (any, error) {
			res, err := s.WebhooksIntegration(ctx, api.WebhooksIntegrationRequestObject{StackId: "infra", WebhooksIntegrationId: id})
			out, _ := res.(api.WebhooksIntegration200JSONResponse)
			return out.Body, err
		},
		"create": func(ctx context.Context) (any, error) {
			res, err := s.WebhooksIntegrationCreate(ctx, api.WebhooksIntegrationCreateRequestObject{StackId: "infra", Body: &body})
			out, _ := res.(api.WebhooksIntegrationCreate201JSONResponse)
			return out.Body, err
		},
		"update": func(ctx context.Context) (any, error) {
			res, err := s.WebhooksIntegrationUpdate(ctx, api.WebhooksIntegrationUpdateRequestObject{StackId: "infra", WebhooksIntegrationId: id, Body: &body})
			out, _ := res.(api.WebhooksIntegrationUpdate200JSONResponse)
			return out.Body, err
		},
		"patch": func(ctx context.Context) (any, error) {
			res, err := s.WebhooksIntegrationPatch(
				ctx,
				api.WebhooksIntegrationPatchRequestObject{StackId: "infra", WebhooksIntegrationId: id, Body: &api.MergePatch{"enabled": false}},
			)
			out, _ := res.(api.WebhooksIntegrationPatch200JSONResponse)
			return out.Body, err
		},
		"delete": func(ctx context.Context) (any, error) {
			res, err := s.WebhooksIntegrationDelete(ctx, api.WebhooksIntegrationDeleteRequestObject{StackId: "infra", WebhooksIntegrationId: id})
			out, _ := res.(api.WebhooksIntegrationDelete200JSONResponse)
			return out.Body, err
		},
		"deliveries": func(ctx context.Context) (any, error) {
			res, err := s.WebhooksIntegrationDeliveries(ctx, api.WebhooksIntegrationDeliveriesRequestObject{StackId: "infra", WebhooksIntegrationId: id})
			out, _ := res.(api.WebhooksIntegrationDeliveries200JSONResponse)
			return len(out.Body.Nodes), err
		},
		"details": func(ctx context.Context) (any, error) {
			res, err := s.WebhooksIntegrationDeliveryDetails(ctx, api.WebhooksIntegrationDeliveryDetailsRequestObject{
				StackId: "infra", WebhooksIntegrationId: id, Params: api.WebhooksIntegrationDeliveryDetailsParams{Key: key},
			})
			out, _ := res.(api.WebhooksIntegrationDeliveryDetails200JSONResponse)
			return out.Body.RequestBody, err
		},
	}
}

func TestUnitAStacksWebhookOperations(t *testing.T) {
	kept := sent(100, 200, calling.Exchange{})
	log := attempts{all: []calling.Details{kept}}
	var updated webhooks.Input
	h := hooks{updated: &updated}
	view := api.WebhooksIntegration{Id: hook.ID.String(), Endpoint: hook.Endpoint, Enabled: true, RetryOnFailure: true}
	deleted := view
	deleted.Deleted = true
	want := map[string]any{"get": view, "create": view, "update": view, "patch": view, "delete": deleted, "deliveries": 1, "details": "asked"}
	for name, call := range ownedCalls(eventshttp.New(eventshttp.Deps{Inbox: service{}, Webhooks: h, Attempts: log, Spaces: h}), kept.ID.String()) {
		if got, err := call(signedIn(t)); err != nil || !reflect.DeepEqual(got, want[name]) {
			t.Errorf("%s answers %+v, %v", name, got, err)
		}
		if name == "patch" && (updated.Enabled || !updated.Retry || updated.Endpoint != hook.Endpoint || updated.Secret != nil) {
			t.Errorf("the patch writes %+v", updated)
		}
		if _, err := call(t.Context()); statusOf(err) != 401 {
			t.Errorf("%s without a caller answers %v", name, err)
		}
	}
	for err, status := range map[error]int{
		errDown: 0, webhooks.ErrNotFound: 404, accessapi.ErrNoSubject: 404, &webhooks.Taken{Detail: webhooks.EndpointTaken}: 409,
	} {
		h := hooks{err: err}
		for name, call := range ownedCalls(eventshttp.New(eventshttp.Deps{Inbox: service{}, Webhooks: h, Attempts: log, Spaces: h}), kept.ID.String()) {
			if _, got := call(signedIn(t)); got == nil || statusOf(got) != status {
				t.Errorf("%s of %v answers %v", name, err, got)
			}
		}
	}
	broken := ownedCalls(eventshttp.New(eventshttp.Deps{Inbox: service{}, Webhooks: hooks{}, Attempts: attempts{all: log.all, err: errDown}, Spaces: hooks{}}), kept.ID.String())
	for _, name := range []string{"deliveries", "details"} {
		if _, err := broken[name](signedIn(t)); !errors.Is(err, errDown) {
			t.Errorf("%s without a store answers %v", name, err)
		}
	}
}
