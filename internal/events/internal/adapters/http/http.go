package http

import (
	"context"
	"log/slog"
	"math"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/inbox"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/apisearch"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/outbound/health"
)

// Inbox is what the operations call; *inbox.Service is one.
type Inbox interface {
	Search(ctx context.Context, account kernel.AccountID, in search.Input) (search.Result[inbox.Entry], error)
	Suggest(ctx context.Context, account kernel.AccountID, in search.SuggestionsInput) (search.Suggestions, error)
	Count(ctx context.Context, account kernel.AccountID) (int32, error)
	Dismiss(ctx context.Context, p kernel.Principal, ids []string) ([]inbox.Entry, error)
	DismissGroup(ctx context.Context, p kernel.Principal, key string) ([]inbox.Entry, error)
	DismissAll(ctx context.Context, p kernel.Principal) (int32, error)
}

// Server is the events domain's partial of the API's strict server.
type Server struct {
	inbox        Inbox
	trail        Trail
	webhooks     Webhooks
	attempts     Attempts
	destinations Destinations
	spaces       Spaces
	streams      Streams
	stacks       Stacks
	slack        Slack
	teams        Teams
	log          *slog.Logger
	health       *health.Store
}

// Deps are what the operations call. Spaces names the spaces of webhooks,
// and Log takes what stopped a stream that was already open.
type Deps struct {
	Inbox        Inbox
	Trail        Trail
	Webhooks     Webhooks
	Attempts     Attempts
	Destinations Destinations
	Spaces       Spaces
	Streams      Streams
	Stacks       Stacks
	Slack        Slack
	Teams        Teams
	Log          *slog.Logger
	// Health answers whether the Slack and the Teams integration work.
	Health *health.Store
}

// New returns the partial over d.
func New(d Deps) Server {
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return Server{
		health:       d.Health,
		inbox:        d.Inbox,
		trail:        d.Trail,
		webhooks:     d.Webhooks,
		attempts:     d.Attempts,
		destinations: d.Destinations,
		spaces:       d.Spaces,
		streams:      d.Streams,
		stacks:       d.Stacks,
		slack:        d.Slack,
		teams:        d.Teams,
		log:          d.Log,
	}
}

// NotificationCount counts the open entries of the caller's account.
func (s Server) NotificationCount(ctx context.Context, _ api.NotificationCountRequestObject) (api.NotificationCountResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	n, err := s.inbox.Count(ctx, p.AccountID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	return api.NotificationCount200JSONResponse{Body: n}, nil
}

// SearchNotifications reads a page of the caller's account's entries.
func (s Server) SearchNotifications(ctx context.Context, req api.SearchNotificationsRequestObject) (api.SearchNotificationsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.inbox.Search(ctx, p.AccountID, apisearch.Input(*req.Body))
	if err != nil {
		return nil, err //nolint:wrapcheck // the search's refusal is answered as it is
	}
	out := api.SearchNotificationsOutput{Edges: make([]api.NotificationConnection, 0, len(res.Edges)), PageInfo: apisearch.PageInfo(res)}
	for _, e := range res.Edges {
		out.Edges = append(out.Edges, api.NotificationConnection{Cursor: e.Cursor, Node: view(e.Node)})
	}
	return api.SearchNotifications200JSONResponse{Body: out}, nil
}

// SearchNotificationsSuggestions lists the values a search may filter by.
func (s Server) SearchNotificationsSuggestions(ctx context.Context, req api.SearchNotificationsSuggestionsRequestObject) (api.SearchNotificationsSuggestionsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.inbox.Suggest(ctx, p.AccountID, apisearch.SuggestionsInput(*req.Body))
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return api.SearchNotificationsSuggestions200JSONResponse{Body: apisearch.Suggestions(res)}, nil
}

// DismissNotifications closes the entries the request names.
func (s Server) DismissNotifications(ctx context.Context, req api.DismissNotificationsRequestObject) (api.DismissNotificationsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	closed, err := s.inbox.Dismiss(ctx, p, req.Body.Ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the write
	}
	return api.DismissNotifications200JSONResponse{Body: views(closed)}, nil
}

// DismissNotificationGroup closes the open entries of one group.
func (s Server) DismissNotificationGroup(ctx context.Context, req api.DismissNotificationGroupRequestObject) (api.DismissNotificationGroupResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	closed, err := s.inbox.DismissGroup(ctx, p, req.GroupingKey)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return api.DismissNotificationGroup200JSONResponse{Body: views(closed)}, nil
}

// DismissAllNotifications closes every open entry of the caller's account.
func (s Server) DismissAllNotifications(ctx context.Context, _ api.DismissAllNotificationsRequestObject) (api.DismissAllNotificationsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	n, err := s.inbox.DismissAll(ctx, p)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return api.DismissAllNotifications200JSONResponse{Body: n}, nil
}

func principal(ctx context.Context) (kernel.Principal, error) {
	p, ok := kernel.PrincipalFrom(ctx)
	if !ok {
		//nolint:wrapcheck // a problem, answered as it is
		return kernel.Principal{}, problem.Unauthenticated.Error("The request carries no valid credential.")
	}
	return p, nil
}

func views(entries []inbox.Entry) []api.Notification {
	out := make([]api.Notification, 0, len(entries))
	for _, e := range entries {
		out = append(out, view(e))
	}
	return out
}

func view(e inbox.Entry) api.Notification {
	return api.Notification{
		Id: e.ID.String(), Type: api.NotificationType(e.Type), Target: e.Target, Severity: api.NotificationSeverity(e.Severity),
		Title: e.Title, Body: e.Body, GroupingKey: e.GroupingKey, Dismissed: e.Dismissed,
		OccurrencesCount: int32(min(e.Occurrences, math.MaxInt32)), //nolint:gosec // bounded here
		Timestamp:        unix(e.CreatedAt), LastOccurrenceAt: unix(e.LastOccurrenceAt),
	}
}

// unix is t as the API's int32 timestamps carry it, which hold every time
// before 2038.
func unix(t time.Time) int32 { return int32(t.Unix()) } //nolint:gosec // as above
