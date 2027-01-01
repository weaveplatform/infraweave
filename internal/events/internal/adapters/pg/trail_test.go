package pg_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/trail"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/sql/search/searchtest"
)

func audited(account kernel.AccountID, action string, at time.Time) kernel.AuditEntry {
	return kernel.AuditEntry{
		AccountID: account.ULID, Actor: kernel.AuditActor{Username: "oidc::alice"}, Action: action, EventType: "UPDATE",
		AffectedResource: kernel.AuditResource{Type: "STACK", ID: kernel.NewULID().String(), Metadata: json.RawMessage(`{"id":"infra","name":"Infra"}`)},
		CreatedAt:        at,
	}
}

func (f *fixture) audit(t *testing.T, entries ...kernel.AuditEntry) {
	t.Helper()
	if err := f.atomic(t, func(ctx context.Context) error {
		for _, e := range entries {
			if _, err := audit.Record(ctx, e); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) actions(t *testing.T, account kernel.AccountID, in search.Input) []string {
	t.Helper()
	got, err := f.store.SearchTrail(t.Context(), account, in)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(got.Edges))
	for _, e := range got.Edges {
		out = append(out, e.Node.Action)
	}
	return out
}

func TestAccAuditSearchPagesWhileEntriesArrive(t *testing.T) {
	f, account := open(t), kernel.NewAccountID()
	for i := range 120 {
		f.audit(t, audited(account, fmt.Sprintf("a%03d", i), then.Add(time.Duration(i)*time.Second)))
	}
	var sizes []int
	var all []string
	in := search.Input{First: new(trail.PageSize)}
	for {
		page, err := f.store.SearchTrail(t.Context(), account, in)
		if err != nil {
			t.Fatal(err)
		}
		sizes = append(sizes, len(page.Edges))
		for _, e := range page.Edges {
			all = append(all, e.Node.Action)
		}
		if !page.HasNext {
			break
		}
		in.After = page.End
		f.audit(t, audited(account, "late", then.Add(time.Hour)))
	}
	if !slices.Equal(sizes, []int{50, 50, 20}) || all[0] != "a119" || all[119] != "a000" || slices.Contains(all, "late") {
		t.Errorf("pages of %v from %s to %s", sizes, all[0], all[len(all)-1])
	}
}

func TestAccAuditSearchFilters(t *testing.T) {
	f, account := open(t), kernel.NewAccountID()
	run := audited(account, "run.confirm", then.Add(time.Hour))
	run.Actor, run.EventType = kernel.AuditActor{Username: "infraweave", Run: kernel.NewULID(), Stack: kernel.NewULID()}, "CREATE"
	run.AffectedResource = kernel.AuditResource{Type: "RUN", ID: "01RUN"}
	run.RelatedResource = &kernel.AuditResource{Type: "STACK", ID: "01STACK", Metadata: json.RawMessage(`{"id":"infra"}`)}
	run.Body, run.RemoteIP = json.RawMessage(`{"a": 1}`), "192.0.2.1"
	f.audit(t, audited(account, "stack.update", then), run, audited(kernel.NewAccountID(), "stack.delete", then))

	values := func(v ...string) search.Constraint { return search.Constraint{StringEquals: v} }
	both := []string{"run.confirm", "stack.update"}
	for name, c := range map[string]struct {
		where []search.Predicate
		want  []string
	}{
		"nothing":          {nil, both},
		"action":           {[]search.Predicate{{Field: "action", Constraint: values("stack.update")}}, both[1:]},
		"username":         {[]search.Predicate{{Field: "username", Constraint: values("infraweave")}}, both[:1]},
		"event type":       {[]search.Predicate{{Field: "event_type", Constraint: search.Constraint{EnumEquals: []string{"CREATE"}}}}, both[:1]},
		"affected type":    {[]search.Predicate{{Field: "affected_resource_type", Constraint: values("STACK")}}, both[1:]},
		"affected API ID":  {[]search.Predicate{{Field: "affected_resource_id", Constraint: values("infra")}}, both[1:]},
		"affected ULID":    {[]search.Predicate{{Field: "affected_resource_id", Constraint: values("01RUN")}}, both[:1]},
		"related type":     {[]search.Predicate{{Field: "related_resource_type", Constraint: values("STACK")}}, both[:1]},
		"related ID":       {[]search.Predicate{{Field: "related_resource_id", Constraint: values("infra")}}, both[:1]},
		"time":             {[]search.Predicate{{Field: "createdAt", Constraint: search.Constraint{TimeInRange: &search.TimeRange{Start: new(int32(then.Unix())), End: new(int32(then.Unix()))}}}}, both[1:]},
		"two that agree":   {[]search.Predicate{{Field: "username", Constraint: values("infraweave")}, {Field: "action", Constraint: values("run.confirm")}}, both[:1]},
		"two that exclude": {[]search.Predicate{{Field: "username", Constraint: values("infraweave")}, {Field: "action", Constraint: values("stack.update")}}, nil},
	} {
		if got := f.actions(t, account, search.Input{Predicates: c.where}); !slices.Equal(got, c.want) {
			t.Errorf("%s finds %q, want %q", name, got, c.want)
		}
	}
	got, err := f.store.SearchTrail(t.Context(), account, search.Input{})
	if err != nil {
		t.Fatal(err)
	}
	if e := got.Edges[0].Node; e.Actor != run.Actor || e.RelatedResource == nil || e.RelatedResource.ID != "01STACK" || e.RemoteIP != "192.0.2.1" || string(e.Body) != `{"a": 1}` {
		t.Errorf("the run's entry reads back as %+v", e)
	}
	suggested, err := f.store.SuggestTrail(t.Context(), account, search.SuggestionsInput{Fields: []string{"action"}})
	if err != nil || suggested.Count != 2 {
		t.Errorf("suggested %+v, %v", suggested, err)
	}
}

func TestAccAuditRetention(t *testing.T) {
	f, account, organization := open(t), kernel.NewAccountID(), kernel.NewOrganizationID()
	const kept = 30 * trail.Day
	now := then.Add(kept)
	if err := f.atomic(t, func(ctx context.Context) error {
		for action, at := range map[string]time.Time{"old": then.Add(-time.Second), "young": then.Add(time.Second)} {
			if _, err := audit.Record(ctx, audited(account, action, at)); err != nil {
				return err
			}
			if _, err := audit.RecordOrganization(ctx, kernel.OrganizationAuditEntry{
				OrganizationID: organization, ActorKind: kernel.PrincipalUser, ActorID: "alice", Action: action, EventType: "UPDATE",
				AffectedResource: kernel.AuditResource{Type: "ORGANIZATION", ID: "acme"}, CreatedAt: at,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := trail.New(trail.Deps{Store: f.store, Retention: kept, Now: func() time.Time { return now }}).Prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.actions(t, account, search.Input{}); !slices.Equal(got, []string{"young"}) {
		t.Errorf("the account keeps %q", got)
	}
	var left []string
	if err := f.pool.QueryRow(t.Context(), `SELECT array_agg(action) FROM organization_audit_trail_entries WHERE organization_id = $1`, organization).
		Scan(&left); err != nil ||
		!slices.Equal(left, []string{"young"}) {
		t.Errorf("the organization keeps %q, %v", left, err)
	}
}

// FuzzAuditSearch: no value a caller sends reaches the query's text.
func FuzzAuditSearch(f *testing.F) {
	entity, scope := pg.TrailSearch()
	searchtest.FuzzCompile(f, entity, scope)
}
