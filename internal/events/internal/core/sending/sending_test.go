package sending_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/sending"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
)

var errStop = errors.New("stop")

type world struct {
	port.Occurrences
	message   port.Message
	missing   bool
	settled   bool
	sink      error
	fail      string
	state     port.State
	reason    string
	reported  []internalerror.Document
	space     string
	completed int
	counted   map[string]int64
	took      int
	remember  int
	unread    error
	refused   error
	sent      []string
}

func (w *world) render(_ context.Context, m port.Message) (port.Message, error) {
	if m.Target == port.ErrorTarget && m.Rule == nil {
		return m, nil
	}
	m.Rule = json.RawMessage(`"rendered"`)
	return m, w.unread
}

func (w *world) at(step string) error {
	if w.fail == step {
		return errStop
	}
	return nil
}

func (w *world) Message(context.Context, port.Key) (port.Message, bool, error) {
	return w.message, !w.missing, w.at("message")
}

func (w *world) Settle(_ context.Context, _ port.Key, state port.State, reason string, _ time.Time) (bool, error) {
	if !w.settled {
		w.state, w.reason = state, reason
	}
	return !w.settled, w.at("settle")
}

func (w *world) Append(_ context.Context, ev outbox.Event) (outbox.Event, error) {
	var doc internalerror.Document
	if err := json.Unmarshal(ev.Document, &doc); err != nil {
		return ev, err
	}
	w.reported, w.space = append(w.reported, doc), ev.Space
	return ev, w.at("append")
}

func (w *world) Add(_ context.Context, sink, outcome string, n int64) {
	w.counted[sink+" "+outcome] += n
}
func (w *world) Took(context.Context, string, time.Duration) { w.took++ }

type sink struct {
	name string
	w    *world
}

func (s sink) Name() string { return s.name }
func (s sink) Deliver(_ context.Context, m port.Message) (func(context.Context) error, error) {
	s.w.sent = append(s.w.sent, string(m.Rule))
	if m.Rule != nil && s.w.refused != nil {
		return nil, s.w.refused
	}
	return func(context.Context) error { s.w.remember++; return s.w.at("remember") }, s.w.sink
}

func newWorld(name string) *world {
	key := port.Key{Account: kernel.NewULID(), EventID: kernel.NewULID(), Sink: name, Target: "t"}
	return &world{
		counted: map[string]int64{},
		message: port.Message{
			Delivery:   port.Delivery{Key: key, Policy: kernel.NewULID(), State: port.Enqueued},
			Occurrence: port.Occurrence{Event: outbox.Event{Space: kernel.NewULID().String()}},
		},
	}
}

func (w *world) deliver(t *testing.T, attempt int) error {
	t.Helper()
	s := sending.New(sending.Deps{
		Store: w, Render: w.render, Sinks: []port.Sink{sink{"slack", w}, sink{"inbox", w}}, Inbox: "inbox", Events: w, Metrics: w,
		Atomic:   func(ctx context.Context, f func(context.Context) error) error { return f(ctx) },
		Complete: func(context.Context, queue.Job) error { w.completed++; return w.at("complete") },
	})
	payload, err := json.Marshal(w.message.Key)
	if err != nil {
		t.Fatal(err)
	}
	return s.Deliver(t.Context(), queue.Job{Account: w.message.Account, Payload: payload, Attempt: attempt, MaxAttempts: 5})
}

func TestUnitADeliveryEndsAsItsSinkAnswers(t *testing.T) {
	refused := errors.New("HTTP 404 channel_not_found: no such channel")
	for _, tt := range []struct {
		name    string
		sink    string
		answer  error
		attempt int
		state   port.State
		reason  string
		report  bool
		retried bool
	}{
		{name: "sent", sink: "slack", attempt: 1, state: port.Delivered},
		{name: "nowhere to go", sink: "slack", answer: &port.Skip{Reason: "No pull request."}, attempt: 1, state: port.Skipped, reason: "No pull request."},
		{name: "no such sink", sink: "teams", attempt: 1, state: port.Skipped, reason: "The destination is not available."},
		{name: "fails and is retried", sink: "slack", answer: refused, attempt: 4, retried: true},
		{name: "told to wait on its last attempt", sink: "slack", answer: queue.Snooze(time.Minute), attempt: 5, retried: true},
		{name: "fails its last attempt", sink: "slack", answer: refused, attempt: 5, state: port.Failed, reason: refused.Error(), report: true},
		{name: "refused for good", sink: "slack", answer: queue.Permanent(refused), attempt: 1, state: port.Failed, reason: refused.Error(), report: true},
		{name: "the inbox fails", sink: "inbox", answer: refused, attempt: 5, state: port.Failed, reason: refused.Error()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(tt.sink)
			w.sink = tt.answer
			err := w.deliver(t, tt.attempt)
			if tt.retried {
				if !errors.Is(err, tt.answer) || w.state != "" || w.completed != 0 || len(w.counted) != 0 {
					t.Errorf("%v, settled %q", err, w.state)
				}
				return
			}
			if err != nil || w.state != tt.state || w.reason != tt.reason || w.completed != 1 || w.counted[tt.sink+" "+string(tt.state)] != 1 {
				t.Errorf("%v, settled %q for %q, counted %v", err, w.state, w.reason, w.counted)
			}
			if (w.remember == 1) != (tt.state != port.Skipped) {
				t.Errorf("remembered %d times", w.remember)
			}
			if !tt.report {
				if len(w.reported) != 0 {
					t.Errorf("reported %+v", w.reported)
				}
				return
			}
			want := internalerror.Document{
				Error: "A notification to slack could not be sent.", Message: refused.Error(), Severity: internalerror.Error, Code: "delivery.slack",
				Component: internalerror.Component{Kind: internalerror.PolicyComponent, ID: w.message.Policy}, Cause: internalerror.Delivery,
			}
			if len(w.reported) != 1 || w.reported[0] != want || w.space != w.message.Event.Space {
				t.Errorf("reported %+v in %s", w.reported, w.space)
			}
		})
	}
}

