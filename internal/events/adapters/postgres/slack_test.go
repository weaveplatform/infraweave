package postgres_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/events/core/chatting"
	"github.com/weaveplatform/infraweave/internal/events/core/connecting"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

func slackApps(t *testing.T) (*fixture, *postgres.Store) {
	t.Helper()
	f := open(t)
	return f, postgres.New(f.pool, keyring(t, f.pool))
}

func appCredentials(name string) connecting.Credentials {
	return connecting.Credentials{ClientID: name, ClientSecret: *value(name + "-client-secret"), SigningSecret: *value(name + "-signing-secret")}
}

func workspace(account kernel.AccountID, app, team string) connecting.Workspace {
	return connecting.Workspace{Account: account, App: app, Environment: connecting.Commercial, TeamID: team, TeamName: "Team " + team, ConnectedAt: then}
}

func TestUnitSlackSecretsAreSealedColumns(t *testing.T) {
	got := make([]string, 0, len(postgres.SealedColumns()))
	for _, c := range postgres.SealedColumns() {
		got = append(got, c.Table+"."+c.Name)
	}
	for _, want := range []string{"slack_app_config.client_secret_sealed", "slack_app_config.signing_secret_sealed", "slack_integrations.bot_token_sealed", "slack_requests.request_sealed"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s is not among the sealed columns %q", want, got)
		}
	}
}

func TestAccASlackAppKeepsItsIDThroughItsCredentials(t *testing.T) {
	f, store := slackApps(t)
	account := kernel.NewAccountID()
	appID := func() (id kernel.ULID) {
		t.Helper()
		f.must(t, func(ctx context.Context) (err error) {
			id, err = store.AppID(ctx, account, kernel.NewULID())
			return err
		})
		return id
	}
	id := appID()
	if again := appID(); again != id {
		t.Fatalf("the ID changed from %s to %s", id, again)
	}
	if _, ok, err := store.OwnApp(t.Context(), account); ok || err != nil {
		t.Errorf("an app without credentials: %v, %v", ok, err)
	}
	if _, ok, err := store.AppByID(t.Context(), id); ok || err != nil {
		t.Errorf("an address without credentials: %v, %v", ok, err)
	}
	f.must(t, func(ctx context.Context) error { return store.SetApp(ctx, account, appCredentials("one")) })
	for name, read := range map[string]func() (connecting.App, bool, error){
		"account": func() (connecting.App, bool, error) { return store.OwnApp(t.Context(), account) },
		"address": func() (connecting.App, bool, error) { return store.AppByID(t.Context(), id) },
	} {
		app, ok, err := read()
		if err != nil || !ok || app.ID != id.String() || app.Account != account || app.ClientID != "one" ||
			string(app.ClientSecret.Reveal()) != "one-client-secret" || string(app.SigningSecret.Reveal()) != "one-signing-secret" {
			t.Errorf("by its %s the app is %+v, %v, %v", name, app, ok, err)
		}
	}
	if n := f.count(t, `SELECT count(*) FROM slack_app_config WHERE position('one-client-secret'::bytea IN client_secret_sealed) > 0
		OR position('one-signing-secret'::bytea IN signing_secret_sealed) > 0`); n != 0 {
		t.Error("a secret is stored in the clear")
	}
	f.must(t, func(ctx context.Context) error { return store.ClearApp(ctx, account) })
	if _, ok, err := store.OwnApp(t.Context(), account); ok || err != nil {
		t.Errorf("a deleted app: %v, %v", ok, err)
	}
	if again := appID(); again != id {
		t.Errorf("deleting the credentials changed the ID from %s to %s", id, again)
	}
}

