package posting_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

var (
	errStop = errors.New("stop")
	now     = time.Date(2026, 5, 4, 3, 2, 1, 0, time.UTC)
)

// sent is one call of the chat system: a post, or an edit of the message on.
type sent struct {
	to posting.Destination
	on string
	c  posting.Content
}

// world is a channel, one run and what was posted. fail names the step that
// answers err.
type world struct {
	card   runsapi.RunCard
	rows   map[string]posting.Posted
	sent   []sent
	fail   string
	err    error
	denied bool
	gone   time.Time
	in     bool
}

type modules struct{ registryapi.Modules }

func (modules) Get(context.Context, kernel.AccountID, kernel.ULID) (registryapi.Module, error) {
	return registryapi.Module{Slug: "vpc", Name: "VPC"}, nil
}

func (w *world) at(step string) error {
	if w.fail == step {
		return w.err
	}
	return nil
}

func name(k posting.Key) string { return k.Channel + " " + k.Run.String() + " " + k.Thread }

func (w *world) OpenMessage(_ context.Context, k posting.Key, _ time.Time) error {
	if err := w.at("open"); err != nil {
		return err
	}
	if _, ok := w.rows[name(k)]; !ok {
		w.rows[name(k)] = posting.Posted{}
	}
	return nil
}

func (w *world) HoldMessage(_ context.Context, k posting.Key) (posting.Posted, error) {
	if !w.in {
		return posting.Posted{}, queue.ErrNoTransaction
	}
	return w.rows[name(k)], w.at("hold")
}

func (w *world) SaveMessage(_ context.Context, k posting.Key, p posting.Posted, at time.Time) error {
	if !w.in || !at.Equal(now) {
		return queue.ErrNoTransaction
	}
	w.rows[name(k)] = p
	return w.at("save")
}

func (w *world) ForgetMessage(_ context.Context, k posting.Key) error {
	if w.rows[name(k)].ID == "" {
		delete(w.rows, name(k))
	}
	return nil
}

func (w *world) Channels(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) ([]string, error) {
	return []string{"C1", "C2"}, w.at("channels")
}

func (w *world) Subscribed(_ context.Context, _ kernel.AccountID, owners []kernel.ULID) (map[kernel.ULID][]string, error) {
	return map[kernel.ULID][]string{owners[0]: {"ops"}}, w.at("subscribed")
}

func (w *world) PruneMessages(_ context.Context, before time.Time) error {
	w.gone = before
	return w.at("prune")
}

func (w *world) Post(_ context.Context, to posting.Destination, c posting.Content) (string, error) {
	if err := w.at("post"); err != nil {
		return "", err
	}
	w.sent = append(w.sent, sent{to: to, c: c})
	return "ts-" + strconv.Itoa(len(w.sent)), nil
}

func (w *world) Edit(_ context.Context, to posting.Destination, id string, c posting.Content) error {
	if err := w.at("edit"); err != nil {
		return err
	}
	w.sent = append(w.sent, sent{to: to, on: id, c: c})
	return nil
}

func (w *world) Card(_ context.Context, _ kernel.AccountID, run kernel.ULID) (runsapi.RunCard, error) {
	if run != w.card.ID {
		return runsapi.RunCard{}, runsapi.ErrCheckRunNotFound
	}
	return w.card, w.at("card")
}

func (w *world) ChangedResources(_ context.Context, _ kernel.AccountID, _ kernel.ULID, limit int) (runsapi.ChangedResources, error) {
	return runsapi.ChangedResources{Changes: []runsapi.ResourceChange{{Address: "a.b", Action: "ADD"}}, Total: limit + 1}, w.at("resources")
}

type stacks struct {
	stacksapi.Stacks
	w *world
}

func (s stacks) Get(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Stack, error) {
	return stacksapi.Stack{Slug: "network", Name: "Network"}, s.w.at("stack")
}

type failing struct {
	registryapi.Modules
	w *world
}

func (f failing) Get(ctx context.Context, a kernel.AccountID, id kernel.ULID) (registryapi.Module, error) {
	if err := f.w.at("module"); err != nil {
		return registryapi.Module{}, err
	}
	return modules{}.Get(ctx, a, id)
}

