package postgres_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/events/core/chatting"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

var pressed = chatting.Request{
	Verb: chatting.Confirm, Subject: "run", Message: "9.1", Address: "/actions/T1/2",
	Chat: accessapi.ChatRequest{System: accessapi.Slack, Channel: accessapi.ChatPlace{ID: "C1"}, User: accessapi.ChatUser{ID: "U1", Admin: new(false)}},
}

func keep(ctx context.Context, store *postgres.Store, key chatting.Key) error {
	_, err := store.SlackChat().KeepRequest(ctx, key, pressed, then)
	return err
}

func TestAccARequestIsKeptOnceWithItsAnswer(t *testing.T) {
	f, store := slackApps(t)
	for table, chat := range map[string]*postgres.ChatStore{"slack_requests": store.SlackChat(), "teams_requests": store.TeamsChat()} {
		t.Run(table, func(t *testing.T) { keepsRequests(t, f, chat, table) })
	}
}

func keepsRequests(t *testing.T, f *fixture, chat *postgres.ChatStore, table string) {
	t.Helper()
	key := chatting.Key{Account: kernel.NewAccountID(), Digest: "d"}
	if _, _, found, err := chat.Request(t.Context(), key); err != nil || found {
		t.Fatalf("a request nobody made is found: %v, %v", found, err)
	}
	for _, want := range []bool{true, false} {
		f.must(t, func(ctx context.Context) error {
			fresh, err := chat.KeepRequest(ctx, key, pressed, then)
			if fresh != want {
				t.Errorf("kept %v, want %v", fresh, want)
			}
			return err
		})
	}
	if r, a, found, err := chat.Request(t.Context(), key); err != nil || !found || a != nil || !reflect.DeepEqual(r, pressed) {
		t.Errorf("read %+v, %v, %v, %v", r, a, found, err)
	}
	for _, want := range []chatting.Answer{{Text: "Subscribed to infra", Public: true}, {}} {
		f.must(t, func(ctx context.Context) error { return chat.AnswerRequest(ctx, key, want) })
		if _, a, _, err := chat.Request(t.Context(), key); err != nil || a == nil || *a != want {
			t.Errorf("the answer is %v, %v", a, err)
		}
		f.must(t, func(ctx context.Context) error {
			a, err := chat.HoldRequest(ctx, key)
			if a == nil || *a != want {
				t.Errorf("held with %v", a)
			}
			return err
		})
	}
	var sealed []byte
	if err := f.pool.QueryRow(t.Context(), `SELECT request_sealed FROM `+table).Scan(&sealed); err != nil || bytes.Contains(sealed, []byte("actions")) {
		t.Errorf("the address of the answer is readable: %q, %v", sealed, err)
	}
	if err := chat.PruneRequests(t.Context(), then); err != nil || f.count(t, `SELECT count(*) FROM `+table) != 1 {
		t.Errorf("a new request is forgotten: %v", err)
	}
	if err := chat.PruneRequests(t.Context(), then.Add(time.Second)); err != nil || f.count(t, `SELECT count(*) FROM `+table) != 0 {
		t.Errorf("an old request is kept: %v", err)
	}
}

func TestAccOneJobActsOnARequest(t *testing.T) {
	f, store := slackApps(t)
	key := chatting.Key{Account: kernel.NewAccountID(), Digest: "d"}
	f.must(t, func(ctx context.Context) error { return keep(ctx, store, key) })
	f.must(t, func(ctx context.Context) error {
		if a, err := store.SlackChat().HoldRequest(ctx, key); err != nil || a != nil {
			t.Errorf("held with %v, %v", a, err)
		}
		if err := f.atomic(t, func(other context.Context) error { //nolint:contextcheck // ctx carries the holder's transaction, which this one must not join
			if _, err := tx.Q(other, f.pool).Exec(other, `SET LOCAL lock_timeout = '100ms'`); err != nil {
				t.Error(err)
			}
			_, err := store.SlackChat().HoldRequest(other, key)
			return err
		}); err == nil {
			t.Error("a second job holds the request meanwhile")
		}
		return nil
	})
}

func TestAccAWorkspacesRequestsAreItsAccounts(t *testing.T) {
	f, store := slackApps(t)
	account := connected(t, f, store, "T1")
	for _, c := range []struct {
		app, team string
		want      kernel.AccountID
	}{{account.String(), "T1", account}, {account.String(), "T2", kernel.AccountID{}}, {"default", "T1", kernel.AccountID{}}} {
		if got, ok, err := store.SlackChat().Account(t.Context(), c.app, c.team); err != nil || got != c.want || ok == c.want.IsZero() {
			t.Errorf("%s in %s is %s, %v, %v", c.app, c.team, got, ok, err)
		}
	}
}

func TestAccARequestIsNotActedOnWithoutADatabase(t *testing.T) {
	f, store := slackApps(t)
	key := chatting.Key{Account: kernel.NewAccountID(), Digest: "d"}
	calls := map[string]func(context.Context) error{
		"Keep":    func(ctx context.Context) error { return keep(ctx, store, key) },
		"Hold":    func(ctx context.Context) error { _, err := store.SlackChat().HoldRequest(ctx, key); return err },
		"Done":    func(ctx context.Context) error { return store.SlackChat().AnswerRequest(ctx, key, chatting.Answer{}) },
		"Request": func(ctx context.Context) error { _, _, _, err := store.SlackChat().Request(ctx, key); return err },
		"Account": func(ctx context.Context) error {
			_, _, err := store.SlackChat().Account(ctx, "default", "T1")
			return err
		},
		"PruneRequests": func(ctx context.Context) error { return store.SlackChat().PruneRequests(ctx, then) },
	}
	for name, call := range calls {
		if err := f.atomic(t, func(ctx context.Context) error {
			_, _ = tx.Q(ctx, f.pool).Exec(ctx, `SELECT 1/0`)
			return call(ctx)
		}); err == nil {
			t.Errorf("%s succeeds in a transaction that has failed", name)
		}
	}
	for _, name := range []string{"Keep", "Hold", "Done"} {
		if err := calls[name](t.Context()); !errors.Is(err, queue.ErrNoTransaction) {
			t.Errorf("%s outside a transaction: %v", name, err)
		}
	}
	f.must(t, func(ctx context.Context) error {
		if err := keep(ctx, store, key); err != nil {
			return err
		}
		_, err := tx.Q(ctx, f.pool).Exec(ctx, `UPDATE slack_requests SET request_sealed = 'x'`)
		return err //nolint:wrapcheck // a test's own statement
	})
	if err := calls["Request"](t.Context()); err == nil {
		t.Error("a request that does not open is read")
	}
}
