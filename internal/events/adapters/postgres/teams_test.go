package postgres_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/events/core/joining"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

func teamsStore(t *testing.T) (*fixture, *postgres.TeamsStore) {
	t.Helper()
	f := open(t)
	return f, postgres.New(f.pool, keyring(t, f.pool)).Teams()
}

func botCredentials(app string) joining.Credentials {
	return joining.Credentials{Tenant: "tenant-" + app, AppID: app, Secret: *value(app + "-client-secret"), Cloud: joining.GCC}
}

func team(account kernel.AccountID, app, id string) joining.Team {
	return joining.Team{Account: account, App: app, ID: id, Name: "Team " + id, Address: "https://bot.example.com/amer", ConnectedAt: then}
}

func (f *fixture) teams(t *testing.T, store *postgres.TeamsStore, account kernel.AccountID) []joining.Team {
	t.Helper()
	got, err := store.Teams(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestUnitATeamsBotsSecretIsASealedColumn(t *testing.T) {
	for _, c := range postgres.SealedColumns() {
		if c.Table == "teams_app_config" && c.Name == "client_secret_sealed" {
			return
		}
	}
	t.Error("teams_app_config.client_secret_sealed is not among the sealed columns")
}

func TestAccATeamsBotKeepsItsIDThroughItsCredentials(t *testing.T) {
	f, store := teamsStore(t)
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
	if _, ok, err := store.AppByID(t.Context(), id); ok || err != nil {
		t.Errorf("an address without credentials: %v, %v", ok, err)
	}
	f.must(t, func(ctx context.Context) error { return store.SetApp(ctx, account, botCredentials("one")) })
	for name, read := range map[string]func() (joining.App, bool, error){
		"account": func() (joining.App, bool, error) { return store.OwnApp(t.Context(), account) },
		"address": func() (joining.App, bool, error) { return store.AppByID(t.Context(), id) },
	} {
		app, ok, err := read()
		if err != nil || !ok || app.ID != id.String() || app.Account != account || app.Tenant != "tenant-one" || app.AppID != "one" || app.Cloud != joining.GCC ||
			string(app.Secret.Reveal()) != "one-client-secret" {
			t.Errorf("by its %s the bot is %+v, %v, %v", name, app, ok, err)
		}
	}
	if n := f.count(t, `SELECT count(*) FROM teams_app_config WHERE position('one-client-secret'::bytea IN client_secret_sealed) > 0`); n != 0 {
		t.Error("the secret is stored in the clear")
	}
	f.must(t, func(ctx context.Context) error { return store.ClearApp(ctx, account) })
	if _, ok, err := store.OwnApp(t.Context(), account); ok || err != nil {
		t.Errorf("a deleted bot: %v, %v", ok, err)
	}
	if again := appID(); again != id {
		t.Errorf("deleting the credentials changed the ID from %s to %s", id, again)
	}
}

func TestAccACodeIsTakenOnce(t *testing.T) {
	f, store := teamsStore(t)
	account, expires := kernel.NewAccountID(), then.Add(10*time.Minute)
	save := func(hash string, expires time.Time) {
		t.Helper()
		f.must(t, func(ctx context.Context) error { return store.SaveCode(ctx, []byte(hash), account, expires) })
	}
	take := func(hash string, now time.Time) (got kernel.AccountID, ok bool) {
		t.Helper()
		f.must(t, func(ctx context.Context) (err error) {
			got, ok, err = store.TakeCode(ctx, []byte(hash), now)
			return err
		})
		return got, ok
	}
	save("a hash", expires)
	if _, ok := take("another", then); ok {
		t.Error("a code nobody made is taken")
	}
	if _, ok := take("a hash", expires); ok {
		t.Error("an expired code is taken")
	}
	// Of teams that send the code at the same time, one is connected.
	type taken struct {
		ok  bool
		err error
	}
	results := make(chan taken, 8)
	for range cap(results) {
		go func() {
			var got taken
			got.err = f.atomic(t, func(ctx context.Context) (err error) {
				_, got.ok, err = store.TakeCode(ctx, []byte("a hash"), then)
				return err
			})
			results <- got
		}()
	}
	won := 0
	for range cap(results) {
		got := <-results
		if got.err != nil {
			t.Error(got.err)
		}
		if got.ok {
			won++
		}
	}
	if won != 1 {
		t.Errorf("the code was taken %d times", won)
	}
	save("a hash", expires)
	if err := f.atomic(t, func(ctx context.Context) error {
		if _, ok, err := store.TakeCode(ctx, []byte("a hash"), then); !ok || err != nil {
			t.Errorf("the code: %v, %v", ok, err)
		}
		return joining.ErrTaken
	}); !errors.Is(err, joining.ErrTaken) {
		t.Fatal(err)
	}
	if got, ok := take("a hash", then); !ok || got != account {
		t.Errorf("a code that connected nothing is for %v, %v", got, ok)
	}
	save("old", then)
	save("new", expires)
	f.must(t, func(ctx context.Context) error { return store.PruneCodes(ctx, then) })
	if n := f.count(t, `SELECT count(*) FROM teams_connect_codes`); n != 1 {
		t.Errorf("%d codes are left", n)
	}
}

func TestAccABotGivesATeamToOneAccount(t *testing.T) {
	f, store := teamsStore(t)
	first, other := kernel.NewAccountID(), kernel.NewAccountID()
	connect := func(tm joining.Team) error {
		return f.atomic(t, func(ctx context.Context) error { return store.ConnectTeam(ctx, tm) })
	}
	if err := connect(team(first, "default", "T1")); err != nil {
		t.Fatal(err)
	}
	if err := connect(team(other, "default", "T1")); !errors.Is(err, joining.ErrTaken) {
		t.Errorf("a second account connects the team with the same bot: %v", err)
	}
	own := kernel.NewULID().String()
	if err := connect(team(other, own, "T1")); err != nil {
		t.Fatalf("with a bot of its own: %v", err)
	}
	if err := connect(team(first, "default", "T2")); err != nil {
		t.Fatalf("a second team: %v", err)
	}
	if got := f.teams(
		t,
		store,
		first,
	); len(got) != 2 || got[0].ID != "T1" || got[1].ID != "T2" || got[0].App != "default" || got[0].Address != "https://bot.example.com/amer" || !got[0].ConnectedAt.Equal(then) ||
		got[0].Account != first {
		t.Errorf("the first account has %+v", got)
	}
	got, ok, err := store.TeamOf(t.Context(), own, "T1")
	if err != nil || !ok || got.Account != other || got.Name != "Team T1" || got.Channels != nil {
		t.Errorf("the other bot's team is %+v, %v, %v", got, ok, err)
	}
	if _, ok, err := store.TeamOf(t.Context(), own, "T2"); ok || err != nil {
		t.Errorf("a team the bot is not in: %v, %v", ok, err)
	}
	moved := team(first, own+"x", "T1")
	moved.Name, moved.Address, moved.ConnectedAt = "Renamed", "https://bot.example.com/emea", then.Add(time.Hour)
	if err := connect(moved); err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := store.TeamOf(t.Context(), own+"x", "T1"); !ok || got.Name != "Renamed" || got.Address != moved.Address || !got.ConnectedAt.Equal(moved.ConnectedAt) {
		t.Errorf("connected with another bot, the team is %+v", got)
	}
	f.must(t, func(ctx context.Context) error { return store.DisconnectTeam(ctx, own+"x", "T1", then) })
	if got := f.teams(t, store, first); len(got) != 2 {
		t.Errorf("a removal from before the connection left %+v", got)
	}
	f.must(t, func(ctx context.Context) error { return store.DisconnectTeam(ctx, own+"x", "T1", moved.ConnectedAt) })
	f.must(t, func(ctx context.Context) error { return store.DisconnectOwn(ctx, first, own) })
	if got := f.teams(t, store, first); len(got) != 1 || got[0].ID != "T2" {
		t.Errorf("the removal left %+v", got)
	}
	f.must(t, func(ctx context.Context) error { return store.DisconnectOwn(ctx, first, "default") })
	if a, b := f.teams(t, store, first), f.teams(t, store, other); len(a) != 0 || len(b) != 1 {
		t.Errorf("a deleted bot left %+v and %+v", a, b)
	}
}

func TestAccATeamsChannelsFollowTheirLastChange(t *testing.T) {
	f, store := teamsStore(t)
	account := kernel.NewAccountID()
	tm := team(account, "default", "T1")
	later := func(n int) time.Time { return then.Add(time.Duration(n) * time.Minute) }
	f.must(t, func(ctx context.Context) error { return store.ConnectTeam(ctx, tm) })
	is := func(why, name string, want ...joining.Channel) {
		t.Helper()
		got := f.teams(t, store, account)
		if len(got) != 1 || got[0].Name != name || !slices.Equal(got[0].Channels, want) {
			t.Errorf("%s, the team is %+v, want %s with %v", why, got, name, want)
		}
	}
	do := func(change func(ctx context.Context) error) { t.Helper(); f.must(t, change) }
	is("once connected", "Team T1")

	do(func(ctx context.Context) error {
		return store.SetChannel(ctx, tm, joining.Channel{ID: "C1", Name: "zeta"}, later(2))
	})
	do(func(ctx context.Context) error {
		return store.SetChannel(ctx, tm, joining.Channel{ID: "C1", Name: "older"}, later(1))
	})
	do(func(ctx context.Context) error {
		return store.SetChannel(ctx, tm, joining.Channel{ID: "C2", Name: "alpha"}, later(1))
	})
	is("after an event that came late", "Team T1", joining.Channel{ID: "C2", Name: "alpha"}, joining.Channel{ID: "C1", Name: "zeta"})

	renamed := tm
	renamed.Name = "Second"
	do(func(ctx context.Context) error { return store.RenameTeam(ctx, renamed, later(2)) })
	renamed.Name = "First"
	do(func(ctx context.Context) error { return store.RenameTeam(ctx, renamed, later(1)) })
	do(func(ctx context.Context) error { return store.DeleteChannel(ctx, tm, "C2") })
	is("once renamed", "Second", joining.Channel{ID: "C1", Name: "zeta"})

	do(func(ctx context.Context) error {
		held, ok, err := store.HoldTeam(ctx, joining.Key{Account: account, Team: "T1"})
		if err != nil || !ok || held.Name != "Second" || held.App != "default" {
			t.Errorf("the held team is %+v, %v, %v", held, ok, err)
		}
		held.Name = "Read"
		return store.DescribeTeam(ctx, held, []joining.Channel{{ID: "C1", Name: "eta"}, {ID: "C3", Name: "beta"}})
	})
	is("once read", "Read", joining.Channel{ID: "C3", Name: "beta"}, joining.Channel{ID: "C1", Name: "eta"})
	do(func(ctx context.Context) error { return store.DescribeTeam(ctx, tm, nil) })
	is("without channels", "Team T1")

	tm.Address = "https://bot.example.com/emea"
	do(func(ctx context.Context) error { return store.MoveTeam(ctx, tm) })
	if got := f.teams(t, store, account); got[0].Address != tm.Address {
		t.Errorf("the address is %s", got[0].Address)
	}
	unknown := team(account, "default", "T9")
	do(func(ctx context.Context) error {
		if _, ok, err := store.HoldTeam(ctx, joining.Key{Account: account, Team: "T9"}); ok || err != nil {
			t.Errorf("a team that is not connected: %v, %v", ok, err)
		}
		return store.SetChannel(ctx, unknown, joining.Channel{ID: "C1", Name: "x"}, then)
	})
	if n := f.count(t, `SELECT count(*) FROM teams_channels`); n != 0 {
		t.Errorf("a team that is gone has %d channels", n)
	}
}

func TestAccAnAccountsTeamsGoWithIt(t *testing.T) {
	f, store := teamsStore(t)
	gone, kept := kernel.NewAccountID(), kernel.NewAccountID()
	for _, account := range []kernel.AccountID{gone, kept} {
		f.must(t, func(ctx context.Context) error {
			id, err := store.AppID(ctx, account, kernel.NewULID())
			tm := team(account, id.String(), "T1")
			return errors.Join(
				err, store.SetApp(ctx, account, botCredentials("one")), store.SaveCode(ctx, []byte(account.String()), account, then),
				store.ConnectTeam(ctx, tm), store.SetChannel(ctx, tm, joining.Channel{ID: "C1", Name: "one"}, then),
			)
		})
	}
	if _, err := postgres.New(f.pool, nil).Purge(t.Context(), gone.ULID, 10); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"teams_app_config", "teams_connect_codes", "teams_integrations", "teams_channels"} {
		if n := f.count(t, `SELECT count(*) FROM `+table); n != 1 {
			t.Errorf("%s holds %d rows of the two accounts", table, n)
		}
		if !slices.ContainsFunc(postgres.Held(), func(h integrity.Held) bool { return h.Entity == "account" && h.Table == table }) {
			t.Errorf("no orphan count covers %s", table)
		}
	}
}

func TestAccTeamsIsNotForgottenWithoutADatabase(t *testing.T) {
	f, store := teamsStore(t)
	account := kernel.NewAccountID()
	tm := team(account, "default", "T1")
	for name, write := range map[string]func(context.Context) error{
		"AppID":         func(ctx context.Context) error { _, err := store.AppID(ctx, account, kernel.NewULID()); return err },
		"SetApp":        func(ctx context.Context) error { return store.SetApp(ctx, account, botCredentials("one")) },
		"ClearApp":      func(ctx context.Context) error { return store.ClearApp(ctx, account) },
		"DisconnectOwn": func(ctx context.Context) error { return store.DisconnectOwn(ctx, account, "default") },
		"SaveCode":      func(ctx context.Context) error { return store.SaveCode(ctx, []byte("a"), account, then) },
		"TakeCode":      func(ctx context.Context) error { _, _, err := store.TakeCode(ctx, []byte("a"), then); return err },
		"PruneCodes":    func(ctx context.Context) error { return store.PruneCodes(ctx, then) },
		"ConnectTeam":   func(ctx context.Context) error { return store.ConnectTeam(ctx, tm) },
		"HoldTeam": func(ctx context.Context) error {
			_, _, err := store.HoldTeam(ctx, joining.Key{Account: account, Team: "T1"})
			return err
		},
		"MoveTeam":       func(ctx context.Context) error { return store.MoveTeam(ctx, tm) },
		"RenameTeam":     func(ctx context.Context) error { return store.RenameTeam(ctx, tm, then) },
		"DescribeTeam":   func(ctx context.Context) error { return store.DescribeTeam(ctx, tm, nil) },
		"SetChannel":     func(ctx context.Context) error { return store.SetChannel(ctx, tm, joining.Channel{ID: "C1"}, then) },
		"DeleteChannel":  func(ctx context.Context) error { return store.DeleteChannel(ctx, tm, "C1") },
		"DisconnectTeam": func(ctx context.Context) error { return store.DisconnectTeam(ctx, "default", "T1", then) },
	} {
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
		"OwnApp":  func() error { _, _, err := store.OwnApp(t.Context(), account); return err },
		"AppByID": func() error { _, _, err := store.AppByID(t.Context(), account.ULID); return err },
		"TeamOf":  func() error { _, _, err := store.TeamOf(t.Context(), "default", "T1"); return err },
		"Teams":   func() error { _, err := store.Teams(t.Context(), account); return err },
	} {
		if err := read(); err == nil {
			t.Errorf("%s with no database succeeds", name)
		}
	}
}