func TestAccAConnectionAttemptIsFinishedOnce(t *testing.T) {
	f, store := slackApps(t)
	account, actor := kernel.NewAccountID(), kernel.NewULID()
	s := connecting.State{
		Hash: []byte("a hash"), Account: account, Actor: actor, App: "default-gov", Environment: connecting.GovSlack, Expires: then.Add(10 * time.Minute),
	}
	f.must(t, func(ctx context.Context) error { return store.SaveState(ctx, s) })
	take := func(hash string, account kernel.AccountID, actor kernel.ULID, now time.Time) (got connecting.State, ok bool) {
		t.Helper()
		f.must(t, func(ctx context.Context) (err error) {
			got, ok, err = store.TakeState(ctx, []byte(hash), account, actor, now)
			return err
		})
		return got, ok
	}
	for name, refused := range map[string]bool{
		"another state":     second(take("other", account, actor, then)),
		"another account's": second(take("a hash", kernel.NewAccountID(), actor, then)),
		"another member's":  second(take("a hash", account, kernel.NewULID(), then)),
		"an expired one":    second(take("a hash", account, actor, s.Expires)),
	} {
		if refused {
			t.Errorf("%s is finished", name)
		}
	}
	got, ok := take("a hash", account, actor, then)
	if !ok || got.App != s.App || got.Environment != s.Environment || got.Account != account || got.Actor != actor {
		t.Errorf("the attempt is %+v, %v", got, ok)
	}
	if _, ok := take("a hash", account, actor, then); ok {
		t.Error("the attempt is finished twice")
	}
	f.must(t, func(ctx context.Context) error { return store.SaveState(ctx, s) })
	f.must(t, func(ctx context.Context) error { return store.PruneStates(ctx, s.Expires.Add(-time.Second)) })
	if n := f.count(t, `SELECT count(*) FROM slack_oauth_states`); n != 1 {
		t.Errorf("%d attempts are left before one expires", n)
	}
	f.must(t, func(ctx context.Context) error { return store.PruneStates(ctx, s.Expires) })
	if n := f.count(t, `SELECT count(*) FROM slack_oauth_states`); n != 0 {
		t.Errorf("%d expired attempts are left", n)
	}
}

func second[A, B any](_ A, b B) B { return b }

func TestAccAnAppGivesAWorkspaceToOneAccount(t *testing.T) {
	f, store := slackApps(t)
	first, other := kernel.NewAccountID(), kernel.NewAccountID()
	connect := func(w connecting.Workspace, token string) error {
		return f.atomic(t, func(ctx context.Context) error { return store.Connect(ctx, w, crypt.NewValue([]byte(token))) })
	}
	read := func(account kernel.AccountID) connecting.Connected {
		t.Helper()
		c, err := store.Connection(t.Context(), account)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if err := connect(workspace(first, "default", "T1"), "token-one"); err != nil {
		t.Fatal(err)
	}
	if err := connect(workspace(other, "default", "T1"), "token-two"); !errors.Is(err, connecting.ErrTaken) {
		t.Errorf("a second account connects the workspace with the same app: %v", err)
	}
	own := kernel.NewULID().String()
	if err := connect(workspace(other, own, "T1"), "token-two"); err != nil {
		t.Fatalf("with an app of its own: %v", err)
	}
	if c := read(first); c.TeamID != "T1" || c.App != "default" || !c.ConnectedAt.Equal(then) || string(c.Token.Reveal()) != "token-one" {
		t.Errorf("the first account has %+v", c)
	}
	if c := read(other); c.App != own || string(c.Token.Reveal()) != "token-two" {
		t.Errorf("the second account has %+v", c)
	}
	if n := f.count(t, `SELECT count(*) FROM slack_integrations WHERE position('token-'::bytea IN bot_token_sealed) > 0`); n != 0 {
		t.Error("a token is stored in the clear")
	}
	if err := connect(workspace(first, "default", "T2"), "token-three"); err != nil {
		t.Fatal(err)
	}
	if c := read(first); c.TeamID != "T2" || string(c.Token.Reveal()) != "token-three" {
		t.Errorf("a new connection leaves %+v", c)
	}
}

func TestAccARemovedAppEndsItsConnectionOnly(t *testing.T) {
	f, store := slackApps(t)
	first, other := kernel.NewAccountID(), kernel.NewAccountID()
	f.must(t, func(ctx context.Context) error {
		w := workspace(first, "default", "T1")
		// Slack dates an event in whole seconds.
		w.ConnectedAt = then.Add(400 * time.Millisecond)
		return errors.Join(store.Connect(ctx, w, *value("token")), store.Connect(ctx, workspace(other, "own", "T1"), *value("token")))
	})
	connected := func(account kernel.AccountID) bool {
		t.Helper()
		_, err := store.Connection(t.Context(), account)
		if err != nil && !errors.Is(err, connecting.ErrNotConnected) {
			t.Fatal(err)
		}
		return err == nil
	}
	f.must(t, func(ctx context.Context) error { return store.Disconnect(ctx, "default", "T1", then.Add(-time.Second)) })
	if !connected(first) {
		t.Error("a removal from before the connection ended it")
	}
	f.must(t, func(ctx context.Context) error { return store.Disconnect(ctx, "default", "T1", then) })
	if connected(first) || !connected(other) {
		t.Errorf("after the removal the accounts are connected: %v and %v", connected(first), connected(other))
	}
	f.must(t, func(ctx context.Context) error { return store.DisconnectOwn(ctx, other, "default") })
	if !connected(other) {
		t.Error("another app's removal ended the connection")
	}
	f.must(t, func(ctx context.Context) error { return store.DisconnectOwn(ctx, other, "own") })
	if connected(other) {
		t.Error("the app's removal left the connection")
	}
}

func TestAccAnAccountsSlackGoesWithIt(t *testing.T) {
	f, store := slackApps(t)
	gone, kept := kernel.NewAccountID(), kernel.NewAccountID()
	for _, account := range []kernel.AccountID{gone, kept} {
		f.must(t, func(ctx context.Context) error {
			id, err := store.AppID(ctx, account, kernel.NewULID())
			return errors.Join(
				err,
				keep(ctx, store, chatting.Key{Account: account, Digest: "d"}),
				store.SetApp(ctx, account, appCredentials("one")),
				store.Connect(ctx, workspace(account, id.String(), "T1"), *value("token")),
				store.SaveState(
					ctx,
					connecting.State{
						Hash:        []byte(account.String()),
						Account:     account,
						Actor:       kernel.NewULID(),
						App:         id.String(),
						Environment: connecting.Commercial,
						Expires:     then,
					},
				),
			)
		})
	}
	if _, err := store.Purge(t.Context(), gone.ULID, 10); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"slack_app_config", "slack_integrations", "slack_oauth_states", "slack_requests"} {
		if n := f.count(t, `SELECT count(*) FROM `+table); n != 1 {
			t.Errorf("%s holds %d rows of the two accounts", table, n)
		}
		if !slices.ContainsFunc(postgres.Held(), func(h integrity.Held) bool { return h.Entity == "account" && h.Table == table }) {
			t.Errorf("no orphan count covers %s", table)
		}
	}
}

