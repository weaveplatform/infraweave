package shipping_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/calling"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/shipping"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
)

var (
	errDown    = errors.New("away")
	errRefused = errors.New("HTTP 500")
	start      = time.Date(2026, 5, 4, 3, 2, 1, 0, time.UTC)
)

// world is one account's trail, its audit webhook and what the webhook was
// sent. fail names the step that answers errDown.
type world struct {
	t        *testing.T
	account  kernel.AccountID
	endpoint calling.Endpoint
	gone     bool
	ended    bool
	denied   bool
	fail     string
	now      time.Time

	items    []shipping.Item
	cursor   shipping.Cursor
	runs     []shipping.Item
	due      []shipping.Line
	enqueued []shipping.Line
	placed   int

	answers  []calling.Answer
	sent     []calling.Call
	to       []calling.Endpoint
	recorded int
	reports  []internalerror.Document
	lags     []time.Duration
	moved    bool
	onCall   func()
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, account: kernel.NewAccountID(), now: start}
	w.endpoint = calling.Endpoint{ID: kernel.NewULID(), Account: w.account, URL: "https://hooks.example.com", Enabled: true}
	return w
}

func (w *world) at(step string) error {
	if w.fail == step {
		return errDown
	}
	return nil
}

// entry adds an entry of action to the trail.
func (w *world) entry(action string) {
	id := kernel.NewULID()
	w.items = append(w.items, shipping.Item{
		Position: int64(len(w.items) + 1), ID: id, At: start.Add(-time.Minute),
		Entry: &kernel.AuditEntry{ID: id, Action: action, Actor: kernel.AuditActor{Username: "oidc::octo"}},
	})
}

func (w *world) Due(context.Context, time.Time) ([]shipping.Line, error) { return w.due, w.at("due") }

func (w *world) Cursor(context.Context, shipping.Line) (shipping.Cursor, bool, error) {
	return w.cursor, !w.ended, w.at("cursor")
}

func (w *world) Place(context.Context, kernel.AccountID) error {
	w.placed++
	return w.at("place")
}

func (w *world) Items(_ context.Context, _ kernel.AccountID, after int64, runs bool, limit int) ([]shipping.Item, error) {
	var out []shipping.Item
	for _, item := range w.items {
		if item.Position > after && (runs || item.Entry != nil) && len(out) < limit {
			out = append(out, item)
		}
	}
	return out, w.at("items")
}

func (w *world) Advance(_ context.Context, _ shipping.Line, from, to int64) (bool, error) {
	if w.moved || w.cursor.Position != from {
		return false, nil
	}
	w.cursor = shipping.Cursor{Position: to}
	return true, w.at("advance")
}

func (w *world) Defer(_ context.Context, _ shipping.Line, _ int64, attempts int, until time.Time) (bool, error) {
	w.cursor.Attempts, w.cursor.RetryAt = attempts, until
	return true, w.at("defer")
}

func (w *world) AuditEndpoint(context.Context, kernel.AccountID) (calling.Endpoint, error) {
	if w.gone {
		return calling.Endpoint{}, webhooks.ErrNotFound
	}
	return w.endpoint, w.at("endpoint")
}

func (w *world) WantsRuns(context.Context, kernel.AccountID) (bool, error) {
	return w.endpoint.Runs, w.at("wants")
}

func (w *world) KeepRun(_ context.Context, _ kernel.AccountID, item shipping.Item) error {
	w.runs = append(w.runs, item)
	return w.at("keep")
}

func (w *world) Call(_ context.Context, ep calling.Endpoint, c calling.Call) calling.Answer {
	w.sent, w.to = append(w.sent, c), append(w.to, ep)
	if w.onCall != nil {
		w.onCall()
	}
	if len(w.answers) == 0 {
		return calling.Answer{}
	}
	next := w.answers[0]
	w.answers = w.answers[1:]
	return next
}

func (w *world) Record(context.Context, calling.Attempt) error {
	w.recorded++
	return w.at("record")
}

func (w *world) RunPayload(context.Context, outbox.Event) (json.RawMessage, error) {
	return json.RawMessage(`{"state":"READY"}`), w.at("payload")
}

func (w *world) Append(_ context.Context, ev outbox.Event) (outbox.Event, error) {
	var doc internalerror.Document
	if err := json.Unmarshal(ev.Document, &doc); err != nil {
		return ev, err
	}
	w.reports = append(w.reports, doc)
	return ev, w.at("report")
}

