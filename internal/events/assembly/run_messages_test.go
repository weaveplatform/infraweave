package assembly

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/slack"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/teams"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/slackapi"
	"github.com/weaveplatform/infraweave/test/teamsapi"
)

// moving is a run that enters the next of states with each advance.
type moving struct {
	runsapi.RunCards
	id     kernel.ULID
	states []kernel.RunState
	at     atomic.Int64
}

func (r *moving) Card(context.Context, kernel.AccountID, kernel.ULID) (runsapi.RunCard, error) {
	n := r.at.Load()
	return runsapi.RunCard{ID: r.id, State: r.states[n-1], Sequence: n}, nil
}

type anyStack struct{ stacksapi.Stacks }

func (anyStack) Get(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Stack, error) {
	return stacksapi.Stack{Slug: "infra", Name: "Infra"}, nil
}

// gated holds its first post until it is let go.
type gated struct {
	posting.Chat
	posted  atomic.Bool
	entered chan struct{}
	let     chan struct{}
}

func (g *gated) Post(ctx context.Context, to posting.Destination, c posting.Content) (string, error) {
	if !g.posted.Swap(true) {
		close(g.entered)
		<-g.let
	}
	return g.Chat.Post(ctx, to, c) //nolint:wrapcheck // the test reads it
}

// connection is a chat system that the world's account is connected to: how its
// channel is written to, where that is remembered and what the channel shows.
type connection struct {
	name    string
	channel string
	store   posting.Store
	chat    posting.Chat
	kept    string
	shown   func() []json.RawMessage
}

func atomically(w *world) func(context.Context, func(context.Context) error) error {
	return func(ctx context.Context, run func(context.Context) error) error {
		return tx.Do(ctx, w.db, tx.Options{NoRetry: true}, run) //nolint:wrapcheck // the test reads it
	}
}

func onSlack(t *testing.T, w *world) connection {
	t.Helper()
	fake, err := slackapi.New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fake.Close() })
	fake.Channel("C1", "ops")
	store := pg.New(w.db, w.keys)
	if err := atomically(w)(t.Context(), func(ctx context.Context) error {
		return store.Connect(
			ctx,
			connecting.Workspace{Account: w.account, App: "default", Environment: connecting.Commercial, TeamID: "T1", TeamName: "One", ConnectedAt: w.now},
			crypt.NewValue([]byte("bot-token")),
		)
	}); err != nil {
		t.Fatal(err)
	}
	return connection{
		name: "slack", channel: "C1", store: store.SlackChat(), kept: "slack_messages",
		chat: slack.NewChat(slack.New(slack.Hosts{connecting.Commercial: {API: fake.URL}}), store),
		shown: func() (out []json.RawMessage) {
			for _, m := range fake.Messages("C1") {
				out = append(out, m.Body)
			}
			return out
		},
	}
}

func onTeams(t *testing.T, w *world) connection {
	t.Helper()
	fake, err := teamsapi.New(t.Context(), teamsapi.App{Tenant: "tenant", ID: "bot", Secret: "bot-secret"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fake.Close() })
	const channel = "19:ops@thread.tacv2"
	fake.Team(teamsapi.Team{Tenant: "tenant", ID: "19:team@thread.tacv2", Bots: []string{"bot"}, Channels: []teamsapi.Place{{ID: channel}}})
	store := pg.New(w.db, w.keys)
	team := joining.Team{Account: w.account, App: joining.DefaultApp, ID: "19:team@thread.tacv2", Name: "One", Address: fake.ServiceURL(), ConnectedAt: w.now}
	if err := atomically(w)(t.Context(), func(ctx context.Context) error {
		return errors.Join(store.Teams().ConnectTeam(ctx, team), store.Teams().DescribeTeam(ctx, team, []joining.Channel{{ID: channel, Name: "Ops"}}))
	}); err != nil {
		t.Fatal(err)
	}
	client := teams.New(teams.Hosts{Login: fake.URL, Metadata: fake.Metadata()}, nil)
	apps := joining.New(joining.Deps{
		Store: store.Teams(), Microsoft: client, Installation: &joining.Credentials{Tenant: "tenant", AppID: "bot", Secret: crypt.NewValue([]byte("bot-secret"))},
	})
	return connection{
		name: "teams", channel: channel, store: store.TeamsChat(), chat: teams.NewChat(client, apps, w.keys), kept: "teams_messages",
		shown: func() (out []json.RawMessage) {
			for _, m := range fake.Messages(channel) {
				out = append(out, m.Body)
			}
			return out
		},
	}
}

