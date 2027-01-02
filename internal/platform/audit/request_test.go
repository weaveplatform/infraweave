package audit

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

func TestUnitEntriesTakeTheRequest(t *testing.T) {
	type body struct {
		Note string `json:"note"`
	}
	asked := WithRequest(t.Context(), "StackLock", &body{"moving"}, "192.0.2.10")
	chat := WithDetails(WithDetails(t.Context(), map[string]string{"system": "SLACK"}), map[string]string{"userID": "U1"})
	for name, tc := range map[string]struct {
		in         kernel.AuditEntry
		details    bool
		body, addr string
	}{
		"its own operation":        {kernel.AuditEntry{Action: StackLock}, false, `{"note":"moving"}`, "192.0.2.10"},
		"another operation":        {kernel.AuditEntry{Action: StackUnlock}, false, "", "192.0.2.10"},
		"a body and address given": {kernel.AuditEntry{Action: StackLock, Body: []byte(`{}`), RemoteIP: "::1"}, false, `{}`, "::1"},
		"details":                  {kernel.AuditEntry{Action: RunConfirm}, true, `{"system":"SLACK","userID":"U1"}`, ""},
		"details beside a body": {
			kernel.AuditEntry{Action: RunConfirm, Body: []byte(`{"note":"ok"}`)},
			true,
			`{"note":"ok","system":"SLACK","userID":"U1"}`, "",
		},
	} {
		ctx := asked
		if tc.details {
			ctx = chat
		}
		if err := complete(ctx, &tc.in); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if its := tc.in.Action == StackLock; its != (tc.in.Operation == "stackLock") {
			t.Errorf("%s: the entry is of the operation %q", name, tc.in.Operation)
		}
		if string(tc.in.Body) != tc.body || tc.in.RemoteIP != tc.addr {
			t.Errorf("%s: the entry has %s from %q, want %s from %q", name, tc.in.Body, tc.in.RemoteIP, tc.body, tc.addr)
		}
	}
	for name, e := range map[string]kernel.AuditEntry{
		"a body that is no JSON value": {Action: StackLock},
		"a body that is no object":     {Action: RunConfirm, Body: []byte(`[]`)},
	} {
		ctx := WithDetails(WithRequest(t.Context(), "StackLock", make(chan int), ""), map[string]string{"system": "SLACK"})
		if err := complete(ctx, &e); !errors.Is(err, ErrEntry) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitEntriesTakeTheSession(t *testing.T) {
	p := kernel.Principal{
		Kind: kernel.PrincipalAPIKey, AccountID: kernel.NewAccountID(), MemberID: kernel.MemberID{ULID: kernel.NewULID()},
		SessionID: kernel.NewULID(), Login: "octo", Source: "api", Identity: "01KEY", Scopes: []string{"read"},
	}
	ctx := kernel.WithPrincipal(t.Context(), p)
	its := kernel.AuditEntry{AccountID: p.AccountID.ULID, Actor: ActorOf(p)}
	another := kernel.AuditEntry{AccountID: p.AccountID.ULID, Actor: kernel.AuditActor{Username: "slack::U1"}}
	elsewhere := kernel.AuditEntry{AccountID: kernel.NewULID(), Actor: ActorOf(p)}
	for _, e := range []*kernel.AuditEntry{&its, &another, &elsewhere} {
		if err := complete(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if its.SessionID != p.SessionID || its.OwnerLogin != "octo" || len(its.OAuthScopes) != 1 {
		t.Errorf("the caller's entry = %+v", its)
	}
	for _, e := range []kernel.AuditEntry{another, elsewhere} {
		if !e.SessionID.IsZero() || e.OwnerLogin != "" || e.OAuthScopes != nil {
			t.Errorf("an entry of another actor or account = %+v", e)
		}
	}
}

func TestUnitChangeKnowsItsAction(t *testing.T) {
	p := kernel.Principal{AccountID: kernel.AccountID{ULID: kernel.NewULID()}, Source: "github", Identity: "octo"}
	on := Resource("", kernel.NewULID(), "infra", "Infra")
	if string(on.Metadata) != `{"id":"infra","name":"Infra"}` {
		t.Errorf("the resource's metadata is %s", on.Metadata)
	}
	if err := Change(t.Context(), p, "stack.paint", on); !errors.Is(err, ErrEntry) {
		t.Errorf("an action no operation has: %v", err)
	}
	// The entry is complete, so it gets as far as the missing transaction.
	if err := Change(t.Context(), p, StackLock, on, Resource("SPACE", kernel.NewULID(), "root", "root")); !errors.Is(err, ErrNoTransaction) {
		t.Errorf("a change outside a transaction: %v", err)
	}
}