func TestAccSlackIsNotForgottenWithoutADatabase(t *testing.T) {
	f, store := slackApps(t)
	account := kernel.NewAccountID()
	writes := map[string]func(context.Context) error{
		"AppID":     func(ctx context.Context) error { _, err := store.AppID(ctx, account, kernel.NewULID()); return err },
		"SetApp":    func(ctx context.Context) error { return store.SetApp(ctx, account, appCredentials("one")) },
		"ClearApp":  func(ctx context.Context) error { return store.ClearApp(ctx, account) },
		"SaveState": func(ctx context.Context) error { return store.SaveState(ctx, connecting.State{}) },
		"TakeState": func(ctx context.Context) error {
			_, _, err := store.TakeState(ctx, nil, account, account.ULID, then)
			return err
		},
		"PruneStates": func(ctx context.Context) error { return store.PruneStates(ctx, then) },
		"Connect": func(ctx context.Context) error {
			return store.Connect(ctx, workspace(account, "default", "T1"), *value("token"))
		},
		"Disconnect":    func(ctx context.Context) error { return store.Disconnect(ctx, "default", "T1", then) },
		"DisconnectOwn": func(ctx context.Context) error { return store.DisconnectOwn(ctx, account, "default") },
	}
	for name, write := range writes {
		if err := write(t.Context()); !errors.Is(err, queue.ErrNoTransaction) {
			t.Errorf("%s outside a transaction: %v", name, err)
		}
		if err := f.atomic(t, func(ctx context.Context) error {
			_, _ = tx.Q(ctx, f.pool).Exec(ctx, `SELECT 1/0`)
			return write(ctx)
		}); err == nil {
			t.Errorf("%s succeeds in a transaction that has failed", name)
		}
	}
	f.pool.Close()
	for name, read := range map[string]func() error{
		"OwnApp":     func() error { _, _, err := store.OwnApp(t.Context(), account); return err },
		"AppByID":    func() error { _, _, err := store.AppByID(t.Context(), account.ULID); return err },
		"Connection": func() error { _, err := store.Connection(t.Context(), account); return err },
	} {
		if err := read(); err == nil || errors.Is(err, connecting.ErrNotConnected) {
			t.Errorf("%s with no database: %v", name, err)
		}
	}
}
