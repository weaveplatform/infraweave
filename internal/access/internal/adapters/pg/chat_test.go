package pg_test

import (
	"errors"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/chat"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

func TestAccAChannelHasOneGrantInAnAccount(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "hooli-xyz")
	grant := func(system accessapi.ChatSystem, channel string) chat.Grant {
		return chat.Grant{Account: x.acct, ID: kernel.NewULID(), Name: "ops", System: system, Channel: channel, CreatedAt: time.Now().UTC().Truncate(time.Second), Version: 1}
	}
	slack, teams, other := grant(accessapi.Slack, "C1"), grant(accessapi.MicrosoftTeams, "C1"), grant(accessapi.Slack, "C2")
	for _, g := range []chat.Grant{slack, teams, other} {
		if err := x.s.CreateChatGrant(ctx, g, onTrail(x, chat.ActionCreate)); err != nil {
			t.Fatal(err)
		}
	}
	const refused = "integration for this slack channel ID already exists"
	if err := x.s.CreateChatGrant(ctx, grant(accessapi.Slack, "C1"), onTrail(x, chat.ActionCreate)); !errors.Is(err, chat.ErrTaken) || err.Error() != refused {
		t.Errorf("a second grant = %v", err)
	}
	moved := other
	moved.Channel = "C1"
	if err := x.s.UpdateChatGrant(ctx, moved, kernel.Expect{}, onTrail(x, chat.ActionUpdate)); !errors.Is(err, chat.ErrTaken) {
		t.Errorf("a grant moved onto another = %v", err)
	}
	if err := x.s.UpdateChatGrant(ctx, other, kernel.ExpectVersions(7), onTrail(x, chat.ActionUpdate)); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a stale update = %v", err)
	}
	got, err := x.s.ChatGrant(ctx, x.acct, slack.ID)
	// The driver answers the time in the zone of the machine.
	got.CreatedAt = got.CreatedAt.UTC()
	if err != nil || got != slack {
		t.Errorf("grant = %+v, %v, want %+v", got, err, slack)
	}
	for _, c := range []struct {
		system accessapi.ChatSystem
		after  kernel.ULID
		want   int
	}{{"", kernel.ULID{}, 3}, {accessapi.Slack, kernel.ULID{}, 2}, {accessapi.Slack, slack.ID, 1}} {
		if got, err := x.s.ChatGrants(ctx, x.acct, c.system, c.after, 10); err != nil || len(got) != c.want {
			t.Errorf("grants of %q after %s = %d, %v, want %d", c.system, c.after, len(got), err, c.want)
		}
	}
	if err := x.s.DeleteChatGrant(ctx, x.acct, slack.ID, kernel.ExpectVersions(7), onTrail(x, chat.ActionDelete)); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a stale deletion = %v", err)
	}
	if err := x.s.DeleteChatGrant(ctx, x.acct, slack.ID, kernel.Expect{}, onTrail(x, chat.ActionDelete)); err != nil {
		t.Fatal(err)
	}
	if err := x.s.DeleteChatGrant(ctx, x.acct, slack.ID, kernel.Expect{}, onTrail(x, chat.ActionDelete)); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a second deletion = %v", err)
	}
	if id, err := x.s.ChannelGrant(ctx, x.acct, accessapi.Slack, "C1"); err != nil || !id.IsZero() {
		t.Errorf("the channel of a deleted grant has %s, %v", id, err)
	}
	if id, err := x.s.ChannelGrant(ctx, x.acct, accessapi.MicrosoftTeams, "C1"); err != nil || id != teams.ID {
		t.Errorf("the other system's channel has %s, %v", id, err)
	}
}
