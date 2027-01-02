package eventshttp_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	eventshttp "github.com/weaveplatform/infraweave/internal/events/adapters/http"
	"github.com/weaveplatform/infraweave/internal/events/core/destinations"
	"github.com/weaveplatform/infraweave/internal/events/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

var (
	delivered = time.Unix(300, 0)
	stuck     = destinations.Destination{
		ID: kernel.NewULID(), Endpoint: "https://otel.example.com", HeaderNames: []string{"x-key"}, BatchSize: 7, Paused: destinations.SettingsRejected,
		PauseError: &destinations.Failure{Status: 401, Message: "no", At: time.Unix(200, 0)}, CreatedAt: time.Unix(100, 0), StateChangedAt: time.Unix(200, 0),
		DeliveredAt: &delivered,
	}
)

// collectors answers every operation with stuck, or err.
type collectors struct {
	err     error
	input   *destinations.Input
	updated *destinations.Update
}

func (c collectors) List(context.Context, kernel.AccountID) ([]destinations.Destination, error) {
	return []destinations.Destination{stuck}, c.err
}

func (c collectors) Create(_ context.Context, _ kernel.Principal, in destinations.Input) (destinations.Destination, error) {
	if c.input != nil {
		*c.input = in
	}
	return stuck, c.err
}

func (c collectors) Update(_ context.Context, _ kernel.Principal, _ kernel.ULID, _ kernel.Expect, u destinations.Update) (destinations.Destination, error) {
	if c.updated != nil {
		*c.updated = u
	}
	return stuck, c.err
}

func (c collectors) Pause(context.Context, kernel.Principal, kernel.ULID) (destinations.Destination, error) {
	return stuck, c.err
}

func (c collectors) Resume(context.Context, kernel.Principal, kernel.ULID) (destinations.Destination, error) {
	return stuck, c.err
}

func (c collectors) Delete(context.Context, kernel.Principal, kernel.ULID, kernel.Expect) error {
	return c.err
}

func (c collectors) Test(context.Context, kernel.Principal, kernel.ULID) (*destinations.Failure, error) {
	return stuck.PauseError, c.err
}

func destinationCalls(s eventshttp.Server, id string) map[string]func(context.Context) (any, error) {
	size := int32(5)
	headers := &api.StringMapInput{Entries: []api.KeyValuePair{{Key: "X-Key", Value: "one"}}}
	return map[string]func(context.Context) (any, error){
		"list": func(ctx context.Context) (any, error) {
			res, err := s.AuditTrailDestinations(ctx, api.AuditTrailDestinationsRequestObject{})
			if out, ok := res.(api.AuditTrailDestinations200JSONResponse); ok && len(out.Body) == 1 {
				return out.Body[0], err
			}
			return nil, err
		},
		"create": func(ctx context.Context) (any, error) {
			res, err := s.AuditTrailDestinationCreate(ctx, api.AuditTrailDestinationCreateRequestObject{
				Body: &api.AuditTrailDestinationCreateInput{Endpoint: "https://otel.example.com", BatchSize: &size, Headers: headers},
			})
			out, _ := res.(api.AuditTrailDestinationCreate201JSONResponse)
			return out.Body, err
		},
		"update": func(ctx context.Context) (any, error) {
			res, err := s.AuditTrailDestinationUpdate(ctx, api.AuditTrailDestinationUpdateRequestObject{
				AuditTrailDestinationId: id, Body: &api.AuditTrailDestinationUpdateInput{SetHeaders: headers, RemoveHeaderNames: &[]string{"x-old"}},
			})
			out, _ := res.(api.AuditTrailDestinationUpdate200JSONResponse)
			return out.Body, err
		},
		"patch": func(ctx context.Context) (any, error) {
			res, err := s.AuditTrailDestinationPatch(ctx, api.AuditTrailDestinationPatchRequestObject{
				AuditTrailDestinationId: id, Body: &api.MergePatch{
					"setHeaders": map[string]any{"entries": []any{map[string]any{"key": "X-Key", "value": "one"}}}, "removeHeaderNames": []any{"x-old"}, "endpoint": nil,
				},
			})
			out, _ := res.(api.AuditTrailDestinationPatch200JSONResponse)
			return out.Body, err
		},
		"pause": func(ctx context.Context) (any, error) {
			res, err := s.AuditTrailDestinationPause(ctx, api.AuditTrailDestinationPauseRequestObject{AuditTrailDestinationId: id})
			out, _ := res.(api.AuditTrailDestinationPause200JSONResponse)
			return out.Body, err
		},
		"resume": func(ctx context.Context) (any, error) {
			res, err := s.AuditTrailDestinationResume(ctx, api.AuditTrailDestinationResumeRequestObject{AuditTrailDestinationId: id})
			out, _ := res.(api.AuditTrailDestinationResume200JSONResponse)
			return out.Body, err
		},
		"delete": func(ctx context.Context) (any, error) {
			res, err := s.AuditTrailDestinationDelete(ctx, api.AuditTrailDestinationDeleteRequestObject{AuditTrailDestinationId: id})
			out, _ := res.(api.AuditTrailDestinationDelete200JSONResponse)
			return out.Body, err
		},
		"test": func(ctx context.Context) (any, error) {
			res, err := s.AuditTrailDestinationTest(ctx, api.AuditTrailDestinationTestRequestObject{AuditTrailDestinationId: id})
			out, _ := res.(api.AuditTrailDestinationTest200JSONResponse)
			return out.Body, err
		},
	}
}

