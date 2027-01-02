package eventshttp_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	eventshttp "github.com/weaveplatform/infraweave/internal/events/adapters/http"
	"github.com/weaveplatform/infraweave/internal/events/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

var (
	space = kernel.NewULID()
	hook  = webhooks.Webhook{
		ID: kernel.NewULID(), Account: account, Space: space, Slug: "pager", Name: "Pager", Endpoint: "https://hooks.example.com",
		Enabled: true, Retry: true, Labels: []string{"ops"}, Headers: []string{"X-Token"}, CreatedAt: time.Unix(100, 0), Version: 3,
	}
	hookAnswer = api.NamedWebhooksIntegration{
		Id: "pager", Ulid: hook.ID.String(), Name: "Pager", Space: api.SpaceRef{Id: "root"}, Endpoint: "https://hooks.example.com",
		Enabled: true, RetryOnFailure: true, Labels: []string{"ops"}, SecretHeaders: []string{"X-Token"}, CreatedAt: 100,
	}
	hookInput = api.NamedWebhooksIntegrationInput{Name: "Pager", Space: "root", Endpoint: "https://hooks.example.com", Enabled: true, Labels: []string{"ops"}}
)

// hooks is the service and the spaces' names. down names what fails.
type hooks struct {
	err     error
	down    string
	updated *webhooks.Input
	headers *[]webhooks.Header
}

func (h hooks) Slugs(context.Context, kernel.AccountID) (map[kernel.ULID]string, error) {
	if h.down == "spaces" {
		return nil, errDown
	}
	return map[kernel.ULID]string{space: "root"}, nil
}

func (h hooks) Get(context.Context, kernel.AccountID, string) (webhooks.Webhook, error) {
	return hook, h.err
}

func (h hooks) Create(context.Context, kernel.Principal, webhooks.Input) (webhooks.Webhook, error) {
	return hook, h.err
}

func (h hooks) Update(_ context.Context, _ kernel.Principal, _ string, _ kernel.Expect, in webhooks.Input) (webhooks.Webhook, error) {
	if h.updated != nil {
		*h.updated = in
	}
	return hook, h.err
}

func (h hooks) Delete(context.Context, kernel.Principal, string, kernel.Expect) (webhooks.Webhook, error) {
	return hook, h.err
}

func (h hooks) SetHeaders(_ context.Context, _ kernel.Principal, _ string, set []webhooks.Header) (webhooks.Webhook, error) {
	if h.headers != nil {
		*h.headers = set
	}
	return hook, h.err
}

func (h hooks) DeleteHeaders(context.Context, kernel.Principal, string, []string) (webhooks.Webhook, error) {
	return hook, h.err
}

func (h hooks) Search(context.Context, kernel.Principal, search.Input) (search.Result[webhooks.Webhook], error) {
	return search.Result[webhooks.Webhook]{Edges: []search.Edge[webhooks.Webhook]{{Node: hook, Cursor: "c"}}, HasNext: true}, h.err
}

func (h hooks) Suggest(context.Context, kernel.Principal, search.SuggestionsInput) (search.Suggestions, error) {
	return search.Suggestions{Count: 7}, h.err
}

// hookCalls are the operations that answer one webhook, and those that
// answer several.
func hookCalls(s eventshttp.Server) (one map[string]func(context.Context) (api.NamedWebhooksIntegration, error), many map[string]func(context.Context) error) {
	const id = "pager"
	input := hookInput
	one = map[string]func(context.Context) (api.NamedWebhooksIntegration, error){
		"get": func(ctx context.Context) (api.NamedWebhooksIntegration, error) {
			res, err := s.NamedWebhooksIntegration(ctx, api.NamedWebhooksIntegrationRequestObject{NamedWebhooksIntegrationId: id})
			out, _ := res.(api.NamedWebhooksIntegration200JSONResponse)
			return out.Body, err
		},
		"create": func(ctx context.Context) (api.NamedWebhooksIntegration, error) {
			res, err := s.NamedWebhooksIntegrationCreate(ctx, api.NamedWebhooksIntegrationCreateRequestObject{Body: &input})
			out, _ := res.(api.NamedWebhooksIntegrationCreate201JSONResponse)
			return out.Body, err
		},
		"update": func(ctx context.Context) (api.NamedWebhooksIntegration, error) {
			res, err := s.NamedWebhooksIntegrationUpdate(ctx, api.NamedWebhooksIntegrationUpdateRequestObject{NamedWebhooksIntegrationId: id, Body: &input})
			out, _ := res.(api.NamedWebhooksIntegrationUpdate200JSONResponse)
			return out.Body, err
		},
		"patch": func(ctx context.Context) (api.NamedWebhooksIntegration, error) {
			res, err := s.NamedWebhooksIntegrationPatch(
				ctx,
				api.NamedWebhooksIntegrationPatchRequestObject{NamedWebhooksIntegrationId: id, Body: &api.MergePatch{"enabled": false}},
			)
			out, _ := res.(api.NamedWebhooksIntegrationPatch200JSONResponse)
			return out.Body, err
		},
		"set headers": func(ctx context.Context) (api.NamedWebhooksIntegration, error) {
			res, err := s.NamedWebhooksIntegrationSetHeaders(
				ctx,
				api.NamedWebhooksIntegrationSetHeadersRequestObject{
					NamedWebhooksIntegrationId: id,
					Body:                       &api.NamedWebhookHeaderInput{Entries: []api.KeyValuePair{{Key: "X-Token", Value: "s"}}},
				},
			)
			out, _ := res.(api.NamedWebhooksIntegrationSetHeaders200JSONResponse)
			return out.Body, err
		},
		"delete headers": func(ctx context.Context) (api.NamedWebhooksIntegration, error) {
			res, err := s.NamedWebhooksIntegrationDeleteHeaders(
				ctx,
				api.NamedWebhooksIntegrationDeleteHeadersRequestObject{NamedWebhooksIntegrationId: id, Body: &api.NamedWebhooksIntegrationDeleteHeadersRequest{}},
			)
			out, _ := res.(api.NamedWebhooksIntegrationDeleteHeaders200JSONResponse)
			return out.Body, err
		},
		"delete": func(ctx context.Context) (api.NamedWebhooksIntegration, error) {
			res, err := s.NamedWebhooksIntegrationDelete(ctx, api.NamedWebhooksIntegrationDeleteRequestObject{NamedWebhooksIntegrationId: id})
			out, _ := res.(api.NamedWebhooksIntegrationDelete200JSONResponse)
			return out.Body, err
		},
	}
	many = map[string]func(context.Context) error{
		"search": func(ctx context.Context) error {
			_, err := s.SearchNamedWebhooksIntegrations(ctx, api.SearchNamedWebhooksIntegrationsRequestObject{Body: &api.SearchInput{}})
			return err
		},
		"suggestions": func(ctx context.Context) error {
			_, err := s.SearchNamedWebhooksIntegrationsSuggestions(ctx, api.SearchNamedWebhooksIntegrationsSuggestionsRequestObject{Body: &api.SearchSuggestionsInput{}})
			return err
		},
	}
	return one, many
}

