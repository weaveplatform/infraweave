package pg_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// joined is an account with a team that has channels.
func joined(t *testing.T, f *fixture, store *pg.Store, id string, channels ...joining.Channel) joining.Team {
	t.Helper()
	tm := team(kernel.NewAccountID(), "default", id)
	f.must(t, func(ctx context.Context) error {
		return errors.Join(store.Teams().ConnectTeam(ctx, tm), store.Teams().DescribeTeam(ctx, tm, channels))
	})
	return tm
}

func TestAccATeamsMessageIsRememberedForItsChannel(t *testing.T) {
	f, store := slackApps(t)
	chat, ops := store.TeamsChat(), joining.Channel{ID: "19:ops", Name: "Ops"}
	tm := joined(t, f, store, "one", ops)
	run := posting.Key{Account: tm.Account, Channel: ops.ID, Run: kernel.NewULID()}
	want := posting.Posted{ID: "17000", Sequence: 7, Shown: true, Mentions: posting.Mentions{Users: []string{"U1"}, Groups: []string{}}}
	for _, key := range []posting.Key{run, {Account: tm.Account, Channel: ops.ID, Thread: "deploys"}} {
		for range 2 {
			if err := chat.OpenMessage(t.Context(), key, then); err != nil {
				t.Fatal(err)
			}
		}
		var got posting.Posted
		f.must(t, func(ctx context.Context) (err error) {
			if got, err = chat.HoldMessage(ctx, key); err != nil || got.ID != "" || got.Sequence != 0 {
				t.Errorf("a message that is not posted is %+v, %v", got, err)
			}
			return chat.SaveMessage(ctx, key, want, then)
		})
		if err := chat.ForgetMessage(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		f.must(t, func(ctx context.Context) (err error) {
			got, err = chat.HoldMessage(ctx, key)
			return err
		})
		if !reflect.DeepEqual(got, want) {
			t.Errorf("kept %+v, want %+v", got, want)
		}
	}
	follow := func(account kernel.AccountID) []string {
		t.Helper()
		got, err := chat.Channels(t.Context(), account, kernel.NewULID(), run.Run)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := follow(tm.Account); !slices.Equal(got, []string{ops.ID}) {
		t.Errorf("the run is followed in %v", got)
	}
	if got := follow(joined(t, f, store, "another", ops).Account); len(got) != 0 {
		t.Errorf("another account follows the run in %v", got)
	}
	for _, key := range []posting.Key{{Account: tm.Account, Channel: "19:none", Thread: "k"}, {Account: kernel.NewAccountID(), Channel: ops.ID, Thread: "k"}} {
		if err := chat.OpenMessage(t.Context(), key, then); !errors.Is(err, posting.ErrNoChannel) {
			t.Errorf("a channel the account has no team with: %v", err)
		}
	}
	if got, ok, err := store.Teams().TeamWith(t.Context(), tm.Account, ops.ID); err != nil || !ok || got.ID != tm.ID || got.Address != tm.Address {
		t.Errorf("the channel's team is %+v, %v, %v", got, ok, err)
	}
	f.must(t, func(ctx context.Context) error { return store.Teams().DeleteChannel(ctx, tm, ops.ID) })
	if _, ok, err := store.Teams().TeamWith(t.Context(), tm.Account, ops.ID); ok || err != nil {
		t.Errorf("a deleted channel has a team: %v", err)
	}
	if got := follow(tm.Account); len(got) != 0 {
		t.Errorf("a deleted channel follows the run in %v", got)
	}
	if err := chat.PruneMessages(t.Context(), then.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT count(*) FROM teams_messages`); n != 0 {
		t.Errorf("%d old messages stay", n)
	}
}

func TestAccATeamsChannelSubscribesOnceUnderItsPresentName(t *testing.T) {
	f, store := slackApps(t)
	chat, ops, dev := store.TeamsChat(), joining.Channel{ID: "19:ops", Name: "Ops"}, joining.Channel{ID: "19:dev", Name: "Dev"}
	tm := joined(t, f, store, "one", ops, dev)
	stack, module := webhooks.Owner{ID: kernel.NewULID()}, webhooks.Owner{ID: kernel.NewULID(), Module: true}
	for _, c := range []joining.Channel{ops, dev, ops} {
		for _, o := range []webhooks.Owner{stack, module} {
			f.must(t, func(ctx context.Context) error {
				return chat.Subscribe(ctx, tm.Account, o, posting.Channel{ID: c.ID, Name: c.Name}, then)
			})
		}
	}
	f.must(t, func(ctx context.Context) error {
		return store.Teams().SetChannel(ctx, tm, joining.Channel{ID: ops.ID, Name: "Operations"}, then.Add(1))
	})
	subscribed := func(want map[kernel.ULID][]string) {
		t.Helper()
		if names, err := chat.Subscribed(t.Context(), tm.Account, []kernel.ULID{stack.ID, module.ID}); err != nil || !reflect.DeepEqual(names, want) {
			t.Errorf("subscribed %v, %v, want %v", names, err, want)
		}
	}
	subscribed(map[kernel.ULID][]string{stack.ID: {"Dev", "Operations"}, module.ID: {"Dev", "Operations"}})
	if got, err := chat.Channels(t.Context(), tm.Account, stack.ID, kernel.ULID{}); err != nil || !slices.Equal(got, []string{dev.ID, ops.ID}) {
		t.Errorf("the stack is followed in %v, %v", got, err)
	}
	f.must(t, func(ctx context.Context) error { return chat.Unsubscribe(ctx, tm.Account, stack, ops.ID) })
	f.must(t, func(ctx context.Context) error { return store.DeleteOwned(ctx, tm.Account, module.ID) })
	subscribed(map[kernel.ULID][]string{stack.ID: {"Dev"}})
	if err := tx.Do(t.Context(), f.pool, tx.Options{}, func(ctx context.Context) error {
		return chat.Subscribe(ctx, tm.Account, stack, posting.Channel{ID: "19:none", Name: "None"}, then)
	}); !errors.Is(err, posting.ErrNoChannel) {
		t.Errorf("a channel of no connected team is subscribed: %v", err)
	}
	f.must(t, func(ctx context.Context) error { return store.Teams().DisconnectTeam(ctx, "default", "one", then) })
	subscribed(map[kernel.ULID][]string{})
	if _, err := store.Purge(t.Context(), tm.Account.ULID, 100); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT (SELECT count(*) FROM teams_messages) + (SELECT count(*) FROM stack_teams_subscriptions)`); n != 0 {
		t.Errorf("%d rows outlive the account", n)
	}
}

func TestAccATeamsRequestIsItsAccounts(t *testing.T) {
	f, store := slackApps(t)
	tm := joined(t, f, store, "one")
	for _, c := range []struct {
		app, team string
		want      kernel.AccountID
	}{{"default", tm.ID, tm.Account}, {"another", tm.ID, kernel.AccountID{}}, {"default", "two", kernel.AccountID{}}} {
		if got, ok, err := store.TeamsChat().Account(t.Context(), c.app, c.team); err != nil || got != c.want || ok == c.want.IsZero() {
			t.Errorf("%s of %s is %v, %t, %v", c.team, c.app, got, ok, err)
		}
	}
}