func TestUnitDestinationOperations(t *testing.T) {
	status, at, why := int32(401), int32(300), api.AuditTrailDestinationPauseReason("SETTINGS_REJECTED")
	failed := &api.AuditTrailDestinationDeliveryError{HttpStatus: &status, Message: "no", OccurredAt: 200}
	view := api.AuditTrailDestination{
		Id: stuck.ID.String(), Endpoint: "https://otel.example.com", HeaderNames: []string{"x-key"}, BatchSize: 7, Protocol: "OTLP_HTTP", State: "PAUSED",
		PauseReason: &why, PauseError: failed, CreatedAt: 100, StateChangedAt: 200, LastDeliveredAt: &at,
	}
	want := map[string]any{"delete": stuck.ID.String(), "test": api.AuditTrailDestinationTestResult{Error: failed}}
	var in destinations.Input
	var u destinations.Update
	for name, call := range destinationCalls(eventshttp.New(eventshttp.Deps{Destinations: collectors{input: &in, updated: &u}}), stuck.ID.String()) {
		expected, ok := want[name]
		if !ok {
			expected = view
		}
		if got, err := call(signedIn(t)); err != nil || !reflect.DeepEqual(got, expected) {
			t.Errorf("%s answers %+v, %v", name, got, err)
		}
		if _, err := call(t.Context()); statusOf(err) != 401 {
			t.Errorf("%s without a caller: %v", name, err)
		}
	}
	if in.Endpoint != "https://otel.example.com" || *in.BatchSize != 5 || in.Headers[0].Name != "X-Key" {
		t.Errorf("created %+v", in)
	}
	if u.Set[0].Name != "X-Key" || !reflect.DeepEqual(u.Remove, []string{"x-old"}) || u.Endpoint != nil {
		t.Errorf("updated %+v", u)
	}
}

func TestUnitDestinationRefusals(t *testing.T) {
	for err, want := range map[error]int{
		destinations.ErrNotFound: 404, destinations.ErrChanged: 409, &webhooks.Unverified{Why: "HTTP 404"}: 422,
	} {
		for name, call := range destinationCalls(eventshttp.New(eventshttp.Deps{Destinations: collectors{err: err}}), stuck.ID.String()) {
			if _, got := call(signedIn(t)); statusOf(got) != want {
				t.Errorf("%s with %v: %v", name, err, got)
			}
		}
	}
	for name, call := range destinationCalls(eventshttp.New(eventshttp.Deps{Destinations: collectors{}}), "nowhere") {
		if _, err := call(signedIn(t)); name != "list" && name != "create" && statusOf(err) != 404 {
			t.Errorf("%s of no ID: %v", name, err)
		}
	}
}
