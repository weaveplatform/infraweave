package eventshttp_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	eventshttp "github.com/weaveplatform/infraweave/internal/events/adapters/http"
	"github.com/weaveplatform/infraweave/internal/events/core/trail"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

type trailService struct {
	entries []trail.Entry
	err     error
}

func (s trailService) Search(context.Context, kernel.AccountID, search.Input) (search.Result[trail.Entry], error) {
	out := search.Result[trail.Entry]{HasNext: true}
	for _, e := range s.entries {
		out.Edges = append(out.Edges, search.Edge[trail.Entry]{Node: e, Cursor: "c"})
	}
	return out, s.err
}

func (s trailService) Suggest(context.Context, kernel.AccountID, search.SuggestionsInput) (search.Suggestions, error) {
	return search.Suggestions{Count: 7}, s.err
}

func (trailService) RetentionDays() int32 { return 30 }

func TestUnitAuditTrailOperations(t *testing.T) {
	ctx := kernel.WithPrincipal(t.Context(), kernel.Principal{AccountID: account})
	id, run, member, session := kernel.NewULID(), kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	full := trail.Entry{Subdomain: "acme", RunStack: "infra", AuditEntry: kernel.AuditEntry{
		ID: id, Action: "run.confirm", EventType: "UPDATE", Actor: kernel.AuditActor{Username: "infraweave", Run: run},
		AffectedResource: kernel.AuditResource{Type: "RUN", ID: "R"},
		RelatedResource:  &kernel.AuditResource{Type: "STACK", ID: "U", Metadata: json.RawMessage(`{"id":"infra","name":"Infra"}`)},
		Body:             json.RawMessage(`{"a":1}`), RemoteIP: "192.0.2.1", IdentityULID: member, SessionID: session, OwnerLogin: "alice",
		OAuthScopes: []string{"read"}, CreatedAt: time.Unix(100, 5),
	}}
	bare := trail.Entry{AuditEntry: kernel.AuditEntry{
		ID: id, Action: "notification.dismiss", EventType: "UPDATE", Actor: kernel.AuditActor{Username: "oidc::alice"},
		AffectedResource: kernel.AuditResource{Type: "NOTIFICATION", ID: "N"}, CreatedAt: time.Unix(100, 0),
	}}
	s := eventshttp.New(eventshttp.Deps{Trail: trailService{entries: []trail.Entry{full, bare}}})
	found, err := s.SearchAuditTrailEntries(ctx, api.SearchAuditTrailEntriesRequestObject{Body: &api.SearchInput{}})
	if err != nil {
		t.Fatal(err)
	}
	page := found.(api.SearchAuditTrailEntries200JSONResponse).Body
	if len(page.Edges) != 2 || page.Edges[0].Cursor != "c" || !page.PageInfo.HasNextPage {
		t.Fatalf("page %+v", page)
	}
	for i, want := range []string{
		`{"action":"run.confirm","actor":{"run":{"id":"` + run.String() + `","stackId":"infra"},"username":"infraweave"},
		"affectedResource":{"metadata":{"id":"R","kind":"AuditTrailRunMetadata","stackId":"infra"},"resourceId":"R","resourceType":"RUN"},
		"body":"{\"a\":1}","createdAt":100,"eventType":"UPDATE","id":"` + id.String() + `","identityUlid":"` + member.String() + `",
		"oauthScopes":["read"],"ownerLogin":"alice","relatedResource":{"metadata":{"id":"infra","kind":"AuditTrailStackMetadata","name":"Infra"},"resourceId":"infra","resourceType":"STACK"},
		"remoteIP":"192.0.2.1","sessionId":"` + session.String() + `","updatedAt":100}`,
		`{"action":"notification.dismiss","actor":{"username":"oidc::alice"},"affectedResource":{"resourceId":"N","resourceType":"NOTIFICATION"},
		"createdAt":100,"eventType":"UPDATE","id":"` + id.String() + `","updatedAt":100}`,
	} {
		answered, err := json.Marshal(page.Edges[i].Node)
		if err != nil {
			t.Fatal(err)
		}
		var got, expected any
		if err := errors.Join(json.Unmarshal(answered, &got), json.Unmarshal([]byte(want), &expected)); err != nil || !reflect.DeepEqual(got, expected) {
			t.Errorf("entry %d answers %s, want %s, %v", i, answered, want, err)
		}
	}
	suggested, err := s.SearchAuditTrailEntriesSuggestions(ctx, api.SearchAuditTrailEntriesSuggestionsRequestObject{Body: &api.SearchSuggestionsInput{}})
	if err != nil || suggested.(api.SearchAuditTrailEntriesSuggestions200JSONResponse).Body.FilteredCount != 7 {
		t.Errorf("suggested %+v, %v", suggested, err)
	}
	days, err := s.AuditTrailRetentionDays(ctx, api.AuditTrailRetentionDaysRequestObject{})
	if err != nil || days.(api.AuditTrailRetentionDays200JSONResponse).Body != 30 {
		t.Errorf("days %+v, %v", days, err)
	}
}

func TestUnitAuditTrailFailures(t *testing.T) {
	s := eventshttp.New(eventshttp.Deps{Trail: trailService{err: errDown}})
	for name, call := range map[string]func(context.Context) error{
		"search": func(ctx context.Context) error {
			_, err := s.SearchAuditTrailEntries(ctx, api.SearchAuditTrailEntriesRequestObject{Body: &api.SearchInput{}})
			return err
		},
		"suggestions": func(ctx context.Context) error {
			_, err := s.SearchAuditTrailEntriesSuggestions(ctx, api.SearchAuditTrailEntriesSuggestionsRequestObject{Body: &api.SearchSuggestionsInput{}})
			return err
		},
	} {
		if p, ok := errors.AsType[*problem.Error](call(t.Context())); !ok || p.Problem.Status != 401 {
			t.Errorf("%s without a caller: %+v", name, p)
		}
		if err := call(kernel.WithPrincipal(t.Context(), kernel.Principal{AccountID: account})); !errors.Is(err, errDown) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
