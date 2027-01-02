package assembly

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/routing"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/sending"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/schema"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/test/deps"
)

func TestMain(m *testing.M) { os.Exit(sqltest.Main(m, schema.Stream(), pg.Stream())) }

// server is one replica's events domain with running queue workers, over
// the database, outbox and policies the other replicas share.
type server struct {
	domain *Domain
	box    *outbox.Outbox
}

type world struct {
	// inbox has the servers run the inbox itself in place of a recorder.
	inbox bool
	// webhooks has them run every sink of the domain.
	webhooks bool

	t       *testing.T
	db      *pgxpool.Pool
	keys    *crypt.Keyring
	jobs    *queue.Queue
	account kernel.AccountID
	policy  kernel.ULID
	objects *objects

	mu        sync.Mutex
	evaluated []string
	sent      []port.Message
	busy      int64
	headers   map[string]string
	rules     []policyapi.InboxMessage
	now       time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	db := sqltest.Open(t).Primary()
	provider, err := kek.NewLocal(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	keys, err := crypt.Load(t.Context(), db, provider)
	if err != nil {
		t.Fatal(err)
	}
	return &world{
		t: t, db: db, keys: keys, jobs: queue.New(db), account: kernel.NewAccountID(), policy: kernel.NewULID(), now: time.Now(), objects: &objects{kept: map[string][]byte{}},
		headers: map[string]string{"X-Token": "header-secret of ${{ event.account.name }}"},
	}
}

// Evaluate is one notification policy in the account's top space that
// sends every event to the pager twice.
func (w *world) Evaluate(ctx context.Context, req policyapi.EvaluationRequest) (policyapi.Evaluation, error) {
	if _, err := req.BuildInput(ctx); err != nil {
		return policyapi.Evaluation{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.evaluated = append(w.evaluated, req.Target.ID.String())
	return policyapi.Evaluation{HasPolicies: true, Notification: &policyapi.NotificationDecision{Inbox: w.rules, Webhook: []policyapi.WebhookMessage{
		{RuleOf: policyapi.RuleOf{Policy: w.policy}, EndpointID: "pager", Headers: w.headers},
		{RuleOf: policyapi.RuleOf{Policy: w.policy, Index: 1}, EndpointID: "pager"},
	}}}, nil
}

func (*world) BuildNotificationInput(_ context.Context, f policyapi.NotificationFacts) (json.RawMessage, error) {
	return json.RawMessage(`{"account":{"name":"` + f.AccountName + `"}}`), nil
}

func (*world) Slug(context.Context, kernel.AccountID) (string, error) { return "acme", nil }

func (w *world) SampledAccounts(context.Context, time.Time, time.Time) ([]kernel.AccountID, error) {
	return []kernel.AccountID{w.account}, nil
}

func (w *world) BusyPercentile(context.Context, kernel.AccountID, int, time.Time, time.Time) (int64, error) {
	return w.busy, nil
}

// sink answers err for each message it records.
type sink struct {
	name string
	w    *world
	err  error
}

func (s sink) Name() string { return s.name }

func (s sink) Deliver(_ context.Context, m port.Message) (func(context.Context) error, error) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	s.w.sent = append(s.w.sent, m)
	return nil, s.err
}

var errRefused = queue.Permanent(errors.New("HTTP 500 server_error: try later"))

func (w *world) server(webhook error) server {
	w.t.Helper()
	kinds := outbox.NewKinds()
	if err := errors.Join(internalerror.Register(kinds), RegisterEvents(kinds)); err != nil {
		w.t.Fatal(err)
	}
	box := outbox.New(w.db, w.jobs, kinds)
	registry, err := expr.NewRegistry(expr.Defaults(), Surfaces()...)
	if err != nil {
		w.t.Fatal(err)
	}
	d, err := build(Deps{
		Expressions:          registry,
		DB:                   w.db,
		Keys:                 w.keys,
		Events:               box,
		Feedback:             feedback{},
		Settings:             Defaults(),
		Usage:                UsageSettings{Limit: 10, Percentile: 95},
		Inbox:                DefaultInbox(),
		Audit:                DefaultAudit(),
		Webhooks:             DefaultWebhooks(),
		Streams:              DefaultStreams(),
		Slack:                DefaultSlack(),
		Teams:                DefaultTeams(),
		Objects:              w.objects,
		Spaces:               spaces{},
		Identities:           w,
		WebhooksAllowed:      func(context.Context, kernel.AccountID) (bool, error) { return true, nil },
		SlackAllowed:         func(context.Context, kernel.AccountID) (bool, error) { return true, nil },
		Policies:             w,
		PolicyInputs:         w,
		Accounts:             w,
		Samples:              w,
		Now:                  func() time.Time { return w.now },
		NotificationsAllowed: func(context.Context, kernel.AccountID) (bool, error) { return true, nil },
	}, func(own ...port.Sink) []port.Sink {
		sinks := []port.Sink{sink{routing.Webhook, w, webhook}}
		if w.webhooks {
			return own
		}
		if w.inbox {
			return append(sinks, own[0])
		}
		return append(sinks, sink{routing.Inbox, w, nil})
	})
	if err != nil {
		w.t.Fatal(err)
	}
	if err := d.Subscribe(box); err != nil {
		w.t.Fatal(err)
	}
	return server{d, box}
}

// run starts s's queue workers until the test ends.
func (w *world) run(s server, name string) {
	w.t.Helper()
	registry := queue.NewRegistry()
	if err := s.box.Register(registry); err != nil {
		w.t.Fatal(err)
	}
	for _, j := range s.domain.Jobs() {
		if err := registry.Register(j.Kind, j.Handler, j.Options); err != nil {
			w.t.Fatal(err)
		}
	}
	cfg := queue.Defaults()
	cfg.PollInterval = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(w.t.Context())
	done := make(chan struct{})
	workers := queue.NewWorkers(w.jobs, registry, cfg, queue.AllowAll{}, nil, slog.New(slog.DiscardHandler), name)
	go func() { defer close(done); workers.Run(ctx) }()
	w.t.Cleanup(func() { cancel(); <-done })
}

func (w *world) raise(s server, r internalerror.Report) {
	w.t.Helper()
	if err := tx.Do(w.t.Context(), w.db, tx.Options{}, func(ctx context.Context) error {
		return internalerror.Append(ctx, s.box, r)
	}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) failure() internalerror.Report {
	return internalerror.Report{Account: w.account, Document: internalerror.Document{Error: "It failed.", Code: "vcs.check", Cause: internalerror.Integration}}
}

// idle waits until every job has ended.
func (w *world) idle() {
	w.t.Helper()
	if err := deps.Eventually(w.t.Context(), "every job ends", func(ctx context.Context) (bool, error) {
		return w.count(ctx, "SELECT count(*) FROM jobs WHERE state IN ('pending', 'running')") == 0, nil
	}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) count(ctx context.Context, query string) int {
	w.t.Helper()
	var n int
	if err := w.db.QueryRow(ctx, query).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) deliveries() []string {
	w.t.Helper()
	rows, err := w.db.Query(w.t.Context(), `SELECT sink || ' ' || target_key || ' ' || rule_index || ' ' || state || coalesce(' ' || reason, '')
		FROM event_deliveries ORDER BY 1`)
	if err != nil {
		w.t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

// TestAccAnEventFannedOutTwiceIsDeliveredOnce has two servers work on two
// fan-outs of one event at once.
func TestAccAnEventFannedOutTwiceIsDeliveredOnce(t *testing.T) {
	w := newWorld(t)
	a, b := w.server(nil), w.server(nil)
	w.raise(a, w.failure())
	var event kernel.ULID
	if err := w.db.QueryRow(t.Context(), "SELECT id FROM events").Scan(&event); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		payload := map[string]any{"account": w.account, "id": event, "consumer": routing.Consumer}
		if _, err := w.jobs.Enqueue(t.Context(), outbox.ConsumeKind, payload, queue.Account(w.account.ULID)); err != nil {
			t.Fatal(err)
		}
	}
	w.run(a, "server-a")
	w.run(b, "server-b")
	w.idle()
	target := w.policy.String() + "/pager"
	if got, want := w.deliveries(), []string{
		"inbox internal_error 0 delivered", "webhook " + target + " 0 delivered", "webhook " + target + " 1 delivered",
	}; !slices.Equal(got, want) {
		t.Errorf("deliveries %q, want %q", got, want)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.sent) != 3 || len(w.evaluated) != 1 {
		t.Errorf("sent %d messages after %d evaluations, want 3 after 1", len(w.sent), len(w.evaluated))
	}
	for _, m := range w.sent {
		if m.Event.ID != event || string(m.Input) != `{"account":{"name":"acme"}}` || (m.Sink == routing.Webhook) != (m.Rule != nil) ||
			m.Sink == routing.Webhook && m.RuleIndex == 0 && !strings.Contains(string(m.Rule), "header-secret of acme") {
			t.Errorf("message %+v", m)
		}
	}
	if n := w.count(t.Context(), `SELECT count(*) FROM routed_events WHERE position('header-secret'::bytea IN occurrence_sealed) > 0`); n != 0 {
		t.Error("a rule's header is stored in the clear")
	}
	if n := w.count(t.Context(), `SELECT count(*) FROM jobs WHERE payload::text LIKE '%header-secret%'`); n != 0 {
		t.Error("a rule's header is in a job's payload")
	}
}

// TestAccAFailingDestinationCausesOneInboxEntry sends every internal error
// to a destination that always fails.
func TestAccAFailingDestinationCausesOneInboxEntry(t *testing.T) {
	w := newWorld(t)
	s := w.server(errRefused)
	w.raise(s, w.failure())
	w.run(s, "server-a")
	w.idle()
	target := w.policy.String() + "/pager"
	if got, want := w.deliveries(), []string{
		"inbox internal_error 0 delivered", "inbox internal_error 0 delivered", "inbox internal_error 0 delivered",
		"webhook " + target + " 0 failed HTTP 500 server_error: try later", "webhook " + target + " 1 failed HTTP 500 server_error: try later",
	}; !slices.Equal(got, want) {
		t.Errorf("deliveries\n%q\nwant the error and each failure of its two rules in the inbox\n%q", got, want)
	}
	if n := w.count(t.Context(), "SELECT count(*) FROM events WHERE document->>'cause' = 'delivery'"); n != 2 {
		t.Errorf("%d failures reported, want one for each delivery that failed", n)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.evaluated) != 1 {
		t.Errorf("policies evaluated %d times, want once: a failed delivery is not routed", len(w.evaluated))
	}
}

// TestAccABadTemplateFailsItsOwnDeliveryAlone has one rule of a policy
// read what the event lacks.
func TestAccABadTemplateFailsItsOwnDeliveryAlone(t *testing.T) {
	w := newWorld(t)
	w.headers = map[string]string{"X-Run": "${{ event.run_updated.run.id }}"}
	s := w.server(nil)
	w.raise(s, w.failure())
	w.run(s, "server-a")
	w.idle()
	target := w.policy.String() + "/pager"
	if got, want := w.deliveries(), []string{
		"inbox internal_error 0 delivered", "inbox internal_error 0 delivered",
		"webhook " + target + " 0 failed the template of headers.X-Run can't be rendered: The evaluation failed: no such key: run_updated.",
		"webhook " + target + " 1 delivered",
	}; !slices.Equal(got, want) {
		t.Errorf("deliveries\n%q\nwant\n%q", got, want)
	}
}

// TestAccWorkerUsageIsAssessedOnceADay has two servers assess the same day.
func TestAccWorkerUsageIsAssessedOnceADay(t *testing.T) {
	w := newWorld(t)
	a, b := w.server(nil), w.server(nil)
	raised := func(day time.Time, busy int64) int {
		t.Helper()
		w.now, w.busy = day, busy
		before := w.count(t.Context(), "SELECT count(*) FROM events WHERE kind = 'worker_usage'")
		results := make(chan error, 2)
		for _, s := range []server{a, b} {
			go func() { results <- s.domain.usage.Assess(t.Context()) }()
		}
		for range 2 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		return w.count(t.Context(), "SELECT count(*) FROM events WHERE kind = 'worker_usage'") - before
	}
	first := time.Date(2026, 12, 10, 6, 0, 0, 0, time.UTC)
	for _, day := range []struct {
		name string
		at   time.Time
		busy int64
		want int
	}{
		{"just under 60%", first, 5, 0},
		{"60%", first.AddDate(0, 0, 1), 6, 1},
		{"a second day above", first.AddDate(0, 0, 2), 9, 0},
		{"a new month above", time.Date(2027, 1, 3, 6, 0, 0, 0, time.UTC), 7, 1},
	} {
		if got := raised(day.at, day.busy); got != day.want {
			t.Errorf("%s raises %d events, want %d", day.name, got, day.want)
		}
	}
	var doc []byte
	if err := w.db.QueryRow(t.Context(), "SELECT document FROM events WHERE kind = 'worker_usage' ORDER BY occurred_at DESC LIMIT 1").Scan(&doc); err != nil {
		t.Fatal(err)
	}
	var got eventsapi.WorkerUsage
	if err := json.Unmarshal(doc, &got); err != nil || got.ConcurrencyAtContractedPercentile != 7 || got.PreviousConcurrencyAtContractedPercentile != 0 {
		t.Errorf("the new month's event is %+v, %v", got, err)
	}
	w.run(a, "server-a")
	w.idle()
	w.mu.Lock()
	defer w.mu.Unlock()
	if want := []string{w.account.String(), w.account.String()}; !slices.Equal(w.evaluated, want) {
		t.Errorf("usage was routed in %v, want the top space twice", w.evaluated)
	}
}

func TestAccPurgeAndPruneRemoveRoutedEvents(t *testing.T) {
	w := newWorld(t)
	s := w.server(nil)
	w.raise(s, w.failure())
	w.run(s, "server-a")
	w.idle()
	if err := s.domain.usage.Assess(t.Context()); err != nil {
		t.Fatal(err)
	}
	left := func() int {
		return w.count(t.Context(), `SELECT (SELECT count(*) FROM event_deliveries) + (SELECT count(*) FROM routed_events)`)
	}
	if err := s.domain.Purge(t.Context(), kernel.NewAccountID()); err != nil || left() != 4 {
		t.Fatalf("another account's purge: %v, %d rows left of 4", err, left())
	}
	w.now = w.now.Add(Defaults().Retention + time.Hour)
	if err := s.domain.Cron()[0].Handler(t.Context(), queue.Job{}); err != nil || left() != 0 {
		t.Errorf("prune: %v, %d rows left", err, left())
	}
	if err := s.domain.Purge(t.Context(), w.account); err != nil || w.count(t.Context(), "SELECT count(*) FROM worker_usage_assessments") != 0 {
		t.Errorf("purge leaves the account's assessment: %v", err)
	}
	if err := s.domain.sender.Deliver(
		t.Context(),
		queue.Job{Kind: sending.Kind.Name, Account: w.account.ULID, Payload: []byte(`{"account":"` + w.account.String() + `"}`)},
	); err != nil {
		t.Errorf("a job whose delivery is gone: %v", err)
	}
}

// TestAccTheInboxCountsAProblemTwoServersReport has two servers deliver the
// same failure again and again to the inbox they share.
func TestAccTheInboxCountsAProblemTwoServersReport(t *testing.T) {
	w := newWorld(t)
	w.inbox = true
	a, b := w.server(nil), w.server(nil)
	const failures = 6
	for range failures {
		w.raise(a, w.failure())
	}
	w.run(a, "server-a")
	w.run(b, "server-b")
	w.idle()
	if entries, seen := w.count(
		t.Context(),
		"SELECT count(*) FROM notifications",
	), w.count(
		t.Context(),
		"SELECT sum(occurrences_count) FROM notifications",
	); entries != 1 ||
		seen != failures {
		t.Errorf("%d entries that occurred %d times, want 1 that occurred %d", entries, seen, failures)
	}
	if n := w.count(t.Context(), "SELECT count(DISTINCT sequence) FROM events WHERE kind = 'notification_created'"); n != failures {
		t.Errorf("%d events of the entry, want one for each of its %d occurrences", n, failures)
	}
	if n := w.count(
		t.Context(),
		"SELECT count(*) FROM event_deliveries d JOIN events e ON e.account_id = d.account_id AND e.id = d.event_id WHERE e.kind = 'notification_created'",
	); n != 0 {
		t.Errorf("%d deliveries of an entry's own events", n)
	}

	w.now = w.now.Add(DefaultInbox().Retention + time.Hour)
	if err := a.domain.Cron()[2].Handler(t.Context(), queue.Job{}); err != nil || w.count(t.Context(), "SELECT count(*) FROM notifications") != 0 {
		t.Errorf("the entry outlives its retention: %v", err)
	}
}

// TestAccAPolicyChangesAnInternalErrorsOwnEntry has the rules of two
// policies read one internal error.
func TestAccAPolicyChangesAnInternalErrorsOwnEntry(t *testing.T) {
	text := func(s string) *string { return &s }
	original := []string{"account/acme ERROR It failed.: HTTP 500"}
	for _, tt := range []struct {
		name string
		rule policyapi.InboxMessage
		want []string
	}{
		{"every word", policyapi.InboxMessage{Title: text("${{ event.account.name }} broke"), Body: text("Call us"), Severity: text("INFO")}, []string{"account/acme INFO acme broke: Call us"}},
		{"one word", policyapi.InboxMessage{Severity: text("WARNING")}, []string{"account/acme WARNING It failed.: HTTP 500"}},
		{"a bad template", policyapi.InboxMessage{Title: text("${{ event.nothing }}"), Body: text("Call us")}, original},
		{"a severity there is none of", policyapi.InboxMessage{Title: text("Changed"), Severity: text("LOUD")}, original},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.inbox = true
			tt.rule.RuleOf = policyapi.RuleOf{Policy: w.policy}
			second := policyapi.InboxMessage{RuleOf: policyapi.RuleOf{Policy: kernel.NewULID()}, Title: text("Another")}
			w.rules = []policyapi.InboxMessage{tt.rule, second}
			s := w.server(nil)
			failure := w.failure()
			failure.Message = "HTTP 500"
			w.raise(s, failure)
			w.run(s, "server-a")
			w.idle()
			rows, err := w.db.Query(t.Context(), `SELECT target || ' ' || severity || ' ' || title || ': ' || body FROM notifications ORDER BY title = 'Another', title`)
			if err != nil {
				t.Fatal(err)
			}
			got, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if want := append(slices.Clone(tt.want), "account/acme ERROR Another: HTTP 500"); err != nil || !slices.Equal(got, want) {
				t.Errorf("entries %q, %v, want %q", got, err, want)
			}
		})
	}
}
