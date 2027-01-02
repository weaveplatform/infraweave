package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/events/core/calling"
	"github.com/weaveplatform/infraweave/internal/events/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

func attempt(w webhooks.Webhook, delivery kernel.ULID, at time.Time) calling.Attempt {
	return calling.Attempt{
		ID: kernel.NewULID(), Account: w.Account, Webhook: w.ID, Delivery: delivery, At: at, Status: 502, RequestKept: true,
		Exchange: calling.Exchange{Request: []calling.Header{{Name: "X-Rule", Values: []string{"rule-header"}}}, Response: []calling.Header{}, Error: "it broke"},
	}
}

func (f *fixture) must(t *testing.T, run func(context.Context) error) {
	t.Helper()
	if err := f.atomic(t, run); err != nil {
		t.Fatal(err)
	}
}

func TestAccAnEndpointIsReadWithItsSecrets(t *testing.T) {
	f, store, w := hooks(t)
	ep, err := store.NamedEndpoint(t.Context(), w.Account, "pager")
	if err != nil || ep.ID != w.ID || ep.Space != w.Space || ep.URL != w.Endpoint || !ep.Enabled || ep.Retry || string(ep.Secret.Reveal()) != "signing-secret" {
		t.Fatalf("read %+v, %v", ep, err)
	}
	if len(ep.Headers) != 2 || ep.Headers[0].Name != "X-Both" || string(ep.Headers[1].Value.Reveal()) != "lower" {
		t.Errorf("read the headers %+v", ep.Headers)
	}
	for _, account := range []kernel.AccountID{w.Account, kernel.NewAccountID()} {
		if _, err := store.NamedEndpoint(t.Context(), account, map[bool]string{true: "other", false: "pager"}[account == w.Account]); !errors.Is(err, webhooks.ErrNotFound) {
			t.Errorf("a webhook that is not there: %v", err)
		}
	}
	broken := postgres.New(f.pool, brokenSealer{})
	if _, err := broken.NamedEndpoint(t.Context(), w.Account, "pager"); !errors.Is(err, errSeal) {
		t.Errorf("without a keyring: %v", err)
	}
	f.exec(t, `UPDATE webhooks SET secret_sealed = NULL`)
	if ep, err := store.NamedEndpoint(t.Context(), w.Account, "pager"); err != nil || ep.Secret != nil {
		t.Errorf("a webhook without a secret: %+v, %v", ep, err)
	}
	if _, err := broken.NamedEndpoint(t.Context(), w.Account, "pager"); !errors.Is(err, errSeal) {
		t.Errorf("headers without a keyring: %v", err)
	}
}

func TestAccAttemptsAreKeptSealedAndReadNewestFirst(t *testing.T) {
	f, store, w := hooks(t)
	delivery := kernel.NewULID()
	first, second, third := attempt(w, delivery, then), attempt(w, delivery, then.Add(time.Minute)), attempt(w, kernel.NewULID(), then.Add(time.Minute))
	if third.ID.String() < second.ID.String() {
		second.ID, third.ID = third.ID, second.ID
	}
	f.must(t, func(ctx context.Context) error {
		return errors.Join(store.RecordAttempt(ctx, first), store.RecordAttempt(ctx, second), store.RecordAttempt(ctx, third))
	})
	if n, err := store.Attempts(t.Context(), w.Account, delivery); err != nil || n != 2 {
		t.Errorf("the delivery has %d attempts, %v", n, err)
	}
	if n := f.count(t, `SELECT count(*) FROM webhook_deliveries WHERE position('rule-header'::bytea IN exchange_sealed) > 0`); n != 0 {
		t.Error("a rule's header is stored in the clear")
	}
	ids := func(after *kernel.Cursor[time.Time], limit int) []kernel.ULID {
		t.Helper()
		all, err := store.ListAttempts(t.Context(), w.Account, w.ID, after, limit)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]kernel.ULID, 0, len(all))
		for _, a := range all {
			out = append(out, a.ID)
		}
		return out
	}
	if got := ids(nil, 10); !slices.Equal(got, []kernel.ULID{third.ID, second.ID, first.ID}) {
		t.Errorf("listed %v", got)
	}
	if got := ids(&kernel.Cursor[time.Time]{Key: third.At, ID: third.ID.String()}, 1); !slices.Equal(got, []kernel.ULID{second.ID}) {
		t.Errorf("listed %v after the newest", got)
	}
	if _, err := store.ListAttempts(t.Context(), w.Account, w.ID, &kernel.Cursor[time.Time]{ID: "x"}, 1); !errors.Is(err, kernel.ErrULID) {
		t.Errorf("a position that is none: %v", err)
	}
	got, err := store.ReadAttempt(t.Context(), w.Account, w.ID, first.ID)
	if err != nil || !reflect.DeepEqual(got.Exchange, first.Exchange) || got.Status != 502 || !got.RequestKept || got.ResponseKept || !got.At.Equal(first.At) {
		t.Errorf("read %+v, %v", got, err)
	}
	if _, err := store.ReadAttempt(t.Context(), w.Account, kernel.NewULID(), first.ID); !errors.Is(err, calling.ErrNoAttempt) {
		t.Errorf("another webhook's attempt: %v", err)
	}
	if _, err := postgres.New(f.pool, brokenSealer{}).ReadAttempt(t.Context(), w.Account, w.ID, first.ID); !errors.Is(err, errSeal) {
		t.Errorf("without a keyring: %v", err)
	}
	f.must(t, func(ctx context.Context) error { return store.DeleteWebhook(ctx, w.Account, w.ID) })
	if old, err := store.PruneAttempts(t.Context(), then.Add(time.Second), 10); err != nil || len(old) != 1 || old[0].ID != first.ID || !old[0].RequestKept {
		t.Errorf("pruned %+v, %v", old, err)
	}
	if all, err := store.PurgeAttempts(t.Context(), w.Account, 10); err != nil || len(all) != 2 {
		t.Errorf("purged %+v, %v", all, err)
	}
}

