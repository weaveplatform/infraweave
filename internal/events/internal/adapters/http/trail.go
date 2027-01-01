package http

import (
	"context"
	"fmt"
	"math"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/trail"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/apisearch"
)

// Trail is what the audit trail's operations call; *trail.Service is one.
type Trail interface {
	Search(ctx context.Context, account kernel.AccountID, in search.Input) (search.Result[trail.Entry], error)
	Suggest(ctx context.Context, account kernel.AccountID, in search.SuggestionsInput) (search.Suggestions, error)
	RetentionDays() int32
}

// SearchAuditTrailEntries reads a page of the caller's account's entries.
func (s Server) SearchAuditTrailEntries(ctx context.Context, req api.SearchAuditTrailEntriesRequestObject) (api.SearchAuditTrailEntriesResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.trail.Search(ctx, p.AccountID, apisearch.Input(*req.Body))
	if err != nil {
		return nil, err //nolint:wrapcheck // the search's refusal is answered as it is
	}
	out := api.SearchAuditTrailEntriesOutput{Edges: make([]api.AuditTrailEntriesConnection, 0, len(res.Edges)), PageInfo: apisearch.PageInfo(res)}
	for _, e := range res.Edges {
		node, err := auditEntry(e.Node)
		if err != nil {
			return nil, err
		}
		out.Edges = append(out.Edges, api.AuditTrailEntriesConnection{Cursor: e.Cursor, Node: node})
	}
	return api.SearchAuditTrailEntries200JSONResponse{Body: out}, nil
}

// SearchAuditTrailEntriesSuggestions lists the values a search may filter by.
func (s Server) SearchAuditTrailEntriesSuggestions(
	ctx context.Context,
	req api.SearchAuditTrailEntriesSuggestionsRequestObject,
) (api.SearchAuditTrailEntriesSuggestionsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.trail.Suggest(ctx, p.AccountID, apisearch.SuggestionsInput(*req.Body))
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return api.SearchAuditTrailEntriesSuggestions200JSONResponse{Body: apisearch.Suggestions(res)}, nil
}

// AuditTrailRetentionDays answers how many days an entry is kept.
func (s Server) AuditTrailRetentionDays(context.Context, api.AuditTrailRetentionDaysRequestObject) (api.AuditTrailRetentionDaysResponseObject, error) {
	return api.AuditTrailRetentionDays200JSONResponse{Body: s.trail.RetentionDays()}, nil
}

func auditEntry(e trail.Entry) (api.AuditTrailEntry, error) {
	affected, err := auditResource(e.AffectedResource, e.RelatedResource, e.Subdomain)
	if err != nil {
		return api.AuditTrailEntry{}, err
	}
	at := int32(min(e.CreatedAt.Unix(), math.MaxInt32)) //nolint:gosec // bounded above, and no entry predates 1970
	out := api.AuditTrailEntry{
		Id: e.ID.String(), Action: e.Action, EventType: api.AuditTrailEventType(e.EventType),
		Actor: api.AuditActor{Username: e.Actor.Username}, AffectedResource: affected, CreatedAt: at, UpdatedAt: at,
		IdentityUlid: given(e.IdentityULID), SessionId: given(e.SessionID),
	}
	if !e.Actor.Run.IsZero() {
		out.Actor.Run = &api.AuditRunActor{Id: e.Actor.Run.String(), StackId: e.RunStack}
	}
	if e.RelatedResource != nil {
		related, err := auditResource(*e.RelatedResource, &e.AffectedResource, e.Subdomain)
		if err != nil {
			return api.AuditTrailEntry{}, err
		}
		out.RelatedResource = &related
	}
	if len(e.Body) > 0 {
		out.Body = new(string(e.Body))
	}
	if e.RemoteIP != "" {
		out.RemoteIP = &e.RemoteIP
	}
	if e.OwnerLogin != "" {
		out.OwnerLogin = &e.OwnerLogin
	}
	if len(e.OAuthScopes) > 0 {
		out.OauthScopes = &e.OAuthScopes
	}
	return out, nil
}

func auditResource(r kernel.AuditResource, other *kernel.AuditResource, subdomain string) (api.AuditTrailResource, error) {
	out := api.AuditTrailResource{ResourceId: new(trail.ID(r)), ResourceType: api.AuditTrailResourceType(r.Type)}
	about := trail.Metadata(r, other, subdomain)
	if about == nil {
		return out, nil
	}
	out.Metadata = &api.AuditTrailResourceMetadata{}
	if err := out.Metadata.UnmarshalJSON(about); err != nil {
		return out, fmt.Errorf("describe an audited %s: %w", r.Type, err)
	}
	return out, nil
}

// given is id as the API answers it, nil for none.
func given(id kernel.ULID) *string {
	if id.IsZero() {
		return nil
	}
	return new(id.String())
}