func (w *world) Shipped(_ context.Context, lag time.Duration) { w.lags = append(w.lags, lag) }

func (w *world) atomic(ctx context.Context, run func(context.Context) error) error { return run(ctx) }

func (w *world) webhook() *shipping.Webhook {
	return shipping.NewWebhook(shipping.WebhookDeps{
		Calls: w, Store: w, Events: w, Atomic: w.atomic, MaxAttempts: 3,
		Payloads: shipping.Payloads{
			Slug: func(context.Context, kernel.AccountID) (string, error) { return "acme", w.at("slug") },
			Roles: func(context.Context, kernel.AccountID, kernel.ULID) ([]string, error) {
				return []string{"space-admin"}, w.at("roles")
			},
		},
	})
}

func (w *world) service() *shipping.Service {
	return shipping.New(shipping.Deps{
		Store: w, Receivers: map[string]shipping.Receiver{shipping.ToWebhook: w.webhook()}, Atomic: w.atomic, Metrics: w,
		Allowed: func(context.Context, kernel.AccountID) (bool, error) { return !w.denied, w.at("allowed") },
		Enqueue: func(_ context.Context, l shipping.Line) error {
			w.enqueued = append(w.enqueued, l)
			return w.at("enqueue")
		},
		Now: func() time.Time { return w.now },
	})
}

func (w *world) ship() error {
	w.t.Helper()
	payload, err := json.Marshal(shipping.Line{Account: w.account, Receiver: w.endpoint.ID, Kind: shipping.ToWebhook})
	if err != nil {
		w.t.Fatal(err)
	}
	return w.service().Ship(w.t.Context(), queue.Job{Payload: payload})
}

func (w *world) actions() string {
	out := make([]string, 0, len(w.sent))
	for _, c := range w.sent {
		var p shipping.Payload
		if err := json.Unmarshal(c.Body, &p); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, p.Action)
	}
	return strings.Join(out, ",")
}

func refusal() calling.Answer { return calling.Answer{Failure: errRefused} }

func TestUnitAnEntryShipsOnlyAfterTheOneBeforeIt(t *testing.T) {
	w := newWorld(t)
	w.entry("a")
	w.entry("b")
	w.answers = []calling.Answer{refusal()}
	if err := w.ship(); err != nil {
		t.Fatal(err)
	}
	if got := w.actions(); got != "a" || w.cursor != (shipping.Cursor{Attempts: 1, RetryAt: start.Add(10 * time.Second)}) || w.recorded != 1 {
		t.Fatalf("sent %s, cursor %+v, %d attempts recorded", got, w.cursor, w.recorded)
	}
	// Until the wait is over nothing is sent.
	if err := w.ship(); err != nil || len(w.sent) != 1 {
		t.Fatalf("sent %d requests, %v", len(w.sent), err)
	}
	w.now = start.Add(11 * time.Second)
	if err := w.ship(); err != nil {
		t.Fatal(err)
	}
	if got := w.actions(); got != "a,a,b" || w.cursor != (shipping.Cursor{Position: 2}) || w.sent[0].Delivery != w.sent[1].Delivery || w.sent[0].Kind != "audit_trail" {
		t.Errorf("sent %s, cursor %+v", got, w.cursor)
	}
	if !slices.Equal(w.lags, []time.Duration{71 * time.Second, 71 * time.Second}) {
		t.Errorf("lags %v", w.lags)
	}
}

func TestUnitTheWaitDoublesToAnHour(t *testing.T) {
	for attempts, want := range map[int]time.Duration{0: 10 * time.Second, 1: 20 * time.Second, 2: 40 * time.Second} {
		if got := waited(t, attempts, 0, 100); got != want {
			t.Errorf("after %d failures it waits %s, want %s", attempts+1, got, want)
		}
	}
	if got := waited(t, 17, 0, 100); got != time.Hour {
		t.Errorf("the eighteenth wait is %s", got)
	}
	if got := waited(t, 2, 7*time.Second, 100); got != 7*time.Second {
		t.Errorf("an endpoint that asks for 7 seconds is left alone for %s", got)
	}
	if got := waited(t, 2, 48*time.Hour, 100); got != time.Hour {
		t.Errorf("an endpoint that asks for two days is left alone for %s", got)
	}
}