func newWorld() (*world, *posting.Service) {
	w := &world{rows: map[string]posting.Posted{}, err: errStop, card: runsapi.RunCard{
		ID: kernel.NewULID(), Stack: kernel.NewULID(), Type: kernel.RunTypeTracked, State: kernel.RunStateQueued, Sequence: 1, CommitMessage: "Add a bucket",
	}}
	return w, posting.New(posting.Deps{
		Name: "slack", System: "Slack", Store: w, Chat: w, Runs: w, Stacks: stacks{w: w}, Modules: failing{w: w}, Public: "https://iw.example.com",
		Allowed: func(context.Context, kernel.AccountID) (bool, error) { return !w.denied, w.at("allowed") },
		Atomic: func(ctx context.Context, run func(context.Context) error) error {
			before := w.in
			w.in = true
			defer func() { w.in = before }()
			return run(ctx)
		},
		Now: func() time.Time { return now },
	})
}

func (w *world) message(rule string) port.Message {
	doc, _ := json.Marshal(runsapi.Updated{Run: runsapi.UpdatedRun{ID: w.card.ID}}) //nolint:errchkjson // a run's document always encodes
	m := port.Message{
		Delivery:   port.Delivery{Key: port.Key{Account: kernel.NewULID(), Sink: "slack", Target: "policy/C1"}},
		Occurrence: port.Occurrence{Event: outbox.Event{Kind: runsapi.UpdatedKind, Document: doc}},
		Text:       func(_ context.Context, template string) (string, error) { return "rendered: " + template, w.at("text") },
	}
	if rule != "" {
		m.Rule = json.RawMessage(rule)
	}
	return m
}

func deliver(t *testing.T, s *posting.Service, m port.Message) {
	t.Helper()
	if after, err := s.Deliver(t.Context(), m); err != nil || after != nil {
		t.Fatal(after != nil, err)
	}
}

func TestUnitARunHasOneMessageThatFollowsIt(t *testing.T) {
	w, s := newWorld()
	states := make([]string, 0, 4)
	for i, state := range []kernel.RunState{kernel.RunStateQueued, kernel.RunStateUnconfirmed, kernel.RunStateApplying, kernel.RunStateFinished} {
		w.card.State, w.card.Sequence = state, int64(i+1)
		deliver(t, s, w.message(""))
	}
	for i, one := range w.sent {
		states = append(states, one.c.Run.State)
		if (i == 0) != (one.on == "") || i > 0 && one.on != "ts-1" || one.to.Channel != "C1" || one.c.Run.Stack.Text != "Network" {
			t.Errorf("call %d is %+v", i, one)
		}
	}
	if want := []string{"QUEUED", "UNCONFIRMED", "APPLYING", "FINISHED"}; !slices.Equal(states, want) {
		t.Errorf("the message showed %v, want %v", states, want)
	}
}

func TestUnitALateDeliveryChangesNothing(t *testing.T) {
	w, s := newWorld()
	w.card.State, w.card.Sequence = kernel.RunStateFinished, 9
	first := w.message("")
	deliver(t, s, first)
	deliver(t, s, w.message(`{"channel_id":"C1"}`))
	w.card.State, w.card.Sequence = kernel.RunStateApplying, 8
	deliver(t, s, first)
	if len(w.sent) != 1 || w.sent[0].c.Run.State != "FINISHED" {
		t.Errorf("sent %+v", w.sent)
	}
}

func TestUnitAModulesRunNamesItsModule(t *testing.T) {
	w, s := newWorld()
	w.card.IsModule = true
	deliver(t, s, w.message(""))
	if m := w.sent[0].c.Run; m.Stack != (runmessage.Link{Text: "VPC", URL: "https://iw.example.com/module/vpc"}) {
		t.Errorf("message %+v", m)
	}
}

func TestUnitAWrittenMessageIsPostedEachTime(t *testing.T) {
	w, s := newWorld()
	for range 2 {
		deliver(t, s, w.message(`{"channel_id":"C1","message":"Look","mention_users":["U1"],"mention_groups":["S1"]}`))
	}
	want := sent{to: posting.Destination{Account: w.sent[0].to.Account, Channel: "C1"}, c: posting.Content{Text: "Look", Written: true}}
	if len(w.sent) != 2 || !reflect.DeepEqual(w.sent[0], want) || len(w.rows) != 0 {
		t.Errorf("sent %+v, want twice %+v; kept %v", w.sent, want, w.rows)
	}
}

