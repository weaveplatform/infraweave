package pg_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

func ownedHook(account kernel.AccountID, owner webhooks.Owner, endpoint string) webhooks.Webhook {
	return webhooks.Webhook{
		ID: kernel.NewULID(), Account: account, Owner: owner, Endpoint: endpoint, Enabled: true,
		Labels: []string{}, Headers: []string{}, CreatedAt: then, UpdatedAt: then, Version: 1,
	}
}

func TestAccStacksAndModulesKeepTheirWebhooks(t *testing.T) {
	f, store, named := hooks(t)
	stack, module := webhooks.Owner{ID: kernel.NewULID()}, webhooks.Owner{ID: kernel.NewULID(), Module: true}
	first, second := ownedHook(named.Account, stack, "https://a.example.com"), ownedHook(named.Account, module, "https://a.example.com")
	third := ownedHook(named.Account, stack, "https://b.example.com")
	f.must(t, func(ctx context.Context) error {
		return errors.Join(store.CreateWebhook(ctx, first, value("signing-secret")), store.CreateWebhook(ctx, second, nil), store.CreateWebhook(ctx, third, nil))
	})
	for _, w := range []webhooks.Webhook{ownedHook(named.Account, stack, first.Endpoint), ownedHook(named.Account, module, second.Endpoint)} {
		err := f.atomic(t, func(ctx context.Context) error { return store.CreateWebhook(ctx, w, nil) })
		if taken, ok := errors.AsType[*webhooks.Taken](err); !ok || taken.Detail != webhooks.EndpointTaken {
			t.Errorf("the endpoint again on %+v: %v", w.Owner, err)
		}
	}
	first.Endpoint, first.Retry, first.Version = "https://c.example.com", true, 2
	f.must(t, func(ctx context.Context) error { return store.WriteWebhook(ctx, first, nil) })
	got, err := store.OwnedWebhook(t.Context(), named.Account, stack.ID, first.ID, webhooks.NoLock)
	if err != nil || got.Owner != stack || got.Endpoint != first.Endpoint || !got.Retry || got.Version != 2 || got.Slug != "" || !got.Space.IsZero() {
		t.Errorf("read %+v, %v", got, err)
	}
	for _, owner := range []kernel.ULID{module.ID, kernel.NewULID()} {
		if _, err := store.OwnedWebhook(t.Context(), named.Account, owner, first.ID, webhooks.NoLock); !errors.Is(err, webhooks.ErrNotFound) {
			t.Errorf("another owner's webhook: %v", err)
		}
	}
	all, err := store.OwnedWebhooks(t.Context(), named.Account, []kernel.ULID{stack.ID, module.ID})
	ids := make([]kernel.ULID, 0, len(all))
	for _, w := range all {
		ids = append(ids, w.ID)
	}
	if err != nil || !slices.Equal(ids, []kernel.ULID{first.ID, second.ID, third.ID}) || !all[1].Owner.Module {
		t.Errorf("listed %+v, %v", all, err)
	}
	ep, err := store.OwnedEndpoint(t.Context(), named.Account, first.ID)
	if err != nil || ep.URL != first.Endpoint || string(ep.Secret.Reveal()) != "signing-secret" || !ep.Space.IsZero() {
		t.Errorf("an endpoint is read as %+v, %v", ep, err)
	}
	if _, err := store.OwnedEndpoint(t.Context(), named.Account, named.ID); !errors.Is(err, webhooks.ErrNotFound) {
		t.Errorf("a named webhook is read as a stack's: %v", err)
	}
	f.must(t, func(ctx context.Context) error { return store.DeleteOwnedWebhooks(ctx, named.Account, stack.ID) })
	if n := f.count(t, `SELECT count(*) FROM webhooks`); n != 2 {
		t.Errorf("%d webhooks are left, want the module's and the named one", n)
	}
}

func TestAccOwnedWebhooksReportWhatFails(t *testing.T) {
	f, store, named := hooks(t)
	owner := webhooks.Owner{ID: kernel.NewULID()}
	calls := func(store *pg.Store) map[string]func(context.Context) error {
		return map[string]func(context.Context) error{
			"create": func(ctx context.Context) error {
				return store.CreateWebhook(ctx, ownedHook(named.Account, owner, "https://a.example.com"), value("s"))
			},
			"delete": func(ctx context.Context) error { return store.DeleteOwnedWebhooks(ctx, named.Account, owner.ID) },
			"lock": func(ctx context.Context) error {
				_, err := store.OwnedWebhook(ctx, named.Account, owner.ID, named.ID, webhooks.Update)
				return err
			},
			"list": func(ctx context.Context) error {
				_, err := store.OwnedWebhooks(ctx, named.Account, []kernel.ULID{owner.ID})
				return err
			},
		}
	}
	for name, call := range calls(store) {
		if err := call(t.Context()); name != "list" && !errors.Is(err, queue.ErrNoTransaction) {
			t.Errorf("%s without a transaction: %v", name, err)
		}
		if err := tx.Do(t.Context(), f.pool, tx.Options{}, func(ctx context.Context) error {
			if _, err := tx.Q(ctx, f.pool).Exec(ctx, "SELECT pg_terminate_backend(pg_backend_pid())"); err == nil {
				t.Error("the connection outlived its backend")
			}
			return call(ctx)
		}); err == nil {
			t.Errorf("%s succeeded on a lost connection", name)
		}
	}
	if err := f.atomic(t, calls(pg.New(f.pool, brokenSealer{}))["create"]); !errors.Is(err, errSeal) {
		t.Errorf("create without a keyring: %v", err)
	}
}