// waited is the wait after one more failure than attempts.
func waited(t *testing.T, attempts int, asked time.Duration, most int) time.Duration {
	t.Helper()
	w := newWorld(t)
	w.entry("a")
	w.cursor.Attempts = attempts
	hook := shipping.NewWebhook(shipping.WebhookDeps{
		Calls: w, Store: w, Events: w, Atomic: w.atomic, MaxAttempts: most,
		Payloads: shipping.Payloads{Slug: func(context.Context, kernel.AccountID) (string, error) { return "acme", nil }},
	})
	s := shipping.New(shipping.Deps{
		Store: w, Receivers: map[string]shipping.Receiver{shipping.ToWebhook: hook}, Atomic: w.atomic, Metrics: w,
		Allowed: func(context.Context, kernel.AccountID) (bool, error) { return true, nil }, Now: func() time.Time { return start },
	})
	w.answers = []calling.Answer{{Failure: errRefused, After: asked}}
	payload, err := json.Marshal(shipping.Line{Account: w.account, Receiver: w.endpoint.ID, Kind: shipping.ToWebhook})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Ship(t.Context(), queue.Job{Payload: payload}); err != nil {
		t.Fatal(err)
	}
	return w.cursor.RetryAt.Sub(start)
}

func TestUnitAnEntryIsGivenUpAtItsLastAttempt(t *testing.T) {
	w := newWorld(t)
	w.entry("stack.create")
	w.entry("b")
	w.cursor.Attempts = 2
	w.answers = []calling.Answer{refusal()}
	if err := w.ship(); err != nil {
		t.Fatal(err)
	}
	if got := w.actions(); got != "stack.create,b" || w.cursor.Position != 2 || w.recorded != 2 || len(w.reports) != 1 {
		t.Fatalf("sent %s, cursor %+v, %d recorded, reports %+v", got, w.cursor, w.recorded, w.reports)
	}
	if r := w.reports[0]; r.Cause != internalerror.Delivery || !strings.Contains(r.Message, "stack.create") || !strings.Contains(r.Message, "HTTP 500") {
		t.Errorf("reported %+v", r)
	}
	// A request nobody can send is not tried twice, and leaves no attempt.
	w = newWorld(t)
	w.endpoint.Runs = true
	w.items = []shipping.Item{{Position: 1, ID: kernel.NewULID(), At: start, Run: json.RawMessage(`{}`)}}
	w.answers = []calling.Answer{{Failure: errRefused, Unsendable: true}}
	if err := w.ship(); err != nil || w.recorded != 0 || w.cursor.Position != 1 || len(w.reports) != 1 || !strings.Contains(w.reports[0].Message, "run.state_changed") {
		t.Errorf("%v, %d recorded, cursor %+v, reports %+v", err, w.recorded, w.cursor, w.reports)
	}
}

func TestUnitNothingShipsToAReceiverThatTakesNothing(t *testing.T) {
	for name, change := range map[string]func(*world){
		"the line has ended":         func(w *world) { w.ended = true },
		"the webhook is gone":        func(w *world) { w.gone = true },
		"the webhook is off":         func(w *world) { w.endpoint.Enabled = false },
		"the account lacks the tier": func(w *world) { w.denied = true },
		"nothing waits":              func(w *world) { w.items = nil },
	} {
		w := newWorld(t)
		w.entry("a")
		change(w)
		if err := w.ship(); err != nil || len(w.sent) != 0 || w.cursor.Position != 0 {
			t.Errorf("%s: sent %d, cursor %+v, %v", name, len(w.sent), w.cursor, err)
		}
	}
	// Another webhook than the line's is not the line's.
	w := newWorld(t)
	w.entry("a")
	out, err := w.webhook().Open(t.Context(), shipping.Line{Account: w.account, Receiver: kernel.NewULID()})
	if out != nil || err != nil {
		t.Errorf("opened %v, %v", out, err)
	}
}

func TestUnitAStoppingServerCountsNoAttempt(t *testing.T) {
	w := newWorld(t)
	w.entry("a")
	w.answers = []calling.Answer{refusal()}
	ctx, cancel := context.WithCancel(t.Context())
	w.onCall = cancel
	payload, err := json.Marshal(shipping.Line{Account: w.account, Receiver: w.endpoint.ID, Kind: shipping.ToWebhook})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.service().Ship(ctx, queue.Job{Payload: payload}); !errors.Is(err, context.Canceled) {
		t.Errorf("the job ends with %v", err)
	}
	if w.cursor != (shipping.Cursor{}) || w.recorded != 0 {
		t.Errorf("cursor %+v, %d recorded", w.cursor, w.recorded)
	}
}