func TestUnitAThreadsMessagesReplyToItsFirst(t *testing.T) {
	w, s := newWorld()
	for _, rule := range []string{
		`{"channel_id":"C1","message":"One","thread_key":"k"}`, `{"channel_id":"C1","message":"Two","thread_key":"k"}`,
		`{"channel_id":"C1","message":"Other","thread_key":"l"}`, `{"channel_id":"C1","thread_key":"k"}`, `{"channel_id":"C1","message":"Three","thread_key":"k"}`,
	} {
		deliver(t, s, w.message(rule))
	}
	threads := make([]string, 0, len(w.sent))
	for _, one := range w.sent {
		threads = append(threads, one.to.Thread)
	}
	if want := []string{"", "ts-1", "", "ts-1", "ts-1"}; !slices.Equal(threads, want) {
		t.Errorf("replies to %q, want %q", threads, want)
	}
	w.card.Sequence++
	deliver(t, s, w.message(`{"channel_id":"C1","thread_key":"k"}`))
	if last := w.sent[len(w.sent)-1]; last.on != "ts-4" {
		t.Errorf("the run's message in the thread is not edited: %+v", last)
	}
}

func TestUnitTheRunsMessageKeepsItsMentions(t *testing.T) {
	w, s := newWorld()
	want := posting.Mentions{Users: []string{"U1"}, Groups: []string{"S1"}}
	deliver(t, s, w.message(`{"channel_id":"C1","mention_users":["U1"],"mention_groups":["S1"]}`))
	w.card.Sequence++
	deliver(t, s, w.message(""))
	for i, one := range w.sent {
		if !reflect.DeepEqual(one.c.Mentions, want) {
			t.Errorf("call %d mentions %+v", i, one.c.Mentions)
		}
	}
}

func TestUnitWhatIsNoRunIsPostedInWords(t *testing.T) {
	w, s := newWorld()
	m := w.message(`{"channel_id":"C1","message":" ","mention_users":["U1"]}`)
	m.Event.Kind = internalerror.Kind
	deliver(t, s, m)
	c := w.sent[0].c
	if !strings.HasPrefix(c.Text, "rendered: ${{ event.internal_error.error }}") || c.Written || c.Run != nil || !slices.Equal(c.Mentions.Users, []string{"U1"}) {
		t.Errorf("content %+v", c)
	}
}

