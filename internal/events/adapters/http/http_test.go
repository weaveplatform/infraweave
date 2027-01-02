package eventshttp_test

import (
	"context"
	"errors"
	"testing"
	"time"

	eventshttp "github.com/weaveplatform/infraweave/internal/events/adapters/http"
	"github.com/weaveplatform/infraweave/internal/events/core/inbox"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

var (
	errDown = errors.New("the database is away")
	account = kernel.NewAccountID()
	entry   = inbox.Entry{
		Account: account, ID: kernel.NewULID(), Type: inbox.Stack, Target: "stack/infra", Severity: "ERROR", Title: "It failed", Body: "HTTP 500",
		GroupingKey: "k", Occurrences: 1 << 40, CreatedAt: time.Unix(100, 0), LastOccurrenceAt: time.Unix(200, 0), Dismissed: true,
	}
	answer = api.Notification{
		Id: entry.ID.String(), Type: "STACK", Target: "stack/infra", Severity: "ERROR", Title: "It failed", Body: "HTTP 500",
		GroupingKey: "k", OccurrencesCount: 1<<31 - 1, Timestamp: 100, LastOccurrenceAt: 200, Dismissed: true,
	}
)

type service struct{ err error }

func (s service) Search(_ context.Context, of kernel.AccountID, _ search.Input) (search.Result[inbox.Entry], error) {
	if of != account {
		return search.Result[inbox.Entry]{}, errDown
	}
	return search.Result[inbox.Entry]{Edges: []search.Edge[inbox.Entry]{{Node: entry, Cursor: "c"}}, End: "c", HasNext: true}, s.err
}

func (s service) Suggest(context.Context, kernel.AccountID, search.SuggestionsInput) (search.Suggestions, error) {
	return search.Suggestions{Count: 7}, s.err
}

func (s service) Count(context.Context, kernel.AccountID) (int32, error) { return 5, s.err }

func (s service) Dismiss(_ context.Context, _ kernel.Principal, ids []string) ([]inbox.Entry, error) {
	if len(ids) == 0 {
		return nil, s.err
	}
	return []inbox.Entry{entry}, s.err
}

func (s service) DismissGroup(context.Context, kernel.Principal, string) ([]inbox.Entry, error) {
	return []inbox.Entry{entry}, s.err
}

func (s service) DismissAll(context.Context, kernel.Principal) (int32, error) { return 6, s.err }

func TestUnitInboxOperations(t *testing.T) {
	ctx := kernel.WithPrincipal(t.Context(), kernel.Principal{AccountID: account})
	s := eventshttp.New(eventshttp.Deps{Inbox: service{}, Webhooks: hooks{}, Attempts: attempts{}, Spaces: hooks{}})
	if got, err := s.NotificationCount(ctx, api.NotificationCountRequestObject{}); err != nil || got.(api.NotificationCount200JSONResponse).Body != 5 {
		t.Errorf("count %+v, %v", got, err)
	}
	found, err := s.SearchNotifications(ctx, api.SearchNotificationsRequestObject{Body: &api.SearchInput{}})
	if err != nil {
		t.Fatal(err)
	}
	page := found.(api.SearchNotifications200JSONResponse).Body
	if len(page.Edges) != 1 || page.Edges[0].Node != answer || page.Edges[0].Cursor != "c" || !page.PageInfo.HasNextPage {
		t.Errorf("page %+v", page)
	}
	suggested, err := s.SearchNotificationsSuggestions(ctx, api.SearchNotificationsSuggestionsRequestObject{Body: &api.SearchSuggestionsInput{}})
	if err != nil || suggested.(api.SearchNotificationsSuggestions200JSONResponse).Body.FilteredCount != 7 {
		t.Errorf("suggested %+v, %v", suggested, err)
	}
	closed, err := s.DismissNotifications(ctx, api.DismissNotificationsRequestObject{Body: &api.DismissNotificationsRequest{Ids: []string{"x"}}})
	if err != nil || len(closed.(api.DismissNotifications200JSONResponse).Body) != 1 {
		t.Errorf("dismissed %+v, %v", closed, err)
	}
	none, err := s.DismissNotifications(ctx, api.DismissNotificationsRequestObject{Body: &api.DismissNotificationsRequest{}})
	if err != nil || none.(api.DismissNotifications200JSONResponse).Body == nil {
		t.Errorf("nothing to dismiss answers %+v, want an empty list: %v", none, err)
	}
	group, err := s.DismissNotificationGroup(ctx, api.DismissNotificationGroupRequestObject{GroupingKey: "k"})
	if err != nil || group.(api.DismissNotificationGroup200JSONResponse).Body[0] != answer {
		t.Errorf("group %+v, %v", group, err)
	}
	if all, err := s.DismissAllNotifications(ctx, api.DismissAllNotificationsRequestObject{}); err != nil || all.(api.DismissAllNotifications200JSONResponse).Body != 6 {
		t.Errorf("all %+v, %v", all, err)
	}
}

func TestUnitInboxOperationFailures(t *testing.T) {
	calls := map[string]func(context.Context, eventshttp.Server) error{
		"count": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.NotificationCount(ctx, api.NotificationCountRequestObject{})
			return err
		},
		"search": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.SearchNotifications(ctx, api.SearchNotificationsRequestObject{Body: &api.SearchInput{}})
			return err
		},
		"suggestions": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.SearchNotificationsSuggestions(ctx, api.SearchNotificationsSuggestionsRequestObject{Body: &api.SearchSuggestionsInput{}})
			return err
		},
		"dismiss": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.DismissNotifications(ctx, api.DismissNotificationsRequestObject{Body: &api.DismissNotificationsRequest{}})
			return err
		},
		"group": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.DismissNotificationGroup(ctx, api.DismissNotificationGroupRequestObject{})
			return err
		},
		"all": func(ctx context.Context, s eventshttp.Server) error {
			_, err := s.DismissAllNotifications(ctx, api.DismissAllNotificationsRequestObject{})
			return err
		},
	}
	for name, call := range calls {
		s := eventshttp.New(eventshttp.Deps{Inbox: service{err: errDown}, Webhooks: hooks{}, Attempts: attempts{}, Spaces: hooks{}})
		if p, ok := errors.AsType[*problem.Error](call(t.Context(), s)); !ok || p.Problem.Status != 401 {
			t.Errorf("%s without a caller: %+v", name, p)
		}
		if err := call(kernel.WithPrincipal(t.Context(), kernel.Principal{AccountID: account}), s); !errors.Is(err, errDown) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
