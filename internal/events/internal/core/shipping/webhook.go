package shipping

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/calling"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
)

// Consumer is the outbox name under which run state changes are kept.
const Consumer = "events.audit-runs"

// eventKind is what X-Infraweave-Event names on an audit webhook's requests.
const eventKind = "audit_trail"

// Calls sends requests to webhooks; *calling.Service is one.
type Calls interface {
	Call(ctx context.Context, ep calling.Endpoint, c calling.Call) calling.Answer
	Record(ctx context.Context, a calling.Attempt) error
	RunPayload(ctx context.Context, event outbox.Event) (json.RawMessage, error)
}

// Hooks reads the accounts' audit webhooks and keeps the run state changes
// for them.
type Hooks interface {
	// AuditEndpoint is account's audit webhook with its secrets,
	// webhooks.ErrNotFound without one.
	AuditEndpoint(ctx context.Context, account kernel.AccountID) (calling.Endpoint, error)
	// WantsRuns reports whether account's audit webhook is on and takes run
	// state changes.
	WantsRuns(ctx context.Context, account kernel.AccountID) (bool, error)
	// KeepRun adds a run's state change, once for each ID.
	KeepRun(ctx context.Context, account kernel.AccountID, item Item) error
}

// WebhookDeps are the audit webhooks'. MaxAttempts is how often an item is
// sent before the webhook goes on to the next.
type WebhookDeps struct {
	Calls       Calls
	Store       Hooks
	Payloads    Payloads
	Events      internalerror.Outbox
	Atomic      func(context.Context, func(context.Context) error) error
	MaxAttempts int
	Log         *slog.Logger
}

// Webhook sends the trail to an account's audit webhook.
type Webhook struct{ d WebhookDeps }

// NewWebhook constructs the audit webhooks on d. Its log defaults to none.
func NewWebhook(d WebhookDeps) *Webhook {
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Webhook{d: d}
}

// Open implements Receiver.
func (w *Webhook) Open(ctx context.Context, l Line) (Outlet, error) {
	ep, err := w.d.Store.AuditEndpoint(ctx, l.Account)
	if errors.Is(err, webhooks.ErrNotFound) {
		return nil, nil //nolint:nilnil // Receiver answers nil for a receiver that is gone
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	if !ep.Enabled || ep.ID != l.Receiver {
		return nil, nil //nolint:nilnil // as above
	}
	return hook{w, ep}, nil
}

type hook struct {
	*Webhook

	ep calling.Endpoint
}

// Batch is 1: a request holds one entry.
func (hook) Batch() int { return 1 }

// Runs is whether the webhook asks for run state changes.
func (h hook) Runs() bool { return h.ep.Runs }

// Send sends the one item of items.
func (h hook) Send(ctx context.Context, items []Item) (Result, error) {
	answer, err := h.send(ctx, h.ep, items[0])
	if err != nil {
		return Result{}, err
	}
	out := Result{Failure: answer.Failure, Wait: answer.After, Hopeless: answer.Unsendable}
	if !answer.Unsendable {
		out.Record = func(ctx context.Context) error { return h.d.Calls.Record(ctx, answer.Attempt) } //nolint:wrapcheck // names the write
	}
	return out, nil
}

func (w *Webhook) send(ctx context.Context, ep calling.Endpoint, item Item) (calling.Answer, error) {
	payloads, err := w.d.Payloads.Of(ctx, ep.Account, []Item{item})
	if err != nil {
		return calling.Answer{}, err
	}
	body, err := encode(payloads[0])
	if err != nil {
		return calling.Answer{}, err
	}
	return w.d.Calls.Call(ctx, ep, calling.Call{Delivery: item.ID, Kind: eventKind, Body: body}), nil
}

// Failed gives the item up at the last attempt, and reports it. The report
// concerns a delivery, so no notification policy sends it on.
func (h hook) Failed(ctx context.Context, items []Item, attempts int, r Result) (Next, error) {
	if attempts < h.d.MaxAttempts && !r.Hopeless {
		return Retry, nil
	}
	what := runChanged
	if e := items[0].Entry; e != nil {
		what = e.Action
	}
	return Skip, internalerror.Append(ctx, h.d.Events, internalerror.Report{Account: h.ep.Account, Document: internalerror.Document{ //nolint:wrapcheck // names the failure
		Error: "An audit trail entry was not delivered to the audit webhook.", Code: "audit_webhook.given_up", Cause: internalerror.Delivery,
		Message: fmt.Sprintf("The entry %s, %s, failed %d times and was given up. The last failure: %s.", items[0].ID, what, attempts, r.Failure),
	}})
}

// Verify sends e, which ch would record, to the endpoint of ch, and answers
// why it did not take it, as a *webhooks.Unverified.
func (w *Webhook) Verify(ctx context.Context, ch webhooks.AuditChange, e kernel.AuditEntry) error {
	ep, err := w.d.Store.AuditEndpoint(ctx, ch.Account)
	if err != nil && !errors.Is(err, webhooks.ErrNotFound) {
		return err //nolint:wrapcheck // the store names the read
	}
	ep.ID, ep.Account, ep.URL = ch.ID, ch.Account, ch.Endpoint
	if ch.Secret != nil {
		ep.Secret = ch.Secret
	}
	ep.Headers = webhooks.Merge(ep.Headers, ch.Headers)
	answer, err := w.send(ctx, ep, Item{ID: e.ID, At: e.CreatedAt, Entry: &e})
	if err != nil {
		return err
	}
	if answer.Failure != nil {
		return &webhooks.Unverified{Why: answer.Failure.Error()}
	}
	return nil
}

// Farewell answers what sends one entry to account's audit webhook as it is
// now.
func (w *Webhook) Farewell(ctx context.Context, account kernel.AccountID) (func(context.Context, kernel.AuditEntry), error) {
	ep, err := w.d.Store.AuditEndpoint(ctx, account)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	return func(ctx context.Context, e kernel.AuditEntry) {
		answer, err := w.send(ctx, ep, Item{ID: e.ID, At: e.CreatedAt, Entry: &e})
		if err == nil && !answer.Unsendable {
			err = w.d.Atomic(ctx, func(ctx context.Context) error { return w.d.Calls.Record(ctx, answer.Attempt) }) //nolint:wrapcheck // names the write
		}
		if err = errors.Join(err, answer.Failure); err != nil {
			w.d.Log.InfoContext(ctx, "an audit webhook's last entry was not delivered", "account", account, "webhook", ep.ID, "error", err)
		}
	}, nil
}

// Changed keeps the state change event tells of for a webhook that takes
// them. Keeping it twice changes nothing.
func (w *Webhook) Changed(ctx context.Context, event outbox.Event) error {
	account := kernel.AccountID{ULID: event.Account}
	wanted, err := w.d.Store.WantsRuns(ctx, account)
	if err != nil || !wanted {
		return err //nolint:wrapcheck // the store names the read
	}
	payload, err := w.d.Calls.RunPayload(ctx, event)
	if err != nil {
		return err //nolint:wrapcheck // names the read
	}
	return w.d.Store.KeepRun(ctx, account, Item{ID: event.ID, At: event.OccurredAt, Run: payload}) //nolint:wrapcheck // the store names the write
}

var (
	_ Receiver               = (*Webhook)(nil)
	_ webhooks.AuditShipping = (*Webhook)(nil)
	_ Calls                  = (*calling.Service)(nil)
)
