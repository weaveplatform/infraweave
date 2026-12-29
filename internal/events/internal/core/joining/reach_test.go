package joining_test

import (
	"testing"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

func TestUnitAChannelIsReachedByTheBotOfItsTeam(t *testing.T) {
	w, p := open(true), admin()
	app := w.mine(t, p)
	w.store.teams = []joining.Team{{Account: p.AccountID, App: app.ID, ID: team, Address: where, Channels: []joining.Channel{{ID: "19:ops"}}}}
	got, tm, ok, err := w.svc.Reach(t.Context(), p.AccountID, "19:ops")
	if err != nil || !ok || got.ID != app.ID || got.AppID != app.AppID || tm.ID != team || tm.Address != where {
		t.Errorf("reached by %+v in %+v, %v, %v", got, tm, ok, err)
	}
	for name, ask := range map[string]struct {
		account kernel.AccountID
		channel string
	}{"another account's channel": {kernel.NewAccountID(), "19:ops"}, "a channel of no team": {p.AccountID, "19:none"}} {
		if _, _, ok, err := w.svc.Reach(t.Context(), ask.account, ask.channel); ok || err != nil {
			t.Errorf("%s is reached: %v", name, err)
		}
	}
	w.store.down = "TeamWith"
	if _, _, _, err := w.svc.Reach(t.Context(), p.AccountID, "19:ops"); err == nil {
		t.Error("a channel is reached without the store")
	}
	w.store.down, w.store.ids = "", map[kernel.AccountID]kernel.ULID{}
	if _, _, ok, err := w.svc.Reach(t.Context(), p.AccountID, "19:ops"); ok || err != nil {
		t.Errorf("a channel is reached by a bot that is gone: %v, %v", ok, err)
	}
}