func TestAccFailuresAreCountedUntilASuccess(t *testing.T) {
	f, store, w := hooks(t)
	count := func(want int) {
		t.Helper()
		f.must(t, func(ctx context.Context) error {
			n, err := store.CountFailure(ctx, w.Account, w.ID)
			if n != want {
				t.Errorf("counted %d, want %d", n, want)
			}
			return err
		})
	}
	off := func(want bool) {
		t.Helper()
		f.must(t, func(ctx context.Context) error {
			was, err := store.SwitchOff(ctx, w.Account, w.ID, then)
			if was != want {
				t.Errorf("switched off is %v, want %v", was, want)
			}
			return err
		})
	}
	count(1)
	count(2)
	if err := store.ClearFailures(t.Context(), w.Account, w.ID); err != nil {
		t.Fatal(err)
	}
	count(1)
	off(true)
	off(false)
	if got, err := store.NamedWebhook(t.Context(), w.Account, "pager", webhooks.NoLock); err != nil || got.Enabled || got.Version != w.Version+1 {
		t.Errorf("switched off %+v, %v", got, err)
	}
	count(1)
	// The count of a webhook that stays on survives an edit; one that is
	// switched on again starts anew.
	f.must(t, func(ctx context.Context) error { return store.WriteWebhook(ctx, w, nil) })
	count(1)
	f.must(t, func(ctx context.Context) error { return store.WriteWebhook(ctx, w, nil) })
	count(2)
	f.must(t, func(ctx context.Context) error { return store.DeleteWebhook(ctx, w.Account, w.ID) })
	count(0)
}

func TestAccWebhooksOfSpacesAreListedWithTheirLabels(t *testing.T) {
	f, store, w := hooks(t)
	other := hook(w.Account, "apart", "Apart")
	other.Space = kernel.NewULID()
	f.must(t, func(ctx context.Context) error { return store.CreateWebhook(ctx, other, nil) })
	got, err := store.WebhooksIn(t.Context(), w.Account, []kernel.ULID{w.Space})
	if want := []webhooks.Labelled{{Slug: "pager", Labels: []string{"ops"}}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("listed %+v, %v", got, err)
	}
}

func deliveryWrites(store *postgres.Store, w webhooks.Webhook) map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"record":     func(ctx context.Context) error { return store.RecordAttempt(ctx, attempt(w, kernel.NewULID(), then)) },
		"count":      func(ctx context.Context) error { _, err := store.CountFailure(ctx, w.Account, w.ID); return err },
		"switch off": func(ctx context.Context) error { _, err := store.SwitchOff(ctx, w.Account, w.ID, then); return err },
	}
}

func TestAccDeliveriesReportWhatFails(t *testing.T) {
	f, store, w := hooks(t)
	kept := attempt(w, kernel.NewULID(), then)
	f.must(t, func(ctx context.Context) error { return store.RecordAttempt(ctx, kept) })
	for name, write := range deliveryWrites(store, w) {
		if err := write(t.Context()); !errors.Is(err, queue.ErrNoTransaction) {
			t.Errorf("%s without a transaction: %v", name, err)
		}
		err := tx.Do(t.Context(), f.pool, tx.Options{}, func(ctx context.Context) error {
			if _, err := tx.Q(ctx, f.pool).Exec(ctx, "SELECT pg_terminate_backend(pg_backend_pid())"); err == nil {
				t.Error("the connection outlived its backend")
			}
			return write(ctx)
		})
		if err == nil {
			t.Errorf("%s succeeded on a lost connection", name)
		}
	}
	if err := f.atomic(t, deliveryWrites(postgres.New(f.pool, brokenSealer{}), w)["record"]); !errors.Is(err, errSeal) {
		t.Errorf("record without a keyring: %v", err)
	}
	sealed, err := json.Marshal([]int{1})
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE webhook_deliveries SET exchange_sealed = $1`, sealed)
	if _, err := store.ReadAttempt(t.Context(), w.Account, w.ID, kept.ID); err == nil {
		t.Error("an exchange that was not sealed was read")
	}
	f.pool.Close()
	for name, read := range map[string]func(context.Context) error{
		"endpoint": func(ctx context.Context) error { _, err := store.NamedEndpoint(ctx, w.Account, "pager"); return err },
		"attempts": func(ctx context.Context) error { _, err := store.Attempts(ctx, w.Account, kept.Delivery); return err },
		"clear":    func(ctx context.Context) error { return store.ClearFailures(ctx, w.Account, w.ID) },
		"list": func(ctx context.Context) error {
			_, err := store.ListAttempts(ctx, w.Account, w.ID, nil, 1)
			return err
		},
		"read": func(ctx context.Context) error {
			_, err := store.ReadAttempt(ctx, w.Account, w.ID, kept.ID)
			return err
		},
		"prune":  func(ctx context.Context) error { _, err := store.PruneAttempts(ctx, then, 1); return err },
		"purge":  func(ctx context.Context) error { _, err := store.PurgeAttempts(ctx, w.Account, 1); return err },
		"labels": func(ctx context.Context) error { _, err := store.WebhooksIn(ctx, w.Account, nil); return err },
	} {
		if err := read(t.Context()); err == nil {
			t.Errorf("%s succeeded with no database", name)
		}
	}
}
