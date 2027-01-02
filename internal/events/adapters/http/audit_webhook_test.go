package eventshttp_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	eventshttp "github.com/weaveplatform/infraweave/internal/events/adapters/http"
	"github.com/weaveplatform/infraweave/internal/events/core/calling"
	"github.com/weaveplatform/infraweave/internal/events/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

var auditHook = webhooks.Webhook{ID: hook.ID, Endpoint: "https://hooks.example.com", Enabled: true, Retry: true, Runs: true, Headers: []string{"X-Team"}}

func (h hooks) Audit(context.Context, kernel.AccountID) (webhooks.Webhook, error) {
	return auditHook, h.err
}

func (h hooks) SetAudit(_ context.Context, _ kernel.Principal, in webhooks.AuditInput) (webhooks.Webhook, error) {
	if h.headers != nil {
		*h.headers = in.Headers
	}
	return webhooks.Webhook{Endpoint: in.Endpoint, Enabled: in.Enabled, Retry: in.Retry, Runs: in.Runs, Headers: []string{"X-Team"}}, h.err
}

func (h hooks) DeleteAudit(context.Context, kernel.Principal) (webhooks.Webhook, error) {
	return auditHook, h.err
}

func (h hooks) SetAuditHeaders(context.Context, kernel.Principal, []webhooks.Header) (webhooks.Webhook, error) {
	return auditHook, h.err
}

func (h hooks) DeleteAuditHeaders(context.Context, kernel.Principal, []string) (webhooks.Webhook, error) {
	return auditHook, h.err
}

func auditHookCalls(s eventshttp.Server) map[string]func(context.Context) (api.AuditTrailWebhook, error) {
	yes := true
	return map[string]func(context.Context) (api.AuditTrailWebhook, error){
		"get": func(ctx context.Context) (api.AuditTrailWebhook, error) {
			res, err := s.AuditTrailWebhook(ctx, api.AuditTrailWebhookRequestObject{})
			out, _ := res.(api.AuditTrailWebhook200JSONResponse)
			return out.Body, err
		},
		"set": func(ctx context.Context) (api.AuditTrailWebhook, error) {
			res, err := s.AuditTrailSetWebhook(ctx, api.AuditTrailSetWebhookRequestObject{Body: &api.AuditTrailWebhookInput{
				Endpoint: "https://hooks.example.com", Enabled: true, IncludeRuns: &yes, RetryOnFailure: &yes,
				CustomHeaders: &api.StringMapInput{Entries: []api.KeyValuePair{{Key: "X-Team", Value: "ops"}}},
			}})
			out, _ := res.(api.AuditTrailSetWebhook200JSONResponse)
			return out.Body, err
		},
		"delete": func(ctx context.Context) (api.AuditTrailWebhook, error) {
			res, err := s.AuditTrailDeleteWebhook(ctx, api.AuditTrailDeleteWebhookRequestObject{})
			out, _ := res.(api.AuditTrailDeleteWebhook200JSONResponse)
			return out.Body, err
		},
		"set headers": func(ctx context.Context) (api.AuditTrailWebhook, error) {
			res, err := s.AuditTrailWebhookSetHeaders(ctx, api.AuditTrailWebhookSetHeadersRequestObject{Body: &api.AuditTrailWebhookSetHeadersInput{}})
			out, _ := res.(api.AuditTrailWebhookSetHeaders200JSONResponse)
			return out.Body, err
		},
		"delete headers": func(ctx context.Context) (api.AuditTrailWebhook, error) {
			res, err := s.AuditTrailWebhookDeleteHeaders(ctx, api.AuditTrailWebhookDeleteHeadersRequestObject{Body: &api.AuditTrailWebhookDeleteHeadersInput{}})
			out, _ := res.(api.AuditTrailWebhookDeleteHeaders200JSONResponse)
			return out.Body, err
		},
	}
}

