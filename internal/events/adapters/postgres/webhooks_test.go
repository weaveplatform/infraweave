package postgres_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/events/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/search/searchtest"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

func hook(account kernel.AccountID, slug, name string) webhooks.Webhook {
	return webhooks.Webhook{
		ID: kernel.NewULID(), Account: account, Space: account.ULID, Slug: slug, Name: name, Endpoint: "https://hooks.example.com",
		Enabled: true, Labels: []string{"ops"}, Headers: []string{}, CreatedAt: then, UpdatedAt: then, Version: 1,
	}
}

func value(text string) *crypt.Value {
	v := crypt.NewValue([]byte(text))
	return &v
}

// hooks is a store with one webhook that has a secret and two headers whose
// names differ in case.
func hooks(t *testing.T) (*fixture, *postgres.Store, webhooks.Webhook) {
	t.Helper()
	f := open(t)
	store := postgres.New(f.pool, keyring(t, f.pool))
	w := hook(kernel.AccountID{ULID: f.event.Account}, "pager", "Pager")
	if err := f.atomic(t, func(ctx context.Context) error {
		if err := store.CreateWebhook(ctx, w, value("signing-secret")); err != nil {
			return err
		}
		w.Headers = []string{"X-Both", "x-both"}
		return store.SetWebhookHeaders(ctx, w, []webhooks.Header{{Name: "X-Both", Value: *value("upper")}, {Name: "x-both", Value: *value("lower")}})
	}); err != nil {
		t.Fatal(err)
	}
	return f, store, w
}

func sealedSecret(t *testing.T, pool *pgxpool.Pool) []byte {
	t.Helper()
	var sealed []byte
	if err := pool.QueryRow(t.Context(), `SELECT secret_sealed FROM webhooks`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	return sealed
}

func TestUnitWebhookSecretsAreSealedColumns(t *testing.T) {
	got := make([]string, 0, len(postgres.SealedColumns()))
	for _, c := range postgres.SealedColumns() {
		got = append(got, c.Table+"."+c.Name)
	}
	for _, want := range []string{"webhooks.secret_sealed", "webhook_secret_headers.value_sealed"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s is not among the sealed columns %q", want, got)
		}
	}
}

func TestAccAWebhookIsKeptWithItsSecretsSealed(t *testing.T) {
	f, store, w := hooks(t)
	got, err := store.NamedWebhook(t.Context(), w.Account, "pager", webhooks.NoLock)
	if err != nil || got.Name != "Pager" || !slices.Equal(got.Headers, w.Headers) || !slices.Equal(got.Labels, w.Labels) || !got.Enabled || got.Retry {
		t.Fatalf("read %+v, %v", got, err)
	}
	if n := f.count(t, `SELECT (SELECT count(*) FROM webhooks WHERE position('signing-secret'::bytea IN secret_sealed) > 0)
		+ (SELECT count(*) FROM webhook_secret_headers WHERE position('upper'::bytea IN value_sealed) > 0)`); n != 0 {
		t.Error("a secret is stored in the clear")
	}
	first := sealedSecret(t, f.pool)
	w.Name, w.Retry, w.Version = "On call", true, 2
	write := func(secret *crypt.Value) {
		t.Helper()
		if err := f.atomic(t, func(ctx context.Context) error { return store.WriteWebhook(ctx, w, secret) }); err != nil {
			t.Fatal(err)
		}
	}
	write(nil)
	if !slices.Equal(first, sealedSecret(t, f.pool)) {
		t.Error("an update without a secret changed it")
	}
	write(value("another"))
	if slices.Equal(first, sealedSecret(t, f.pool)) {
		t.Error("an update with a secret kept the old one")
	}
	if got, err = store.NamedWebhook(t.Context(), w.Account, "pager", webhooks.NoLock); err != nil || got.Name != "On call" || !got.Retry || got.Version != 2 {
		t.Errorf("written %+v, %v", got, err)
	}
	var removed []string
	if err := f.atomic(t, func(ctx context.Context) (err error) {
		removed, err = store.DeleteWebhookHeaders(ctx, w, []string{"x-both", "absent"})
		return err
	}); err != nil || !slices.Equal(removed, []string{"x-both"}) {
		t.Errorf("removed %q, %v", removed, err)
	}
	if err := f.atomic(t, func(ctx context.Context) error { return store.DeleteWebhook(ctx, w.Account, w.ID) }); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT (SELECT count(*) FROM webhooks) + (SELECT count(*) FROM webhook_secret_headers)`); n != 0 {
		t.Errorf("%d rows are left of a deleted webhook", n)
	}
	if _, err := store.NamedWebhook(t.Context(), w.Account, "pager", webhooks.NoLock); !errors.Is(err, webhooks.ErrNotFound) {
		t.Errorf("a deleted webhook: %v", err)
	}
}

func TestAccAWebhooksNameAndIDAreTakenInItsAccount(t *testing.T) {
	f, store, w := hooks(t)
	create := func(w webhooks.Webhook) error {
		return f.atomic(t, func(ctx context.Context) error { return store.CreateWebhook(ctx, w, nil) })
	}
	taken := func(err error, want string) {
		t.Helper()
		if got, ok := errors.AsType[*webhooks.Taken](err); !ok || got.Error() != want {
			t.Errorf("answered %v, want %q", err, want)
		}
	}
	taken(create(hook(w.Account, "pager", "Pager")), webhooks.NameTaken)
	taken(create(hook(w.Account, "pager", "pager!")), webhooks.IDTaken)
	if err := create(hook(kernel.NewAccountID(), "pager", "Pager")); err != nil {
		t.Errorf("another account's webhook of the name: %v", err)
	}
	other := hook(w.Account, "other", "Other")
	if err := create(other); err != nil {
		t.Fatal(err)
	}
	other.Name = "Pager"
	taken(f.atomic(t, func(ctx context.Context) error { return store.WriteWebhook(ctx, other, nil) }), webhooks.NameTaken)
}

func TestAccWebhooksAreSearchedInTheSpacesTheCallerReads(t *testing.T) {
	f, store, w := hooks(t)
	hidden := hook(w.Account, "hidden", "Hidden")
	hidden.Space = kernel.NewULID()
	if err := f.atomic(t, func(ctx context.Context) error { return store.CreateWebhook(ctx, hidden, nil) }); err != nil {
		t.Fatal(err)
	}
	scope := webhooks.Scope{Reachable: []kernel.ULID{w.Space}, Tree: []accessapi.SpaceNode{{ID: w.Space, Slug: "top", Name: "Top"}}}
	res, err := store.SearchWebhooks(t.Context(), w.Account, search.Input{}, scope)
	if err != nil || len(res.Edges) != 1 || res.Edges[0].Node.Slug != "pager" {
		t.Errorf("found %+v, %v", res, err)
	}
	got, err := store.SuggestWebhooks(t.Context(), w.Account, search.SuggestionsInput{}, scope)
	if err != nil || got.Count != 1 || len(got.Fields) != len(webhooks.Fields) {
		t.Errorf("suggested %+v, %v", got, err)
	}
	if n, err := store.CountNamedWebhooks(t.Context(), w.Account); err != nil || n != 2 {
		t.Errorf("%d webhooks, %v", n, err)
	}
	for space, want := range map[kernel.ULID]bool{hidden.Space: true, kernel.NewULID(): false} {
		if used, err := store.WebhookInSpace(t.Context(), w.Account, space); err != nil || used != want {
			t.Errorf("space in use %v, %v; want %v", used, err, want)
		}
	}
	if _, err := store.Purge(t.Context(), w.Account.ULID, 100); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT (SELECT count(*) FROM webhooks) + (SELECT count(*) FROM webhook_secret_headers)`); n != 0 {
		t.Errorf("the purge left %d rows", n)
	}
}