func TestUnitALineThatMovedMeanwhileIsLeft(t *testing.T) {
	w := newWorld(t)
	w.entry("a")
	w.entry("b")
	w.moved = true
	if err := w.ship(); err != nil || w.actions() != "a" {
		t.Errorf("sent %s, %v", w.actions(), err)
	}
}

func TestUnitShippingReportsWhatFails(t *testing.T) {
	for _, step := range []string{"allowed", "cursor", "endpoint", "place", "items", "slug", "roles", "record", "advance"} {
		w := newWorld(t)
		w.entry("a")
		w.items[0].Entry.Actor.Stack = kernel.NewULID()
		w.fail = step
		if err := w.ship(); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", step, err)
		}
	}
	for step, attempts := range map[string]int{"defer": 0, "report": 2} {
		w := newWorld(t)
		w.entry("a")
		w.cursor.Attempts, w.fail, w.answers = attempts, step, []calling.Answer{refusal()}
		if err := w.ship(); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", step, err)
		}
	}
	s := newWorld(t).service()
	for _, payload := range []string{`[]`, `{"kind":"pigeon"}`} {
		if err := s.Ship(t.Context(), queue.Job{Payload: json.RawMessage(payload)}); err == nil {
			t.Errorf("shipped %s", payload)
		}
	}
}

func TestUnitASweepEnqueuesEveryLineThatIsDue(t *testing.T) {
	w := newWorld(t)
	w.due = []shipping.Line{{Receiver: kernel.NewULID()}, {Receiver: kernel.NewULID()}}
	if err := w.service().Sweep(t.Context()); err != nil || !slices.Equal(w.enqueued, w.due) {
		t.Errorf("enqueued %+v, %v", w.enqueued, err)
	}
	w.enqueued, w.fail = nil, "enqueue"
	if err := w.service().Sweep(t.Context()); !errors.Is(err, errDown) || len(w.enqueued) != 2 {
		t.Errorf("enqueued %d, %v", len(w.enqueued), err)
	}
	w.fail = "due"
	if err := w.service().Sweep(t.Context()); !errors.Is(err, errDown) {
		t.Errorf("without the lines: %v", err)
	}
	if err := shipping.New(shipping.Deps{Store: newWorld(t)}).Sweep(t.Context()); err != nil {
		t.Errorf("with nothing due: %v", err)
	}
}

func TestUnitPayload(t *testing.T) {
	w := newWorld(t)
	w.endpoint.Runs = true
	at := time.UnixMilli(1_674_124_447_947)
	id := kernel.NewULID()
	w.items = []shipping.Item{
		{Position: 1, ID: id, At: at, Entry: &kernel.AuditEntry{
			ID: id, Action: "stack.create", Operation: "stackCreate", RemoteIP: "192.0.2.1", Body: json.RawMessage(`{"name":"a<b"}`),
			Actor: kernel.AuditActor{Username: "infraweave", Stack: kernel.NewULID()},
		}},
		{Position: 2, ID: kernel.NewULID(), At: at, Entry: &kernel.AuditEntry{Action: "slack.disconnect", Actor: kernel.AuditActor{Username: "oidc::octo"}}},
		{Position: 3, ID: kernel.NewULID(), At: at, Run: json.RawMessage(`{"state":"READY"}`)},
	}
	if err := w.ship(); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`{"account":"acme","action":"stack.create","actor":"infraweave","actor_roles":["space-admin"],"context":{"mutation":"stackCreate"},` +
			`"data":{"name":"a<b"},"remoteIP":"192.0.2.1","timestamp":1674124447947}`,
		`{"account":"acme","action":"slack.disconnect","actor":"oidc::octo","context":{},"data":null,"remoteIP":"","timestamp":1674124447947}`,
		`{"account":"acme","action":"run.state_changed","actor":"infraweave","context":{},"data":{"state":"READY"},"remoteIP":"","timestamp":1674124447947}`,
	}
	if len(w.sent) != len(want) {
		t.Fatalf("sent %d requests", len(w.sent))
	}
	for i, c := range w.sent {
		if string(c.Body) != want[i] {
			t.Errorf("request %d is\n%s\nwant\n%s", i+1, c.Body, want[i])
		}
	}
}

