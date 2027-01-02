package webhooks_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// auditTx takes the audit entries a change records.
type auditTx struct {
	pgx.Tx
	f *auditFixture
}

func (t auditTx) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	for _, a := range args {
		if action, ok := a.(string); ok && strings.HasPrefix(action, "audit_trail_webhook.") {
			t.f.recorded = append(t.f.recorded, action)
		}
	}
	return pgconn.CommandTag{}, nil
}
func (auditTx) Commit(context.Context) error   { return nil }
func (auditTx) Rollback(context.Context) error { return nil }

func (f *auditFixture) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) {
	return auditTx{f: f}, nil
}

// auditFixture is an account with at most one audit webhook. did is what
// became of its place in the trail.
type auditFixture struct {
	*webhooks.Service
	*store

	recorded []string
	did      []string
	verified []webhooks.AuditChange
	refuse   error
	farewell []string
}

func newAudit() *auditFixture {
	f := &auditFixture{store: &store{hooks: map[string]webhooks.Webhook{}, secrets: map[string]string{}}}
	f.Service = webhooks.New(webhooks.Deps{
		Store: f.store, Audit: f, Shipping: f, Now: func() time.Time { return then },
		Atomic: func(ctx context.Context, run func(context.Context) error) error {
			return tx.Do(ctx, f, tx.Options{}, run)
		},
	})
	return f
}

func (f *auditFixture) AuditWebhook(context.Context, kernel.AccountID, webhooks.Lock) (webhooks.Webhook, error) {
	for _, w := range f.hooks {
		return w, f.err("read")
	}
	return webhooks.Webhook{}, errors.Join(webhooks.ErrNotFound, f.err("read"))
}

func (f *auditFixture) StartAudit(context.Context, webhooks.Webhook) error {
	f.did = append(f.did, "start")
	return f.err("start")
}

func (f *auditFixture) StopAudit(context.Context, webhooks.Webhook) error {
	f.did = append(f.did, "stop")
	return f.err("stop")
}

func (f *auditFixture) RetryAudit(context.Context, webhooks.Webhook) error {
	f.did = append(f.did, "retry")
	return f.err("retry")
}

func (f *auditFixture) Verify(_ context.Context, ch webhooks.AuditChange, e kernel.AuditEntry) error {
	if e.Action != "audit_trail_webhook.set" || e.ID.IsZero() {
		return errDown
	}
	f.verified = append(f.verified, ch)
	return f.refuse
}

func (f *auditFixture) Farewell(context.Context, kernel.AccountID) (func(context.Context, kernel.AuditEntry), error) {
	return func(_ context.Context, e kernel.AuditEntry) { f.farewell = append(f.farewell, e.Action) }, f.err("farewell")
}

func auditInput() webhooks.AuditInput {
	secret := "a-long-signing-secret"
	return webhooks.AuditInput{Endpoint: "https://hooks.example.com", Enabled: true, Runs: true, Secret: &secret, Headers: headers("X-A", "1")}
}

