package audit_test

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
)

func TestUnitADraftIsTheEntryAndRecordsNothing(t *testing.T) {
	p := kernel.Principal{AccountID: kernel.NewAccountID(), ActorID: kernel.NewULID(), Source: "oidc", Identity: "alice"}
	on := audit.Resource("STACK", kernel.NewULID(), "web", "Web")
	// No transaction is on the context, which Record would refuse.
	e, err := audit.Draft(t.Context(), p, audit.StackUpdate, on)
	if err != nil || e.ID.IsZero() || e.CreatedAt.IsZero() || e.Action != audit.StackUpdate || e.EventType != "UPDATE" || e.Actor.Username != "oidc::alice" ||
		e.AccountID != p.AccountID.ULID || e.AffectedResource.Type != "STACK" {
		t.Errorf("drafted %+v, %v", e, err)
	}
	if _, err := audit.Draft(t.Context(), kernel.Principal{AccountID: p.AccountID}, audit.StackUpdate, on); !errors.Is(err, audit.ErrEntry) {
		t.Errorf("nobody's draft = %v", err)
	}
	if _, err := audit.Draft(t.Context(), p, "stack.paint", on); !errors.Is(err, audit.ErrEntry) {
		t.Errorf("a draft of an unknown action = %v", err)
	}
}
