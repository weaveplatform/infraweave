package internalerror_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
)

type appended struct {
	events []outbox.Event
	err    error
}

func (a *appended) Append(_ context.Context, ev outbox.Event) (outbox.Event, error) {
	a.events = append(a.events, ev)
	return ev, a.err
}

func TestUnitAppendWritesADocumentItsSchemaAccepts(t *testing.T) {
	kinds := outbox.NewKinds()
	if err := internalerror.Register(kinds); err != nil {
		t.Fatal(err)
	}
	account, stack, space, run := kernel.AccountID{ULID: kernel.NewULID()}, kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	at := time.Date(2026, 12, 27, 9, 0, 0, 1, time.UTC)
	out := &appended{}
	if err := internalerror.Append(t.Context(), out, internalerror.Report{Account: account, Space: space, At: at, Document: internalerror.Document{
		Error: "The role was refused.", Message: "AccessDenied: not authorized", Severity: internalerror.Warning, Code: "cloud.assume",
		Component: internalerror.Component{Kind: internalerror.Stack, ID: stack}, Cause: internalerror.Integration, Run: &run,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := internalerror.Append(t.Context(), out, internalerror.Report{Account: account, Document: internalerror.Document{
		Error: "x", Code: "x", Cause: internalerror.Delivery,
	}}); err != nil {
		t.Fatal(err)
	}
	for _, ev := range out.events {
		if err := kinds.Validate(ev.Kind, ev.SchemaVersion, ev.Document); err != nil {
			t.Error(err)
		}
	}
	first, second := out.events[0], out.events[1]
	if first.Account != account.ULID || first.Space != space.String() || first.OccurredAt != at ||
		first.Subject != (outbox.Subject{Kind: "stack", ID: stack.String()}) {
		t.Errorf("event %+v", first)
	}
	var doc internalerror.Document
	if err := json.Unmarshal(second.Document, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Severity != internalerror.Error || doc.Component != (internalerror.Component{Kind: internalerror.Account, ID: account.ULID}) || second.Space != "" {
		t.Errorf("a report that names no component or severity: %+v on space %q", doc, second.Space)
	}
}

func TestUnitAppendNamesWhatItCouldNotReport(t *testing.T) {
	r := internalerror.Report{Account: kernel.AccountID{ULID: kernel.NewULID()}, Document: internalerror.Document{Error: "x", Code: "vcs.check", Cause: internalerror.Integration}}
	if err := internalerror.Append(t.Context(), nil, r); !errors.Is(err, internalerror.ErrNoOutbox) {
		t.Errorf("no outbox: %v", err)
	}
	if err := internalerror.Append(t.Context(), &appended{err: outbox.ErrNoTransaction}, r); !errors.Is(err, outbox.ErrNoTransaction) {
		t.Errorf("failed append: %v", err)
	}
}

func TestUnitErrorsOfNotifyingStayInTheInbox(t *testing.T) {
	for cause, want := range map[internalerror.Cause]bool{
		internalerror.Integration: false, internalerror.Policy: false, internalerror.Delivery: true, internalerror.NotificationPolicy: true,
	} {
		if got := cause.InboxOnly(); got != want {
			t.Errorf("%s inbox only: %v, want %v", cause, got, want)
		}
	}
}