func TestUnitTheAuditWebhookFromItsFirstSettingToItsDelete(t *testing.T) {
	f := newAudit()
	first, err := f.SetAudit(t.Context(), caller, auditInput())
	if err != nil {
		t.Fatal(err)
	}
	if !first.Audit || !first.Runs || !first.Enabled || first.Version != 1 || !slices.Equal(first.Headers, []string{"X-A"}) ||
		f.secrets[first.ID.String()] != "a-long-signing-secret" {
		t.Errorf("created %+v with the secret %q", first, f.secrets[first.ID.String()])
	}
	if len(f.verified) != 1 || f.verified[0].ID != first.ID || f.verified[0].Secret == nil || len(f.verified[0].Headers) != 1 {
		t.Errorf("verified %+v", f.verified)
	}
	in := auditInput()
	in.Endpoint, in.Secret, in.Headers, in.Runs = "https://other.example.com", nil, nil, false
	second, err := f.SetAudit(t.Context(), caller, in)
	if err != nil || second.ID != first.ID || second.Endpoint != in.Endpoint || second.Runs || second.Version != 2 || !slices.Equal(second.Headers, first.Headers) {
		t.Errorf("changed it to %+v, %v", second, err)
	}
	if len(f.farewell) != 0 {
		t.Errorf("said farewell with %v", f.farewell)
	}
	in.Enabled = false
	if _, err := f.SetAudit(t.Context(), caller, in); err != nil || len(f.verified) != 2 || !slices.Equal(f.farewell, []string{"audit_trail_webhook.set"}) {
		t.Errorf("verified %d times, farewell %v, %v", len(f.verified), f.farewell, err)
	}
	if got, err := f.Service.Audit(t.Context(), caller.AccountID); err != nil || got.Enabled {
		t.Errorf("read %+v, %v", got, err)
	}
	if _, err := f.SetAudit(t.Context(), caller, auditInput()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.DeleteAudit(t.Context(), caller); err != nil || len(f.hooks) != 0 || len(f.farewell) != 2 || f.farewell[1] != "audit_trail_webhook.delete" {
		t.Errorf("left %d, farewell %v, %v", len(f.hooks), f.farewell, err)
	}
	if want := []string{"start", "retry", "stop", "start", "stop"}; !slices.Equal(f.did, want) {
		t.Errorf("the trail's place did %v, want %v", f.did, want)
	}
	set := "audit_trail_webhook.set"
	if want := []string{set, set, set, set, "audit_trail_webhook.delete"}; !slices.Equal(f.recorded, want) {
		t.Errorf("recorded %v, want %v", f.recorded, want)
	}
}

func TestUnitAnAuditWebhookThatIsNotVerifiedIsNotSaved(t *testing.T) {
	f := newAudit()
	f.refuse = &webhooks.Unverified{Why: "HTTP 404"}
	_, err := f.SetAudit(t.Context(), caller, auditInput())
	if got, ok := errors.AsType[*webhooks.Unverified](err); !ok || !strings.Contains(got.Error(), "HTTP 404") || len(f.hooks) != 0 || len(f.recorded) != 0 {
		t.Errorf("%v, kept %d, recorded %v", err, len(f.hooks), f.recorded)
	}
	for name, change := range map[string]func(*webhooks.AuditInput){
		"no URL":     func(in *webhooks.AuditInput) { in.Endpoint = "nowhere" },
		"bad header": func(in *webhooks.AuditInput) { in.Headers = headers("X A", "1") },
	} {
		in := auditInput()
		change(&in)
		if _, err := newAudit().SetAudit(t.Context(), caller, in); !isInvalid(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func isInvalid(err error) bool {
	_, ok := errors.AsType[*kernel.Invalid](err)
	return ok
}

func TestUnitAuditHeaders(t *testing.T) {
	f := newAudit()
	if _, err := f.SetAuditHeaders(t.Context(), caller, headers("X-B", "2")); !errors.Is(err, webhooks.ErrNotFound) {
		t.Errorf("without a webhook: %v", err)
	}
	if _, err := f.SetAudit(t.Context(), caller, auditInput()); err != nil {
		t.Fatal(err)
	}
	w, err := f.SetAuditHeaders(t.Context(), caller, headers("X-B", "2"))
	if err != nil || !slices.Equal(w.Headers, []string{"X-A", "X-B"}) {
		t.Errorf("set %v, %v", w.Headers, err)
	}
	// Nothing to set or to remove records nothing.
	before := len(f.recorded)
	if _, err := f.SetAuditHeaders(t.Context(), caller, nil); err != nil {
		t.Error(err)
	}
	if _, err := f.DeleteAuditHeaders(t.Context(), caller, []string{"X-None"}); err != nil {
		t.Error(err)
	}
	if len(f.recorded) != before {
		t.Errorf("recorded %v", f.recorded)
	}
	if _, err := f.SetAuditHeaders(t.Context(), caller, headers("X B", "2")); !isInvalid(err) {
		t.Errorf("a name with a space: %v", err)
	}
	f.hooks = map[string]webhooks.Webhook{w.ID.String(): w}
	if w, err = f.DeleteAuditHeaders(t.Context(), caller, []string{"X-A"}); err != nil || !slices.Equal(w.Headers, []string{"X-B"}) {
		t.Errorf("left %v, %v", w.Headers, err)
	}
	if got := f.did[len(f.did)-1]; got != "retry" {
		t.Errorf("a change of headers did %s", got)
	}
}

func TestUnitAuditSettingsReportWhatFails(t *testing.T) {
	set := func(f *auditFixture) error { _, err := f.SetAudit(t.Context(), caller, auditInput()); return err }
	for step, call := range map[string]func(*auditFixture) error{
		"read": set, "write": set, "retry": set, "headers": set, "farewell": set,
		"delete": func(f *auditFixture) error { _, err := f.DeleteAudit(t.Context(), caller); return err },
		"stop":   func(f *auditFixture) error { _, err := f.DeleteAudit(t.Context(), caller); return err },
	} {
		f := newAudit()
		if err := set(f); err != nil {
			t.Fatal(err)
		}
		f.fail = step
		if err := call(f); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", step, err)
		}
	}
	f := newAudit()
	if err := set(f); err != nil {
		t.Fatal(err)
	}
	f.fail = "headers"
	if _, err := f.SetAuditHeaders(t.Context(), caller, headers("X-B", "2")); !errors.Is(err, errDown) {
		t.Errorf("setting: %v", err)
	}
	if _, err := f.DeleteAuditHeaders(t.Context(), caller, []string{"X-A"}); !errors.Is(err, errDown) {
		t.Errorf("deleting: %v", err)
	}
	// An entry needs someone who acted.
	if _, err := newAudit().SetAudit(t.Context(), kernel.Principal{AccountID: caller.AccountID}, auditInput()); err == nil {
		t.Error("nobody set the webhook")
	}
}