// TestAccTwoServersKeepOneMessageOfARun delivers each change of a run on two
// servers at once while the run moves on. The first post is slow, so that every
// other delivery meets it.
func TestAccTwoServersKeepOneMessageOfARun(t *testing.T) {
	for name, on := range map[string]func(*testing.T, *world) connection{"Slack": onSlack, "Teams": onTeams} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			keepsOneMessage(t, w, on(t, w))
		})
	}
}

func keepsOneMessage(t *testing.T, w *world, on connection) {
	t.Helper()
	run := &moving{id: kernel.NewULID(), states: []kernel.RunState{
		kernel.RunStateQueued,
		kernel.RunStateReady,
		kernel.RunStatePlanning,
		kernel.RunStateUnconfirmed,
		kernel.RunStateConfirmed,
		kernel.RunStateApplying,
		kernel.RunStateFinished,
	}}
	run.at.Store(1)
	document, err := json.Marshal(runsapi.Updated{Run: runsapi.UpdatedRun{ID: run.id}})
	if err != nil {
		t.Fatal(err)
	}
	chat := &gated{Chat: on.chat, entered: make(chan struct{}), let: make(chan struct{})}
	server := func() *posting.Service {
		return posting.New(posting.Deps{
			Name: on.name, System: on.name, Store: on.store, Runs: run, Stacks: anyStack{}, Atomic: atomically(w), Public: "https://iw.example.com",
			Chat:    chat,
			Allowed: func(context.Context, kernel.AccountID) (bool, error) { return true, nil },
		})
	}
	message := func() port.Message {
		return port.Message{
			Delivery:   port.Delivery{Key: port.Key{Account: w.account.ULID, EventID: kernel.NewULID(), Sink: on.name, Target: "run/" + on.channel}},
			Occurrence: port.Occurrence{Event: outbox.Event{Kind: runsapi.UpdatedKind, Document: document}},
		}
	}
	var sent sync.WaitGroup
	for i := range 2 {
		s := server()
		for range run.states {
			sent.Go(func() {
				m := message()
				if err := deps.Eventually(t.Context(), "the delivery", func(ctx context.Context) (bool, error) {
					_, err := s.Deliver(ctx, m)
					return err == nil, err
				}); err != nil {
					t.Error(err)
				}
			})
			if i == 0 && run.at.Load() == 1 {
				<-chat.entered
				if _, err := server().Deliver(t.Context(), message()); err == nil {
					t.Error("a second delivery is made while the first is posted")
				}
				close(chat.let)
			}
			if run.at.Load() < int64(len(run.states)) {
				run.at.Add(1)
			}
		}
	}
	sent.Wait()
	all := on.shown()
	if len(all) != 1 || !strings.Contains(string(all[0]), "FINISHED") {
		t.Fatalf("the channel has %s, want one message that ends in FINISHED", all)
	}
	if n := w.count(t.Context(), "SELECT last_state_version FROM "+on.kept); n != len(run.states) {
		t.Errorf("the message is known to show transition %d", n)
	}
}

func TestAccAStackShowsTheChannelsOfBothChatSystems(t *testing.T) {
	w := newWorld(t)
	stack := webhooks.Owner{ID: kernel.NewULID()}
	store := pg.New(w.db, w.keys)
	for _, one := range []struct {
		on    connection
		store *pg.ChatStore
	}{{onSlack(t, w), store.SlackChat()}, {onTeams(t, w), store.TeamsChat()}} {
		if err := atomically(w)(t.Context(), func(ctx context.Context) error {
			return one.store.Subscribe(ctx, w.account, stack, posting.Channel{ID: one.on.channel, Name: "ops"}, w.now)
		}); err != nil {
			t.Fatal(err)
		}
	}
	shown, err := w.server(nil).domain.EventIntegrations().ChatChannels(t.Context(), w.account, []kernel.ULID{stack.ID})
	if got := shown[stack.ID]; err != nil || !slices.Equal(got.Slack, []string{"ops"}) || !slices.Equal(got.Teams, []string{"Ops"}) {
		t.Errorf("%+v, %v", shown, err)
	}
}
