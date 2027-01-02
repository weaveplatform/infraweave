package webhooks

import (
	"context"
	"errors"
	"slices"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
)

// AuditStore keeps the accounts' audit webhooks and where each has come to
// in the trail. Its writes join the caller's transaction.
type AuditStore interface {
	// AuditWebhook reads account's audit webhook, ErrNotFound without one.
	// With Update it holds the account's webhook also when there is none, so
	// that two callers do not both create one.
	AuditWebhook(ctx context.Context, account kernel.AccountID, lock Lock) (Webhook, error)
	// StartAudit ships to w from the next entry of the transaction on.
	StartAudit(ctx context.Context, w Webhook) error
	// StopAudit ships nothing more to w, and drops what waited for it.
	StopAudit(ctx context.Context, w Webhook) error
	// RetryAudit sends the entry w waits for at once, as its first attempt.
	RetryAudit(ctx context.Context, w Webhook) error
}

// AuditShipping sends single entries to an audit webhook.
type AuditShipping interface {
	// Verify sends e to the endpoint ch would save, and answers *Unverified
	// when it does not take it.
	Verify(ctx context.Context, ch AuditChange, e kernel.AuditEntry) error
	// Farewell reads account's webhook as it is now, and answers what sends
	// an entry there after it has changed. An entry that does not arrive is
	// not sent again.
	Farewell(ctx context.Context, account kernel.AccountID) (func(context.Context, kernel.AuditEntry), error)
}

// AuditChange is what a caller saves, with the ID of the webhook it is for.
// A nil Secret keeps the one stored, and Headers are added to those stored.
type AuditChange struct {
	Account  kernel.AccountID
	ID       kernel.ULID
	Endpoint string
	Secret   *crypt.Value
	Headers  []Header
}

// Unverified is an endpoint that did not take the entry sent to try it.
type Unverified struct{ Why string }

func (u *Unverified) Error() string { return "the endpoint did not accept a test delivery: " + u.Why }

// AuditInput is what a caller sets on the audit webhook. A Secret that is nil
// or empty keeps the one stored, and Headers are added to those stored.
type AuditInput struct {
	Endpoint             string
	Enabled, Retry, Runs bool
	Secret               *string
	Headers              []Header
}

// Merge is stored with each of set added, or in the place of the one with its
// name.
func Merge(stored, set []Header) []Header {
	out := slices.Clone(stored)
	for _, h := range set {
		if i := slices.IndexFunc(out, func(o Header) bool { return o.Name == h.Name }); i >= 0 {
			out[i] = h
		} else {
			out = append(out, h)
		}
	}
	return out
}

// Audit reads account's audit webhook.
func (s *Service) Audit(ctx context.Context, account kernel.AccountID) (Webhook, error) {
	return s.d.Audit.AuditWebhook(ctx, account, NoLock) //nolint:wrapcheck // the store names the read
}

// SetAudit creates p's account's audit webhook or replaces its settings. One
// that is enabled has to take the entry of this change first, which is sent
// before anything is saved.
//
// ref: decision 0015 § "Audit trail"
func (s *Service) SetAudit(ctx context.Context, p kernel.Principal, in AuditInput) (Webhook, error) {
	if err := errors.Join(refuse(checkSending(in.Endpoint, in.Secret)), checkHeaders(in.Headers)); err != nil {
		return Webhook{}, err
	}
	seen, err := s.Audit(ctx, p.AccountID)
	switch {
	case errors.Is(err, ErrNotFound):
		seen = Webhook{ID: kernel.NewULID(), Account: p.AccountID}
	case err != nil:
		return Webhook{}, err
	}
	if in.Enabled {
		draft, err := audit.Draft(ctx, p, audit.AuditTrailWebhookSet, auditResource(seen))
		if err != nil {
			return Webhook{}, err //nolint:wrapcheck // names the entry
		}
		ch := AuditChange{Account: p.AccountID, ID: seen.ID, Endpoint: in.Endpoint, Secret: secret(in.Secret), Headers: in.Headers}
		if err := s.d.Shipping.Verify(ctx, ch, draft); err != nil {
			return Webhook{}, err //nolint:wrapcheck // *Unverified is the answer
		}
	}
	return s.changeAudit(ctx, p, audit.AuditTrailWebhookSet, func(ctx context.Context, w *Webhook) error {
		created, was := w.ID.IsZero(), w.Enabled
		if created {
			w.ID, w.Account, w.CreatedAt, w.Headers, w.Labels = seen.ID, p.AccountID, s.d.Now(), []string{}, []string{}
		}
		w.Endpoint, w.Enabled, w.Retry, w.Runs, w.Audit = in.Endpoint, in.Enabled, in.Retry, in.Runs, true
		write := s.d.Store.WriteWebhook
		if created {
			write = s.d.Store.CreateWebhook
		}
		if err := write(ctx, *w, secret(in.Secret)); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if err := s.setHeaders(ctx, w, in.Headers); err != nil {
			return err
		}
		switch {
		case w.Enabled && !was:
			return s.d.Audit.StartAudit(ctx, *w) //nolint:wrapcheck // the store names the write
		case !w.Enabled:
			return s.d.Audit.StopAudit(ctx, *w) //nolint:wrapcheck // as above
		}
		return s.d.Audit.RetryAudit(ctx, *w) //nolint:wrapcheck // as above
	}, true)
}

