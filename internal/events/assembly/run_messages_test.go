package assembly

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/slack"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/slackapi"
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

// TestAccTwoServersKeepOneMessageOfARun delivers each change of a run on two
// servers at once while the run moves on. The first post is slow, so that every
// other delivery meets it.
func TestAccTwoServersKeepOneMessageOfARun(t *testing.T) {
	w := newWorld(t)
	fake, err := slackapi.New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fake.Close() })
	fake.Channel("C1", "ops")
	store := pg.New(w.db, w.keys)
	atomically := func(ctx context.Context, run func(context.Context) error) error {
		return tx.Do(ctx, w.db, tx.Options{NoRetry: true}, run)
	}
	if err := atomically(t.Context(), func(ctx context.Context) error {
		return store.Connect(
			ctx,
			connecting.Workspace{Account: w.account, App: "default", Environment: connecting.Commercial, TeamID: "T1", TeamName: "One", ConnectedAt: w.now},
			crypt.NewValue([]byte("bot-token")),
		)
	}); err != nil {
		t.Fatal(err)
	}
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
	chat := &gated{Chat: slack.NewChat(slack.New(slack.Hosts{connecting.Commercial: {API: fake.URL}}), store), entered: make(chan struct{}), let: make(chan struct{})}
	server := func() *posting.Service {
		return posting.New(posting.Deps{
			Name: "slack", System: "Slack", Store: store, Runs: run, Stacks: anyStack{}, Atomic: atomically, Public: "https://iw.example.com",
			Chat:    chat,
			Allowed: func(context.Context, kernel.AccountID) (bool, error) { return true, nil },
		})
	}
	message := func() port.Message {
		return port.Message{
			Delivery:   port.Delivery{Key: port.Key{Account: w.account.ULID, EventID: kernel.NewULID(), Sink: "slack", Target: "run/C1"}},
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
	all := fake.Messages("C1")
	if len(all) != 1 || !strings.Contains(string(all[0].Body), "FINISHED") {
		t.Fatalf("the channel has %+v, want one message that ends in FINISHED", all)
	}
	if n := w.count(t.Context(), "SELECT last_state_version FROM slack_messages"); n != len(run.states) {
		t.Errorf("the message is known to show transition %d", n)
	}
}
