package postgres_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/events/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// connected is an account with a workspace of its own.
func connected(t *testing.T, f *fixture, store *postgres.Store, team string) kernel.AccountID {
	t.Helper()
	account := kernel.NewAccountID()
	reconnect(t, f, store, account, team)
	return account
}

func reconnect(t *testing.T, f *fixture, store *postgres.Store, account kernel.AccountID, team string) {
	t.Helper()
	f.must(t, func(ctx context.Context) error {
		return store.Connect(ctx, workspace(account, account.String(), team), *value("bot-token"))
	})
}

func held(t *testing.T, f *fixture, store *postgres.Store, key posting.Key) (p posting.Posted) {
	t.Helper()
	f.must(t, func(ctx context.Context) (err error) {
		p, err = store.SlackChat().HoldMessage(ctx, key)
		return err
	})
	return p
}

func channels(t *testing.T, store *postgres.Store, account kernel.AccountID, owner, run kernel.ULID) []string {
	t.Helper()
	got, err := store.SlackChat().Channels(t.Context(), account, owner, run)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAccAMessageIsRememberedForItsWorkspace(t *testing.T) {
	f, store := slackApps(t)
	account := connected(t, f, store, "T1")
	run := posting.Key{Account: account, Channel: "C1", Run: kernel.NewULID()}
	thread := posting.Key{Account: account, Channel: "C1", Thread: "deploys"}
	want := posting.Posted{ID: "1.2", Sequence: 7, Shown: true, Mentions: posting.Mentions{Users: []string{"U1"}, Groups: []string{"S1"}}}
	for _, key := range []posting.Key{run, thread} {
		for range 2 {
			if err := store.SlackChat().OpenMessage(t.Context(), key, then); err != nil {
				t.Fatal(err)
			}
		}
		if got := held(t, f, store, key); got.ID != "" || got.Sequence != 0 || got.Shown {
			t.Errorf("a message that is not posted is %+v", got)
		}
		f.must(t, func(ctx context.Context) error { return store.SlackChat().SaveMessage(ctx, key, want, then) })
		if got := held(t, f, store, key); !reflect.DeepEqual(got, want) {
			t.Errorf("kept %+v, want %+v", got, want)
		}
		if err := store.SlackChat().ForgetMessage(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		if got := held(t, f, store, key); got.ID != "1.2" {
			t.Errorf("a posted message was forgotten: %+v", got)
		}
	}
	if got := channels(t, store, account, kernel.NewULID(), run.Run); !slices.Equal(got, []string{"C1"}) {
		t.Errorf("the run is followed in %v", got)
	}
	if got := channels(t, store, connected(t, f, store, "T1"), kernel.NewULID(), run.Run); len(got) != 0 {
		t.Errorf("another account follows the run in %v", got)
	}
	reconnect(t, f, store, account, "T2")
	if got := channels(t, store, account, kernel.NewULID(), run.Run); len(got) != 0 {
		t.Errorf("another workspace follows the run in %v", got)
	}
	if err := store.SlackChat().OpenMessage(t.Context(), run, then); err != nil {
		t.Fatal(err)
	}
	if got := held(t, f, store, run); got.ID != "" {
		t.Errorf("another workspace has the message %+v", got)
	}
	if err := store.SlackChat().ForgetMessage(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if err := tx.Do(t.Context(), f.pool, tx.Options{}, func(ctx context.Context) error {
		_, err := store.SlackChat().HoldMessage(ctx, run)
		return err
	}); !errors.Is(err, posting.ErrNotConnected) {
		t.Errorf("a forgotten message is held: %v", err)
	}
	if err := store.SlackChat().OpenMessage(t.Context(), posting.Key{Account: kernel.NewAccountID(), Channel: "C1", Thread: "k"}, then); !errors.Is(err, posting.ErrNotConnected) {
		t.Errorf("an account without a workspace: %v", err)
	}
}

func TestAccOneDeliveryHoldsAMessage(t *testing.T) {
	f, store := slackApps(t)
	key := posting.Key{Account: connected(t, f, store, "T1"), Channel: "C1", Run: kernel.NewULID()}
	if err := store.SlackChat().OpenMessage(t.Context(), key, then); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SlackChat().HoldMessage(t.Context(), key); !errors.Is(err, queue.ErrNoTransaction) {
		t.Errorf("held outside a transaction: %v", err)
	}
	f.must(t, func(ctx context.Context) error {
		if _, err := store.SlackChat().HoldMessage(ctx, key); err != nil {
			return err
		}
		if err := f.atomic(t, func(other context.Context) error { //nolint:contextcheck // ctx carries the holder's transaction, which this one must not join
			_, err := store.SlackChat().HoldMessage(other, key)
			return err
		}); !errors.Is(err, posting.ErrBusy) {
			t.Errorf("a second delivery holds it: %v", err)
		}
		return nil
	})
}

func TestAccOldMessagesArePruned(t *testing.T) {
	f, store := slackApps(t)
	account := connected(t, f, store, "T1")
	old, young := posting.Key{Account: account, Channel: "C1", Run: kernel.NewULID()}, posting.Key{Account: account, Channel: "C1", Run: kernel.NewULID()}
	if err := errors.Join(store.SlackChat().OpenMessage(t.Context(), old, then), store.SlackChat().OpenMessage(t.Context(), young, then.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	if err := store.SlackChat().PruneMessages(t.Context(), then.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if a, b := channels(t, store, account, kernel.ULID{}, old.Run), channels(t, store, account, kernel.ULID{}, young.Run); len(a) != 0 || len(b) != 1 {
		t.Errorf("the old run is shown in %v and the young one in %v", a, b)
	}
}

func TestAccAChannelSubscribesOnceToAStackOrModule(t *testing.T) {
	f, store := slackApps(t)
	account, stack, module := connected(t, f, store, "T1"), webhooks.Owner{ID: kernel.NewULID()}, webhooks.Owner{ID: kernel.NewULID(), Module: true}
	for _, channel := range []posting.Channel{{ID: "C2", Name: "ops"}, {ID: "C1", Name: "dev"}, {ID: "C2", Name: "operations"}} {
		for _, o := range []webhooks.Owner{stack, module} {
			f.must(t, func(ctx context.Context) error { return store.SlackChat().Subscribe(ctx, account, o, channel, then) })
		}
	}
	run := posting.Key{Account: account, Channel: "C3", Run: kernel.NewULID()}
	if err := store.SlackChat().OpenMessage(t.Context(), run, then); err != nil {
		t.Fatal(err)
	}
	if got := channels(t, store, account, stack.ID, run.Run); !slices.Equal(got, []string{"C1", "C2", "C3"}) {
		t.Errorf("the run is followed in %v", got)
	}
	names, err := store.SlackChat().Subscribed(t.Context(), account, []kernel.ULID{stack.ID, module.ID, kernel.NewULID()})
	if want := map[kernel.ULID][]string{stack.ID: {"dev", "operations"}, module.ID: {"dev", "operations"}}; err != nil || !reflect.DeepEqual(names, want) {
		t.Errorf("subscribed %v, %v, want %v", names, err, want)
	}
	f.must(t, func(ctx context.Context) error { return store.SlackChat().Unsubscribe(ctx, account, stack, "C2") })
	f.must(t, func(ctx context.Context) error { return store.DeleteOwned(ctx, account, module.ID) })
	reconnect(t, f, store, account, "T2")
	if got := channels(t, store, account, stack.ID, kernel.ULID{}); len(got) != 0 {
		t.Errorf("another workspace is subscribed: %v", got)
	}
	reconnect(t, f, store, account, "T1")
	if names, err := store.SlackChat().Subscribed(
		t.Context(),
		account,
		[]kernel.ULID{stack.ID, module.ID},
	); err != nil ||
		!reflect.DeepEqual(names, map[kernel.ULID][]string{stack.ID: {"dev"}}) {
		t.Errorf("after leaving: %v, %v", names, err)
	}
	if err := tx.Do(t.Context(), f.pool, tx.Options{}, func(ctx context.Context) error {
		return store.SlackChat().Subscribe(ctx, kernel.NewAccountID(), stack, posting.Channel{ID: "C1", Name: "dev"}, then)
	}); !errors.Is(err, posting.ErrNotConnected) {
		t.Errorf("subscribed without a workspace: %v", err)
	}
	if _, err := store.Purge(t.Context(), account.ULID, 100); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT (SELECT count(*) FROM slack_messages) + (SELECT count(*) FROM stack_slack_subscriptions)`); n != 0 {
		t.Errorf("%d rows outlive the account", n)
	}
}
