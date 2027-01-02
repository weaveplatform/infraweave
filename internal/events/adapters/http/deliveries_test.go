package eventshttp_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	eventshttp "github.com/weaveplatform/infraweave/internal/events/adapters/http"
	"github.com/weaveplatform/infraweave/internal/events/core/calling"
	"github.com/weaveplatform/infraweave/internal/events/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// attempts holds the requests to hook, one a page.
type attempts struct {
	all []calling.Details
	err error
}

func (a attempts) List(_ context.Context, _ kernel.AccountID, webhook kernel.ULID, after *kernel.Cursor[time.Time]) ([]calling.Attempt, bool, error) {
	if a.err != nil || webhook != hook.ID {
		return nil, false, a.err
	}
	for i, d := range a.all {
		if after == nil || (d.At.Before(after.Key) && d.ID.String() != after.ID) {
			return []calling.Attempt{d.Attempt}, i < len(a.all)-1, nil
		}
	}
	return nil, false, nil
}

func (a attempts) Read(_ context.Context, _ kernel.AccountID, webhook, id kernel.ULID) (calling.Details, error) {
	for _, d := range a.all {
		if webhook == hook.ID && d.ID == id {
			return d, a.err
		}
	}
	return calling.Details{}, errors.Join(a.err, calling.ErrNoAttempt)
}

func sent(at int64, status int, exchange calling.Exchange) calling.Details {
	return calling.Details{
		Attempt:     calling.Attempt{ID: kernel.NewULID(), At: time.Unix(at, 0), Status: status, Exchange: exchange},
		RequestBody: "asked", ResponseBody: "answered",
	}
}

func statusOf(err error) int {
	if p, ok := errors.AsType[*problem.Error](err); ok {
		return p.Problem.Status
	}
	return 0
}

func list(ctx context.Context, s eventshttp.Server, token *string) (api.WebhookDeliveries, error) {
	res, err := s.NamedWebhooksIntegrationDeliveries(ctx, api.NamedWebhooksIntegrationDeliveriesRequestObject{
		NamedWebhooksIntegrationId: "pager", Params: api.NamedWebhooksIntegrationDeliveriesParams{Token: token},
	})
	out, _ := res.(api.NamedWebhooksIntegrationDeliveries200JSONResponse)
	return out.Body, err
}

func details(ctx context.Context, s eventshttp.Server, key string) (api.WebhookDeliveryDetails, error) {
	res, err := s.NamedWebhooksIntegrationDeliveryDetails(ctx, api.NamedWebhooksIntegrationDeliveryDetailsRequestObject{
		NamedWebhooksIntegrationId: "pager", Params: api.NamedWebhooksIntegrationDeliveryDetailsParams{Key: key},
	})
	out, _ := res.(api.NamedWebhooksIntegrationDeliveryDetails200JSONResponse)
	return out.Body, err
}

func TestUnitDeliveriesAreReadPageByPage(t *testing.T) {
	latest := sent(200, 0, calling.Exchange{Request: []calling.Header{{Name: "X-Rule", Values: []string{"kept"}}}, Error: "no route to host"})
	first := sent(100, 204, calling.Exchange{Response: []calling.Header{{Name: "X-Answer", Values: []string{"a", "b"}}}})
	s := eventshttp.New(eventshttp.Deps{Inbox: service{}, Webhooks: hooks{}, Attempts: attempts{all: []calling.Details{latest, first}}, Spaces: hooks{}})
	page, err := list(signedIn(t), s, nil)
	if err != nil || page.NextToken == nil || !reflect.DeepEqual(page.Nodes, []api.WebhookDelivery{{Id: latest.ID.String(), Timestamp: 200}}) {
		t.Fatalf("the first page is %+v, %v", page, err)
	}
	page, err = list(signedIn(t), s, page.NextToken)
	if err != nil || page.NextToken != nil || !reflect.DeepEqual(page.Nodes, []api.WebhookDelivery{{Id: first.ID.String(), Status: 204, Timestamp: 100}}) {
		t.Errorf("the last page is %+v, %v", page, err)
	}
	reason := "no route to host"
	for id, want := range map[kernel.ULID]api.WebhookDeliveryDetails{
		latest.ID: {RequestBody: "asked", ResponseBody: "answered", ResponseError: &reason, RequestHeaders: []api.WebhookDeliveryHeader{{Name: "X-Rule", Values: []string{"kept"}}}, ResponseHeaders: []api.WebhookDeliveryHeader{}},
		first.ID:  {RequestBody: "asked", ResponseBody: "answered", RequestHeaders: []api.WebhookDeliveryHeader{}, ResponseHeaders: []api.WebhookDeliveryHeader{{Name: "X-Answer", Values: []string{"a", "b"}}}},
	} {
		if got, err := details(signedIn(t), s, id.String()); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("read %+v, %v", got, err)
		}
	}
}

func TestUnitDeliveryReadsThatFail(t *testing.T) {
	kept := sent(100, 200, calling.Exchange{})
	log := attempts{all: []calling.Details{kept}}
	served := eventshttp.New(eventshttp.Deps{Inbox: service{}, Webhooks: hooks{}, Attempts: log, Spaces: hooks{}})
	unknown := "bm90aGluZw"
	both := map[string]func(context.Context, eventshttp.Server) error{
		"list": func(ctx context.Context, s eventshttp.Server) error { _, err := list(ctx, s, nil); return err },
		"details": func(ctx context.Context, s eventshttp.Server) error {
			_, err := details(ctx, s, kept.ID.String())
			return err
		},
	}
	for name, call := range both {
		if got := statusOf(call(t.Context(), served)); got != 401 {
			t.Errorf("%s without a caller answers %d", name, got)
		}
		if got := statusOf(
			call(signedIn(t), eventshttp.New(eventshttp.Deps{Inbox: service{}, Webhooks: hooks{err: webhooks.ErrNotFound}, Attempts: log, Spaces: hooks{}})),
		); got != 404 {
			t.Errorf("%s of no webhook answers %d", name, got)
		}
		if err := call(
			signedIn(t),
			eventshttp.New(eventshttp.Deps{Inbox: service{}, Webhooks: hooks{}, Attempts: attempts{all: log.all, err: errDown}, Spaces: hooks{}}),
		); !errors.Is(
			err,
			errDown,
		) {
			t.Errorf("%s without a store answers %v", name, err)
		}
	}
	if _, err := list(signedIn(t), served, &unknown); statusOf(err) != 400 {
		t.Errorf("a token of nothing answers %v", err)
	}
	for _, key := range []string{"nowhere", kernel.NewULID().String()} {
		if _, err := details(signedIn(t), served, key); statusOf(err) != 404 {
			t.Errorf("the delivery %q answers %v", key, err)
		}
	}
}