// DeleteAudit deletes p's account's audit webhook and answers it as it was.
func (s *Service) DeleteAudit(ctx context.Context, p kernel.Principal) (Webhook, error) {
	return s.changeAudit(ctx, p, audit.AuditTrailWebhookDelete, func(ctx context.Context, w *Webhook) error {
		if err := s.d.Audit.StopAudit(ctx, *w); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.d.Store.DeleteWebhook(ctx, w.Account, w.ID) //nolint:wrapcheck // as above
	}, false)
}

// SetAuditHeaders adds headers to p's account's audit webhook, or replaces
// the values of those it has.
func (s *Service) SetAuditHeaders(ctx context.Context, p kernel.Principal, headers []Header) (Webhook, error) {
	if err := checkHeaders(headers); err != nil {
		return Webhook{}, err
	}
	if len(headers) == 0 {
		return s.Audit(ctx, p.AccountID)
	}
	return s.changeAudit(ctx, p, audit.AuditTrailWebhookSetHeaders, func(ctx context.Context, w *Webhook) error {
		if err := s.setHeaders(ctx, w, headers); err != nil {
			return err
		}
		return s.d.Audit.RetryAudit(ctx, *w) //nolint:wrapcheck // the store names the write
	}, false)
}

// DeleteAuditHeaders removes the headers names from p's account's audit
// webhook. When it has none of them nothing changes.
func (s *Service) DeleteAuditHeaders(ctx context.Context, p kernel.Principal, names []string) (Webhook, error) {
	w, err := s.changeAudit(ctx, p, audit.AuditTrailWebhookDeleteHeaders, func(ctx context.Context, w *Webhook) error {
		removed, err := s.d.Store.DeleteWebhookHeaders(ctx, *w, names)
		if err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if len(removed) == 0 {
			return errUnchanged
		}
		w.Headers = slices.DeleteFunc(slices.Clone(w.Headers), func(name string) bool { return slices.Contains(removed, name) })
		return s.d.Audit.RetryAudit(ctx, *w) //nolint:wrapcheck // as above
	}, false)
	if errors.Is(err, errUnchanged) {
		return s.Audit(ctx, p.AccountID)
	}
	return w, err
}

func (s *Service) setHeaders(ctx context.Context, w *Webhook, headers []Header) error {
	if len(headers) == 0 {
		return nil
	}
	names := slices.Clone(w.Headers)
	for _, h := range headers {
		names = append(names, h.Name)
	}
	w.Headers = Labels(names)
	return s.d.Store.SetWebhookHeaders(ctx, *w, headers) //nolint:wrapcheck // the store names the write
}

// changeAudit runs write on p's account's audit webhook and records action.
// With create, write gets a zero Webhook when there is none. The entry of a
// change that leaves an enabled webhook without deliveries is sent to it
// once the change is made, since the trail no longer ships there.
func (s *Service) changeAudit(ctx context.Context, p kernel.Principal, action string, write func(context.Context, *Webhook) error, create bool) (Webhook, error) {
	var w Webhook
	var entry kernel.AuditEntry
	var farewell func(context.Context, kernel.AuditEntry)
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		var err error
		farewell = nil
		if w, err = s.d.Audit.AuditWebhook(ctx, p.AccountID, Update); err != nil && (!create || !errors.Is(err, ErrNotFound)) {
			return err //nolint:wrapcheck // the store names the read
		}
		was := w.Enabled
		if was {
			if farewell, err = s.d.Shipping.Farewell(ctx, p.AccountID); err != nil {
				return err //nolint:wrapcheck // names the read
			}
		}
		w.Version++
		w.UpdatedAt = s.d.Now()
		if err := write(ctx, &w); err != nil {
			return err
		}
		if was && w.Enabled && action != audit.AuditTrailWebhookDelete {
			farewell = nil
		}
		entry, err = audit.Enter(ctx, p, action, auditResource(w))
		return err //nolint:wrapcheck // names the entry
	})
	if err == nil && farewell != nil {
		farewell(ctx, entry)
	}
	return w, err
}

func auditResource(w Webhook) kernel.AuditResource {
	return audit.Described(OwnedResourceType, w.ID, map[string]string{"id": w.ID.String()})
}