func TestUnitWhatADeliveryComesTo(t *testing.T) {
	refusal := func(later bool, after time.Duration) error {
		return &port.ChatError{System: "Slack", Call: "chat.postMessage", Code: "channel_not_found", Later: later, After: after}
	}
	const skipped, lasting, waiting, again = "skipped", "lasting", "waiting", "again"
	for _, tc := range []struct {
		name, step string
		err        error
		set        func(*world, *port.Message)
		want       string
		says       string
	}{
		{"no entitlement", "", nil, func(w *world, _ *port.Message) { w.denied = true }, skipped, "does not have Slack"},
		{"an unreadable entitlement", "allowed", errStop, nil, again, "stop"},
		{"no channel", "", nil, func(_ *world, m *port.Message) { m.Target = "policy" }, lasting, "names no channel"},
		{"a rule that is none", "", nil, func(_ *world, m *port.Message) { m.Rule = json.RawMessage(`[]`) }, lasting, "can't be read"},
		{"a document that is none", "", nil, func(_ *world, m *port.Message) { m.Event.Document = json.RawMessage(`[]`) }, lasting, "decode the event's run"},
		{"words that can't be rendered", "text", errStop, func(_ *world, m *port.Message) { m.Event.Kind = internalerror.Kind }, again, "stop"},
		{"a run that is gone", "", nil, func(w *world, _ *port.Message) { w.card.ID = kernel.NewULID() }, skipped, "run is gone"},
		{"a stack that is gone", "stack", stacksapi.ErrNotFound, nil, skipped, "run is gone"},
		{"a module that is gone", "module", registryapi.ErrNotFound, func(w *world, _ *port.Message) { w.card.IsModule = true }, skipped, "run is gone"},
		{"no workspace", "open", posting.ErrNotConnected, nil, lasting, "not connected"},
		{"no team with the channel", "open", posting.ErrNoChannel, nil, lasting, "has the channel"},
		{"a message another delivery holds", "hold", posting.ErrBusy, nil, waiting, "1s"},
		{"a store that is away", "hold", errStop, nil, again, "stop"},
		{"a row that can't be written", "save", errStop, nil, again, "stop"},
		{"a refusal that lasts", "post", refusal(false, 0), nil, lasting, "Slack answered channel_not_found to chat.postMessage"},
		{"a refusal that passes", "post", refusal(true, 0), nil, again, "channel_not_found"},
		{"a refusal that says when", "post", refusal(true, 7*time.Second), nil, waiting, "7s"},
		{"a refusal that says too long", "post", refusal(true, 48*time.Hour), nil, waiting, "1h0m0s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, s := newWorld()
			m := w.message("")
			w.fail, w.err = tc.step, tc.err
			if tc.set != nil {
				tc.set(w, &m)
			}
			_, err := s.Deliver(t.Context(), m)
			if err == nil {
				t.Fatal("delivered")
			}
			skip, isSkip := errors.AsType[*port.Skip](err)
			got, text := again, err.Error()
			switch {
			case isSkip:
				got, text = skipped, skip.Reason
			case strings.HasPrefix(text, "snoozed for "):
				got = waiting
			case queue.Job{}.Ends(err):
				got = lasting
			}
			if got != tc.want || !strings.Contains(text, tc.says) {
				t.Errorf("%s: %s, want %s: %s", got, text, tc.want, tc.says)
			}
			if tc.name == "a refusal that lasts" && len(w.rows) != 0 {
				t.Errorf("a message that can't be posted is kept: %v", w.rows)
			}
		})
	}
}

func TestUnitAMessageDeletedByAPersonStaysDeleted(t *testing.T) {
	w, s := newWorld()
	deliver(t, s, w.message(""))
	w.card.Sequence++
	w.fail, w.err = "edit", posting.ErrDeleted
	_, err := s.Deliver(t.Context(), w.message(""))
	if skip, ok := errors.AsType[*port.Skip](err); !ok || skip.Reason != "The message was deleted in Slack." || len(w.sent) != 1 {
		t.Errorf("%v; sent %+v", err, w.sent)
	}
}

func TestUnitFollowAnswersOnlyAnEntitledAccount(t *testing.T) {
	w, s := newWorld()
	follow := func() ([]string, error) {
		return s.Follow(t.Context(), kernel.NewAccountID(), kernel.NewULID(), kernel.NewULID())
	}
	if got, err := follow(); err != nil || !slices.Equal(got, []string{"C1", "C2"}) || s.Name() != "slack" {
		t.Errorf("follows %v, %v", got, err)
	}
	w.fail = "allowed"
	if _, err := follow(); !errors.Is(err, errStop) {
		t.Error(err)
	}
	w.fail, w.denied = "", true
	if got, err := follow(); err != nil || got != nil {
		t.Errorf("without the entitlement %v, %v", got, err)
	}
	stack := kernel.NewULID()
	if got, err := s.Subscribed(t.Context(), kernel.NewAccountID(), []kernel.ULID{stack}); err != nil || !slices.Equal(got[stack], []string{"ops"}) {
		t.Errorf("subscribed %v, %v", got, err)
	}
	if err := s.Prune(t.Context()); err != nil || !w.gone.Equal(now.Add(-posting.Kept)) {
		t.Errorf("pruned before %s: %v", w.gone, err)
	}
}

func (*world) Escape(text string) string { return "plain(" + text + ")" }

func TestUnitOnlyAMessageIsMarkup(t *testing.T) {
	_, s := newWorld()
	for member, want := range map[string]string{
		"message": "plain(a & b)", "thread_key": "a & b", "channel_id": "a & b", "mention_users[0]": "a & b", "mention_groups[0]": "a & b",
	} {
		if got := s.Escape(member, "a & b"); got != want {
			t.Errorf("a value in %s is %q, want %q", member, got, want)
		}
	}
}