// writes are the store's writes of w, each of which joins the transaction
// on its context.
func writes(store *postgres.Store, w webhooks.Webhook) map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"create": func(ctx context.Context) error {
			return store.CreateWebhook(ctx, hook(w.Account, "new", "New"), value("s"))
		},
		"write": func(ctx context.Context) error { return store.WriteWebhook(ctx, w, value("s")) },
		"set headers": func(ctx context.Context) error {
			return store.SetWebhookHeaders(ctx, w, []webhooks.Header{{Name: "X", Value: *value("y")}})
		},
		"delete headers": func(ctx context.Context) error {
			_, err := store.DeleteWebhookHeaders(ctx, w, []string{"X"})
			return err
		},
		"delete": func(ctx context.Context) error { return store.DeleteWebhook(ctx, w.Account, w.ID) },
		"lock": func(ctx context.Context) error {
			_, err := store.NamedWebhook(ctx, w.Account, w.Slug, webhooks.Update)
			return err
		},
	}
}

func TestUnitWebhookWritesNeedATransaction(t *testing.T) {
	for name, write := range writes(postgres.New(nil, nil), hook(kernel.NewAccountID(), "pager", "Pager")) {
		if err := write(t.Context()); !errors.Is(err, queue.ErrNoTransaction) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAccWebhooksReportAKeyringOrDatabaseThatFails(t *testing.T) {
	f, store, w := hooks(t)
	broken := writes(postgres.New(f.pool, brokenSealer{}), w)
	for _, name := range []string{"create", "write", "set headers"} {
		if err := f.atomic(t, broken[name]); !errors.Is(err, errSeal) {
			t.Errorf("%s without a keyring: %v", name, err)
		}
	}
	for name, write := range writes(store, w) {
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
	f.pool.Close()
	scope := webhooks.Scope{Reachable: []kernel.ULID{w.Space}}
	for name, read := range map[string]func() error{
		"read": func() error {
			_, err := store.NamedWebhook(t.Context(), w.Account, "pager", webhooks.NoLock)
			return err
		},
		"search": func() error {
			_, err := store.SearchWebhooks(t.Context(), w.Account, search.Input{}, scope)
			return err
		},
		"suggest": func() error {
			_, err := store.SuggestWebhooks(t.Context(), w.Account, search.SuggestionsInput{}, scope)
			return err
		},
		"count":  func() error { _, err := store.CountNamedWebhooks(t.Context(), w.Account); return err },
		"in use": func() error { _, err := store.WebhookInSpace(t.Context(), w.Account, w.Space); return err },
	} {
		if err := read(); err == nil {
			t.Errorf("%s succeeded with no database", name)
		}
	}
}

// FuzzWebhookSearch: no value a caller sends reaches the query's text.
func FuzzWebhookSearch(f *testing.F) {
	entity, scope := postgres.WebhookSearch()
	searchtest.FuzzCompile(f, entity, scope)
}