func TestUnitAnEndedDeliveryIsNotSentAgain(t *testing.T) {
	for name, change := range map[string]func(*world){
		"delivered before": func(w *world) { w.message.State = port.Delivered },
		"pruned":           func(w *world) { w.missing = true },
	} {
		w := newWorld("slack")
		change(w)
		if err := w.deliver(t, 1); err != nil || w.took != 0 || w.state != "" {
			t.Errorf("%s: %v, sent %d times", name, err, w.took)
		}
	}
	w := newWorld("slack")
	w.settled = true
	if err := w.deliver(t, 1); err != nil || w.remember != 0 || len(w.counted) != 0 || w.completed != 1 {
		t.Errorf("settled by another worker meanwhile: %v, %+v", err, w)
	}
}

func TestUnitDeliveryFailuresAreAnswered(t *testing.T) {
	for _, step := range []string{"message", "settle", "remember", "complete"} {
		w := newWorld("slack")
		w.fail = step
		if err := w.deliver(t, 1); !errors.Is(err, errStop) {
			t.Errorf("%s: %v", step, err)
		}
	}
	w := newWorld("slack")
	w.fail, w.sink, w.message.Policy, w.message.Event.Space = "append", errStop, kernel.ULID{}, ""
	if err := w.deliver(t, 5); !errors.Is(err, errStop) || w.reported[0].Component.Kind != internalerror.Account {
		t.Errorf("report: %v, %+v", err, w.reported)
	}
	for _, payload := range []string{`[]`, `{}`} {
		if err := sending.New(sending.Deps{}).Deliver(t.Context(), queue.Job{Payload: json.RawMessage(payload)}); !(queue.Job{}).Ends(err) {
			t.Errorf("payload %s: %v", payload, err)
		}
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	w = newWorld("slack")
	w.sink = context.Canceled
	payload, err := json.Marshal(w.message.Key)
	if err != nil {
		t.Fatal(err)
	}
	s := sending.New(sending.Deps{Store: w, Render: w.render, Sinks: []port.Sink{sink{"slack", w}}, Metrics: w})
	if err := s.Deliver(ended, queue.Job{Account: w.message.Account, Payload: payload, Attempt: 5, MaxAttempts: 5}); !errors.Is(err, context.Canceled) || w.state != "" {
		t.Errorf("a worker that is stopping settles the delivery: %v, %q", err, w.state)
	}
}

func TestUnitEachDeliveryHasItsOwnJob(t *testing.T) {
	a := port.Key{Account: kernel.NewULID(), EventID: kernel.NewULID(), Sink: "slack", Target: "C1"}
	seen := map[string]bool{sending.UniqueKey(a): true}
	for _, change := range []func(*port.Key){
		func(k *port.Key) { k.Account = kernel.NewULID() }, func(k *port.Key) { k.EventID = kernel.NewULID() },
		func(k *port.Key) { k.Sink = "teams" }, func(k *port.Key) { k.Target = "C2" }, func(k *port.Key) { k.RuleIndex = 1 },
	} {
		b := a
		change(&b)
		if key := sending.UniqueKey(b); seen[key] {
			t.Errorf("%+v shares a job", b)
		} else {
			seen[key] = true
		}
	}
}

type markup struct{ sink }

func (markup) Escape(member, value string) string { return member + "=" + value }

func TestUnitTheSinkSaysHowAValueIsEscaped(t *testing.T) {
	for name, want := range map[string]string{"slack": "message=a", "webhook": ""} {
		w, got := newWorld(name), ""
		s := sending.New(sending.Deps{
			Store:    w,
			Sinks:    []port.Sink{markup{sink{"slack", w}}, sink{"webhook", w}},
			Metrics:  w,
			Atomic:   func(ctx context.Context, run func(context.Context) error) error { return run(ctx) },
			Complete: func(context.Context, queue.Job) error { return nil },
			Render: func(_ context.Context, m port.Message) (port.Message, error) {
				if m.Escape != nil {
					got = m.Escape("message", "a")
				}
				return m, nil
			},
		})
		payload, _ := json.Marshal(w.message.Key) //nolint:errchkjson // a key always encodes
		if err := s.Deliver(t.Context(), queue.Job{Account: w.message.Account, Payload: payload, Attempt: 1, MaxAttempts: 5}); err != nil || got != want {
			t.Errorf("%s escapes to %q, %v, want %q", name, got, err, want)
		}
	}
}

// TestUnitATemplateIsRenderedBeforeItIsSent checks that a sink gets the
// rendered rule, and nothing when it could not be rendered.
func TestUnitATemplateIsRenderedBeforeItIsSent(t *testing.T) {
	w := newWorld("slack")
	if err := w.deliver(t, 1); err != nil || len(w.sent) != 1 || w.sent[0] != `"rendered"` {
		t.Errorf("sent %q, %v", w.sent, err)
	}
	w = newWorld("slack")
	w.unread = queue.Permanent(errors.New("the template of message can't be rendered"))
	if err := w.deliver(t, 1); err != nil || len(w.sent) != 0 || w.state != port.Failed || w.reason != "the template of message can't be rendered" || len(w.reported) != 1 {
		t.Errorf("sent %q, %v, settled %q for %q, reported %+v", w.sent, err, w.state, w.reason, w.reported)
	}
	w = newWorld("slack")
	w.unread = errStop
	if err := w.deliver(t, 1); !errors.Is(err, errStop) || w.state != "" {
		t.Errorf("an unreadable log: %v, settled %q, want a retry", err, w.state)
	}
}

// TestUnitAnInternalErrorKeepsItsOwnWords has the rule that changes an
// internal error's entry fail before and at the inbox.
func TestUnitAnInternalErrorKeepsItsOwnWords(t *testing.T) {
	template := queue.Permanent(errors.New("the template of title can't be rendered"))
	for _, tt := range []struct {
		name            string
		attempt         int
		unread, refused error
		sent            []string
		retried         bool
	}{
		{name: "a bad template", attempt: 1, unread: template, sent: []string{""}},
		{name: "a rule the inbox refuses", attempt: 1, refused: queue.Permanent(errStop), sent: []string{`"rendered"`, ""}},
		{name: "a last attempt", attempt: 5, unread: errStop, sent: []string{""}},
		{name: "an attempt that is retried", attempt: 1, unread: errStop, retried: true},
	} {
		w := newWorld("inbox")
		w.message.Target, w.message.Rule = port.ErrorTarget, json.RawMessage(`{"title":"${{ x }}"}`)
		w.unread, w.refused = tt.unread, tt.refused
		err := w.deliver(t, tt.attempt)
		if tt.retried {
			if !errors.Is(err, errStop) || w.state != "" || len(w.sent) != 0 {
				t.Errorf("%s: %v, settled %q, sent %q", tt.name, err, w.state, w.sent)
			}
			continue
		}
		reason := errors.Join(tt.unread, tt.refused).Error()
		if err != nil || !slices.Equal(w.sent, tt.sent) || w.state != port.Failed || w.reason != reason || w.remember != 1 || len(w.reported) != 0 {
			t.Errorf("%s: %v, sent %q, settled %q for %q, remembered %d, reported %+v", tt.name, err, w.sent, w.state, w.reason, w.remember, w.reported)
		}
	}

	// The inbox is away for the entry's own words too.
	for attempt, state := range map[int]port.State{1: "", 5: port.Failed} {
		w := newWorld("inbox")
		w.message.Target, w.message.Rule = port.ErrorTarget, json.RawMessage(`{}`)
		w.unread, w.sink = template, errStop
		if err := w.deliver(t, attempt); errors.Is(err, errStop) != (attempt == 1) || w.state != state || w.remember != 0 {
			t.Errorf("attempt %d: %v, settled %q", attempt, err, w.state)
		}
	}
	// An entry a policy adds has no words of its own to keep.
	w := newWorld("inbox")
	w.message.Rule, w.unread = json.RawMessage(`{}`), template
	if err := w.deliver(t, 1); err != nil || len(w.sent) != 0 || w.state != port.Failed {
		t.Errorf("a rule's own entry: %v, sent %q, settled %q", err, w.sent, w.state)
	}
}