func TestUnitAuditWebhookOperations(t *testing.T) {
	var set []webhooks.Header
	want := api.AuditTrailWebhook{CustomHeaders: []string{"X-Team"}, Enabled: true, Endpoint: "https://hooks.example.com", IncludeRuns: true, RetryOnFailure: true}
	for name, call := range auditHookCalls(eventshttp.New(eventshttp.Deps{Webhooks: hooks{headers: &set}})) {
		if got, err := call(signedIn(t)); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s answers %+v, %v", name, got, err)
		}
		if _, err := call(t.Context()); statusOf(err) != 401 {
			t.Errorf("%s without a caller: %v", name, err)
		}
	}
	if len(set) != 1 || set[0].Name != "X-Team" || string(set[0].Value.Reveal()) != "ops" {
		t.Errorf("set the headers %+v", set)
	}
	for name, call := range auditHookCalls(eventshttp.New(eventshttp.Deps{Webhooks: hooks{err: webhooks.ErrNotFound}})) {
		if _, err := call(signedIn(t)); statusOf(err) != 404 {
			t.Errorf("%s without a webhook: %v", name, err)
		}
	}
	refused := auditHookCalls(eventshttp.New(eventshttp.Deps{Webhooks: hooks{err: &webhooks.Unverified{Why: "HTTP 404"}}}))
	if _, err := refused["set"](signedIn(t)); statusOf(err) != 422 {
		t.Errorf("an endpoint that refuses the test delivery: %v", err)
	}
}

func TestUnitAuditWebhookDeliveries(t *testing.T) {
	kept := sent(100, 200, calling.Exchange{})
	id := kept.ID.String()
	log := attempts{all: []calling.Details{kept}}
	listed := func(ctx context.Context, d eventshttp.Deps) (api.WebhookDeliveries, error) {
		res, err := eventshttp.New(d).AuditTrailWebhookDeliveries(ctx, api.AuditTrailWebhookDeliveriesRequestObject{})
		out, _ := res.(api.AuditTrailWebhookDeliveries200JSONResponse)
		return out.Body, err
	}
	read := func(ctx context.Context, d eventshttp.Deps) (api.WebhookDeliveryDetails, error) {
		res, err := eventshttp.New(d).
			AuditTrailWebhookDeliveryDetails(ctx, api.AuditTrailWebhookDeliveryDetailsRequestObject{Params: api.AuditTrailWebhookDeliveryDetailsParams{Key: id}})
		out, _ := res.(api.AuditTrailWebhookDeliveryDetails200JSONResponse)
		return out.Body, err
	}
	served := eventshttp.Deps{Webhooks: hooks{}, Attempts: log}
	if got, err := listed(signedIn(t), served); err != nil || len(got.Nodes) != 1 || got.Nodes[0].Id != id {
		t.Errorf("listed %+v, %v", got, err)
	}
	if got, err := read(signedIn(t), served); err != nil || got.RequestBody != "asked" {
		t.Errorf("read %+v, %v", got, err)
	}
	gone := eventshttp.Deps{Webhooks: hooks{err: webhooks.ErrNotFound}, Attempts: log}
	down := eventshttp.Deps{Webhooks: hooks{}, Attempts: attempts{all: log.all, err: errDown}}
	for name, call := range map[string]func(context.Context, eventshttp.Deps) error{
		"list":    func(ctx context.Context, d eventshttp.Deps) error { _, err := listed(ctx, d); return err },
		"details": func(ctx context.Context, d eventshttp.Deps) error { _, err := read(ctx, d); return err },
	} {
		if err := call(t.Context(), served); statusOf(err) != 401 {
			t.Errorf("%s without a caller: %v", name, err)
		}
		if err := call(signedIn(t), gone); statusOf(err) != 404 {
			t.Errorf("%s without a webhook: %v", name, err)
		}
		if err := call(signedIn(t), down); !errors.Is(err, errDown) {
			t.Errorf("%s without a store: %v", name, err)
		}
	}
}