func signedIn(t *testing.T) context.Context {
	t.Helper()
	return kernel.WithPrincipal(t.Context(), kernel.Principal{AccountID: account})
}

func TestUnitWebhookOperations(t *testing.T) {
	var updated webhooks.Input
	var set []webhooks.Header
	h := hooks{updated: &updated, headers: &set}
	s := eventshttp.New(eventshttp.Deps{Inbox: service{}, Webhooks: h, Attempts: attempts{}, Spaces: h})
	one, _ := hookCalls(s)
	for name, call := range one {
		want := hookAnswer
		want.Deleted = name == "delete"
		if got, err := call(signedIn(t)); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s answers %+v, %v", name, got, err)
		}
		if name == "patch" && (updated.Enabled || !updated.Retry || updated.Space != "root" || updated.Secret != nil || !slices.Equal(updated.Labels, []string{"ops"})) {
			t.Errorf("the patch writes %+v", updated)
		}
	}
	if len(set) != 1 || set[0].Name != "X-Token" || string(set[0].Value.Reveal()) != "s" {
		t.Errorf("the headers set are %+v", set)
	}
	found, err := s.SearchNamedWebhooksIntegrations(signedIn(t), api.SearchNamedWebhooksIntegrationsRequestObject{Body: &api.SearchInput{}})
	if err != nil {
		t.Fatal(err)
	}
	page := found.(api.SearchNamedWebhooksIntegrations200JSONResponse).Body
	if len(page.Edges) != 1 || page.Edges[0].Node.Id != "pager" || page.Edges[0].Cursor != "c" || !page.PageInfo.HasNextPage {
		t.Errorf("page %+v", page)
	}
	suggested, err := s.SearchNamedWebhooksIntegrationsSuggestions(signedIn(t), api.SearchNamedWebhooksIntegrationsSuggestionsRequestObject{Body: &api.SearchSuggestionsInput{}})
	if err != nil || suggested.(api.SearchNamedWebhooksIntegrationsSuggestions200JSONResponse).Body.FilteredCount != 7 {
		t.Errorf("suggested %+v, %v", suggested, err)
	}
}

func TestUnitWebhookOperationFailures(t *testing.T) {
	status := func(err error) int {
		if p, ok := errors.AsType[*problem.Error](err); ok {
			return p.Problem.Status
		}
		return 0
	}
	for err, want := range map[error]int{
		errDown: 0, webhooks.ErrNotFound: 404, &webhooks.NoSpace{Slug: "x"}: 404, &webhooks.Taken{Detail: webhooks.NameTaken}: 409,
		&webhooks.Denied{Action: accessapi.ActionSpaceAdmin}: 403,
	} {
		h := hooks{err: err}
		one, many := hookCalls(eventshttp.New(eventshttp.Deps{Inbox: service{}, Webhooks: h, Attempts: attempts{}, Spaces: h}))
		for name, call := range one {
			if _, got := call(signedIn(t)); got == nil || status(got) != want {
				t.Errorf("%s of %v answers %v", name, err, got)
			}
			if _, got := call(t.Context()); status(got) != 401 {
				t.Errorf("%s without a caller answers %v", name, got)
			}
		}
		for name, call := range many {
			if got := call(signedIn(t)); !errors.Is(got, err) {
				t.Errorf("%s answers %v", name, got)
			}
			if got := call(t.Context()); status(got) != 401 {
				t.Errorf("%s without a caller answers %v", name, got)
			}
		}
	}
	h := hooks{down: "spaces"}
	one, _ := hookCalls(eventshttp.New(eventshttp.Deps{Inbox: service{}, Webhooks: h, Attempts: attempts{}, Spaces: h}))
	for name, call := range one {
		if _, got := call(signedIn(t)); !errors.Is(got, errDown) {
			t.Errorf("%s without the spaces' names answers %v", name, got)
		}
	}
}