func TestUnitABodyThatIsNoJSONIsReported(t *testing.T) {
	w := newWorld(t)
	w.entry("a")
	w.items[0].Entry.Body = json.RawMessage(`{`)
	if err := w.ship(); err == nil || len(w.sent) != 0 {
		t.Errorf("sent %d, %v", len(w.sent), err)
	}
}

func header(name, value string) webhooks.Header {
	return webhooks.Header{Name: name, Value: crypt.NewValue([]byte(value))}
}

func TestUnitVerifyingUsesTheNewSettingsOverTheStoredOnes(t *testing.T) {
	stored, fresh := crypt.NewValue([]byte("stored")), crypt.NewValue([]byte("fresh"))
	w := newWorld(t)
	w.endpoint.Secret, w.endpoint.Headers = &stored, []webhooks.Header{header("X-A", "1"), header("X-B", "2")}
	e := kernel.AuditEntry{ID: kernel.NewULID(), Action: "audit_trail_webhook.set", CreatedAt: start}
	ch := webhooks.AuditChange{Account: w.account, ID: w.endpoint.ID, Endpoint: "https://other.example.com", Headers: []webhooks.Header{header("X-B", "3")}}
	if err := w.webhook().Verify(t.Context(), ch, e); err != nil {
		t.Fatal(err)
	}
	got := w.to[0]
	if got.URL != ch.Endpoint || string(got.Secret.Reveal()) != "stored" || len(got.Headers) != 2 || string(got.Headers[1].Value.Reveal()) != "3" {
		t.Errorf("sent to %+v", got)
	}
	w.gone, ch.Secret = true, &fresh
	if err := w.webhook().Verify(t.Context(), ch, e); err != nil || string(w.to[1].Secret.Reveal()) != "fresh" || w.recorded != 0 {
		t.Errorf("sent to %+v, %d recorded, %v", w.to[1], w.recorded, err)
	}
	w.answers = []calling.Answer{refusal()}
	refused, ok := errors.AsType[*webhooks.Unverified](w.webhook().Verify(t.Context(), ch, e))
	if !ok || refused.Why != "HTTP 500" {
		t.Errorf("a refusal is %v", refused)
	}
	w.gone = false
	for _, step := range []string{"endpoint", "slug"} {
		w.fail = step
		if err := w.webhook().Verify(t.Context(), ch, e); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", step, err)
		}
	}
}

func TestUnitFarewellSendsToTheEndpointAsItWas(t *testing.T) {
	w := newWorld(t)
	was := w.endpoint
	send, err := w.webhook().Farewell(t.Context(), w.account)
	if err != nil {
		t.Fatal(err)
	}
	w.endpoint, w.gone = calling.Endpoint{}, true
	send(t.Context(), kernel.AuditEntry{ID: kernel.NewULID(), Action: "audit_trail_webhook.delete"})
	if w.actions() != "audit_trail_webhook.delete" || !reflect.DeepEqual(w.to[0], was) || w.recorded != 1 {
		t.Errorf("sent %s to %+v, %d recorded", w.actions(), w.to, w.recorded)
	}
	w.answers = []calling.Answer{{Failure: errRefused, Unsendable: true}}
	send(t.Context(), kernel.AuditEntry{})
	if w.recorded != 1 {
		t.Errorf("%d recorded", w.recorded)
	}
	if _, err := w.webhook().Farewell(t.Context(), w.account); !errors.Is(err, webhooks.ErrNotFound) {
		t.Errorf("without a webhook: %v", err)
	}
}

func TestUnitRunChangesAreKeptForAWebhookThatIncludesThem(t *testing.T) {
	w := newWorld(t)
	event := outbox.Event{Account: w.account.ULID, ID: kernel.NewULID(), OccurredAt: start}
	if err := w.webhook().Changed(t.Context(), event); err != nil || len(w.runs) != 0 {
		t.Errorf("kept %+v, %v", w.runs, err)
	}
	w.endpoint.Runs = true
	if err := w.webhook().Changed(t.Context(), event); err != nil || len(w.runs) != 1 {
		t.Fatalf("kept %+v, %v", w.runs, err)
	}
	if got := w.runs[0]; got.ID != event.ID || !got.At.Equal(start) || string(got.Run) != `{"state":"READY"}` {
		t.Errorf("kept %+v", got)
	}
	for _, step := range []string{"wants", "payload", "keep"} {
		w.fail = step
		if err := w.webhook().Changed(t.Context(), event); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", step, err)
		}
	}
}
