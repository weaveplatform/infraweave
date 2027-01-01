package inbox_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/inbox"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

var (
	account = kernel.NewAccountID()
	stack   = kernel.NewULID()
	module  = kernel.NewULID()
	policy  = kernel.NewULID()
	errDown = errors.New("the database is away")
	at      = time.Unix(1_800_000_000, 0)
)

// names answers the slugs of one stack and one module of one account.
type names struct{ err error }

func (n names) Slug(context.Context, kernel.AccountID) (string, error) { return "acme", n.err }

type stacks struct {
	stacksapi.Stacks
	err error
}

func (s stacks) Get(_ context.Context, _ kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error) {
	if s.err != nil {
		return stacksapi.Stack{}, s.err
	}
	if id != stack {
		return stacksapi.Stack{}, stacksapi.ErrNotFound
	}
	return stacksapi.Stack{ID: id, Slug: "infra"}, nil
}

type modules struct {
	registryapi.Modules
	err error
}

func (m modules) Get(_ context.Context, _ kernel.AccountID, id kernel.ULID) (registryapi.Module, error) {
	if m.err != nil {
		return registryapi.Module{}, m.err
	}
	if id != module {
		return registryapi.Module{}, registryapi.ErrNotFound
	}
	return registryapi.Module{ID: id, Slug: "terraform-aws-vpc"}, nil
}

// store keeps what it is given, as if every entry were a repeat.
type store struct {
	inbox.Store
	recorded  []inbox.Entry
	dismissed []inbox.Entry
	audited   []kernel.AuditEntry
	asked     []inbox.Which
	pruned    []int64
	before    time.Time
	err       error
}

func (s *store) Record(_ context.Context, e inbox.Entry) (inbox.Entry, error) {
	e.Occurrences = 3
	s.recorded = append(s.recorded, e)
	return e, s.err
}

func (s *store) Dismiss(_ context.Context, _ kernel.AccountID, which inbox.Which) ([]inbox.Entry, error) {
	s.asked = append(s.asked, which)
	return s.dismissed, s.err
}

func (s *store) DismissAll(context.Context, kernel.AccountID) (int64, error) {
	return int64(len(s.dismissed)), s.err
}

func (s *store) Audit(_ context.Context, e kernel.AuditEntry) error {
	s.audited = append(s.audited, e)
	return nil
}

func (s *store) PruneInbox(_ context.Context, before time.Time, limit int) (int64, error) {
	s.before = before
	n := s.pruned[0]
	s.pruned = s.pruned[1:]
	if limit != inbox.Batch {
		return 0, errDown
	}
	return n, s.err
}

type box struct {
	events []outbox.Event
	err    error
}

func (b *box) Append(_ context.Context, ev outbox.Event) (outbox.Event, error) {
	b.events = append(b.events, ev)
	return ev, b.err
}

type world struct {
	store *store
	box   *box
	names names
	admin bool
}

func newWorld() *world { return &world{store: &store{}, box: &box{}} }

func (w *world) service() *inbox.Service {
	return inbox.New(inbox.Deps{
		Store: w.store, Events: w.box, Accounts: w.names, Stacks: stacks{err: w.names.err}, Modules: modules{err: w.names.err},
		Admin: func(context.Context, kernel.Principal) (bool, error) { return w.admin, w.names.err },
		Atomic: func(ctx context.Context, run func(context.Context) error) error {
			return run(ctx)
		},
		Retention: time.Hour, Now: func() time.Time { return at },
	})
}

// message is a delivery of document to the inbox, with the policy's rule
// when there is one.
func message(t *testing.T, kind string, document any, rule string) port.Message {
	t.Helper()
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	m := port.Message{Occurrence: port.Occurrence{
		Event: outbox.Event{
			Account:    account.ULID,
			ID:         kernel.NewULID(),
			Kind:       kind,
			Document:   raw,
			OccurredAt: at,
			Space:      "01KACME000000000000000000A",
			Subject:    outbox.Subject{Kind: "thing", ID: "one"},
		},
		Input: json.RawMessage(`{"run_updated":{"urls":{"run":"https://weave.example/stack/infra/run/1"}}}`),
	}}
	m.Account = account.ULID
	if rule != "" {
		m.Policy, m.Rule = policy, json.RawMessage(rule)
	}
	return m
}

func (w *world) record(t *testing.T, m port.Message) (inbox.Entry, error) {
	t.Helper()
	settle, err := w.service().Deliver(t.Context(), m)
	if err != nil {
		return inbox.Entry{}, err
	}
	if err := settle(t.Context()); err != nil {
		return inbox.Entry{}, err
	}
	return w.store.recorded[len(w.store.recorded)-1], nil
}

func failure(kind string, id kernel.ULID) internalerror.Document {
	return internalerror.Document{
		Error: "It failed.", Message: "HTTP 500", Severity: internalerror.Warning, Code: "vcs.check",
		Component: internalerror.Component{Kind: kind, ID: id}, Cause: internalerror.Integration,
	}
}

func updated(isModule bool) runsapi.Updated {
	doc := runsapi.Updated{State: kernel.RunStateFailed, IsModule: isModule, Stack: runsapi.UpdatedStack{ID: "infra", ULID: stack, Name: "Infra"}}
	return doc
}

func TestUnitEntryOfEachEvent(t *testing.T) {
	gone := kernel.NewULID()
	version := registryapi.VersionUpdated{
		Module:  registryapi.VersionModule{ID: "terraform-aws-vpc", Name: "vpc"},
		Version: registryapi.VersionDocument{Number: "1.2.3", State: "FAILED"},
	}
	usage := eventsapi.WorkerUsage{Severity: "WARNING", Message: "61% of the limit"}
	for _, tc := range []struct {
		name string
		m    port.Message
		want inbox.Entry
	}{
		{
			"a stack's internal error", message(t, internalerror.Kind, failure(internalerror.Stack, stack), ""),
			inbox.Entry{Type: inbox.Stack, Target: "stack/infra", Component: stack, Severity: "WARNING", Title: "It failed.", Body: "HTTP 500"},
		},
		{
			"a module's", message(t, internalerror.Kind, failure(internalerror.Module, module), ""),
			inbox.Entry{Type: inbox.Module, Target: "module/terraform-aws-vpc", Component: module, Severity: "WARNING", Title: "It failed.", Body: "HTTP 500"},
		},
		{
			"a deleted stack's", message(t, internalerror.Kind, failure(internalerror.Stack, gone), ""),
			inbox.Entry{Type: inbox.Stack, Target: "stack/" + gone.String(), Component: gone, Severity: "WARNING", Title: "It failed.", Body: "HTTP 500"},
		},
		{
			"a deleted module's", message(t, internalerror.Kind, failure(internalerror.Module, gone), ""),
			inbox.Entry{Type: inbox.Module, Target: "module/" + gone.String(), Component: gone, Severity: "WARNING", Title: "It failed.", Body: "HTTP 500"},
		},
		{
			"a policy's", message(t, internalerror.Kind, failure(internalerror.PolicyComponent, policy), ""),
			inbox.Entry{Type: inbox.Policy, Target: "policy/" + policy.String(), Component: policy, Severity: "WARNING", Title: "It failed.", Body: "HTTP 500"},
		},
		{
			"a worker pool's", message(t, internalerror.Kind, failure(internalerror.WorkerPool, gone), ""),
			inbox.Entry{Type: inbox.WorkerPool, Target: "worker_pool/" + gone.String(), Component: gone, Severity: "WARNING", Title: "It failed.", Body: "HTTP 500"},
		},
		{
			"an AWS integration's", message(t, internalerror.Kind, failure(internalerror.AWSIntegration, gone), ""),
			inbox.Entry{Type: inbox.AWSIntegration, Target: "aws_integration/" + gone.String(), Component: gone, Severity: "WARNING", Title: "It failed.", Body: "HTTP 500"},
		},
		{
			"an Azure integration's", message(t, internalerror.Kind, failure(internalerror.AzureIntegration, gone), ""),
			inbox.Entry{Type: inbox.Account, Target: "azure_integration/" + gone.String(), Component: gone, Severity: "WARNING", Title: "It failed.", Body: "HTTP 500"},
		},
		{
			"the account's", message(t, internalerror.Kind, failure(internalerror.Account, account.ULID), ""),
			inbox.Entry{Type: inbox.Account, Target: "account/acme", Component: account.ULID, Severity: "WARNING", Title: "It failed.", Body: "HTTP 500"},
		},
		{
			"a run a policy says nothing about", message(t, runsapi.UpdatedKind, updated(false), `{}`),
			inbox.Entry{Type: inbox.Stack, Target: "stack/infra", Component: stack, Severity: "INFO", Title: "A run on Infra is FAILED", Body: "https://weave.example/stack/infra/run/1"},
		},
		{
			"a module's run", message(t, runsapi.UpdatedKind, updated(true), `{"title":"Look","body":"","severity":"ERROR"}`),
			inbox.Entry{Type: inbox.Module, Target: "module/infra", Component: stack, Severity: "ERROR", Title: "Look"},
		},
		{
			"a module version", message(t, registryapi.VersionUpdatedKind, version, `{"title":""}`),
			inbox.Entry{Type: inbox.Module, Target: "module/terraform-aws-vpc", Severity: "INFO", Title: "Version 1.2.3 of vpc is FAILED"},
		},
		{
			"worker usage", message(t, eventsapi.WorkerUsageKind, usage, `{}`),
			inbox.Entry{Type: inbox.Account, Target: "account/acme", Component: account.ULID, Severity: "WARNING", Title: "Worker usage is near the limit", Body: "61% of the limit"},
		},
		{
			"text PostgreSQL can't store", message(t, runsapi.UpdatedKind, updated(false), `{"title":"a\u0000b","body":"\u0000"}`),
			inbox.Entry{Type: inbox.Stack, Target: "stack/infra", Component: stack, Severity: "INFO", Title: "ab"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld()
			got, err := w.record(t, tc.m)
			if err != nil {
				t.Fatal(err)
			}
			if got.ID.IsZero() || got.GroupingKey == "" || got.Account != account || !got.LastOccurrenceAt.Equal(at) {
				t.Errorf("entry %+v", got)
			}
			tc.want.ID, tc.want.GroupingKey, tc.want.Account = got.ID, got.GroupingKey, account
			tc.want.CreatedAt, tc.want.LastOccurrenceAt, tc.want.Occurrences = at, at, 3
			if got != tc.want {
				t.Errorf("entry %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestUnitGroupingKey is which entries belong together: the text of an
// internal error tells its entries apart and its group does not.
func TestUnitGroupingKey(t *testing.T) {
	key := func(m port.Message) string {
		e, err := newWorld().record(t, m)
		if err != nil {
			t.Fatal(err)
		}
		return e.GroupingKey
	}
	document := failure(internalerror.Stack, stack)
	base := key(message(t, internalerror.Kind, document, ""))
	other := document
	other.Message, other.Error = "HTTP 502", "It failed again."
	if key(message(t, internalerror.Kind, other, "")) != base {
		t.Error("another text is another group")
	}
	other = document
	other.Code = "vcs.push"
	if key(message(t, internalerror.Kind, other, "")) == base {
		t.Error("another code is the same group")
	}
	if key(message(t, internalerror.Kind, failure(internalerror.Module, module), "")) == base {
		t.Error("another component is the same group")
	}

	changed := message(t, internalerror.Kind, document, `{"title":"The check failed"}`)
	changed.Target = port.ErrorTarget
	if key(changed) != base {
		t.Error("an error whose own entry a policy changed is another group")
	}
	changed.Target = policy.String()
	if key(changed) == base {
		t.Error("an entry a policy adds is in the error's group")
	}

	rule := message(t, runsapi.UpdatedKind, updated(false), `{"title":"Failed","body":"one"}`)
	asked := key(rule)
	rule.Rule = json.RawMessage(`{"title":"Failed","body":"two"}`)
	if key(rule) != asked {
		t.Error("another body is another group")
	}
	rule.Rule = json.RawMessage(`{"title":"Ended"}`)
	if key(rule) == asked {
		t.Error("another title is the same group")
	}
	rule.Rule = json.RawMessage(`{"title":"Failed"}`)
	rule.Event.Subject.ID = "two"
	if key(rule) == asked {
		t.Error("another run is the same group")
	}
	rule.Event.Subject.ID, rule.Policy = "one", kernel.NewULID()
	if key(rule) == asked {
		t.Error("another policy is the same group")
	}
}

func TestUnitRecordedEntryIsAnEvent(t *testing.T) {
	w := newWorld()
	entry, err := w.record(t, message(t, internalerror.Kind, failure(internalerror.Stack, stack), ""))
	if err != nil || len(w.box.events) != 1 {
		t.Fatalf("events %+v, %v", w.box.events, err)
	}
	ev := w.box.events[0]
	if ev.Kind != eventsapi.NotificationCreatedKind || ev.Subject != (outbox.Subject{Kind: "notification", ID: entry.ID.String()}) ||
		ev.Sequence != 3 || ev.Account != account.ULID || ev.Space != "01KACME000000000000000000A" {
		t.Errorf("event %+v", ev)
	}
	kinds := outbox.NewKinds()
	if err := kinds.Register(eventsapi.NotificationCreatedKind, eventsapi.NotificationCreatedVersion, eventsapi.NotificationCreatedSchema); err != nil {
		t.Fatal(err)
	}
	var document eventsapi.NotificationCreated
	if err := json.Unmarshal(ev.Document, &document); err != nil || document.Target != "stack/infra" || document.OccurrencesCount != 3 {
		t.Errorf("document %s: %v", ev.Document, err)
	}
}

func TestUnitDeliverRefusals(t *testing.T) {
	broken := func(kind string) port.Message {
		m := message(t, kind, 1, "")
		m.Event.Document = json.RawMessage(`[`)
		return m
	}
	noInput := message(t, runsapi.UpdatedKind, updated(false), "")
	noInput.Input = json.RawMessage(`[`)
	for name, m := range map[string]port.Message{
		"a kind the inbox can't describe": message(t, "drift_detected", struct{}{}, ""),
		"a broken internal error":         broken(internalerror.Kind),
		"a broken run":                    broken(runsapi.UpdatedKind),
		"a broken version":                broken(registryapi.VersionUpdatedKind),
		"broken usage":                    broken(eventsapi.WorkerUsageKind),
		"a broken input":                  noInput,
		"a broken rule":                   message(t, internalerror.Kind, failure(internalerror.Stack, stack), `[]`),
		"no severity":                     message(t, internalerror.Kind, failure(internalerror.Stack, stack), `{"severity":"LOUD"}`),
	} {
		if _, err := newWorld().record(t, m); err == nil || !(queue.Job{}).Ends(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, kind := range []string{internalerror.Stack, internalerror.Module, internalerror.Account} {
		w := newWorld()
		w.names.err = errDown
		if _, err := w.record(t, message(t, internalerror.Kind, failure(kind, stack), "")); !errors.Is(err, errDown) {
			t.Errorf("%s without its name: %v", kind, err)
		}
	}
	w := newWorld()
	w.names.err = errDown
	if _, err := w.record(t, message(t, eventsapi.WorkerUsageKind, eventsapi.WorkerUsage{}, "")); !errors.Is(err, errDown) {
		t.Errorf("usage without the account's name: %v", err)
	}
	w = newWorld()
	w.store.err = errDown
	if _, err := w.record(t, message(t, internalerror.Kind, failure(internalerror.Stack, stack), "")); !errors.Is(err, errDown) {
		t.Errorf("a failed write: %v", err)
	}
	w = newWorld()
	w.box.err = errDown
	if _, err := w.record(t, message(t, internalerror.Kind, failure(internalerror.Stack, stack), "")); !errors.Is(err, errDown) {
		t.Errorf("a failed event: %v", err)
	}
	if got := w.service().Name(); got != "inbox" {
		t.Errorf("sink %s", got)
	}
}

func TestUnitDismissalIsAudited(t *testing.T) {
	first, second := kernel.NewULID(), kernel.NewULID()
	admin := kernel.Principal{AccountID: account, Login: "ada", Source: "github", Identity: "ada"}
	w := newWorld()
	w.store.dismissed = []inbox.Entry{{ID: first}, {ID: second}}
	got, err := w.service().Dismiss(t.Context(), admin, []string{first.String(), "nonsense", second.String()})
	if err != nil || len(got) != 2 || len(w.store.asked) != 1 || len(w.store.asked[0].IDs) != 2 {
		t.Fatalf("dismissed %+v of %+v: %v", got, w.store.asked, err)
	}
	if len(w.store.audited) != 2 || w.store.audited[1].AffectedResource.Type != "NOTIFICATION" || w.store.audited[1].AffectedResource.ID != second.String() ||
		w.store.audited[0].Actor.Username != "github::ada" || w.store.audited[0].Action != "notification.dismiss" {
		t.Errorf("audited %+v", w.store.audited)
	}

	w = newWorld()
	if got, err := w.service().Dismiss(t.Context(), admin, []string{"nonsense"}); err != nil || len(got) != 0 || len(w.store.asked) != 0 {
		t.Errorf("an ID that names nothing: %+v, %+v, %v", got, w.store.asked, err)
	}
	if got, err := w.service().DismissGroup(t.Context(), admin, "unknown"); err != nil || len(got) != 0 || len(w.store.audited) != 0 {
		t.Errorf("an unknown group: %+v, %+v, %v", got, w.store.audited, err)
	}
	if n, err := w.service().DismissAll(t.Context(), admin); err != nil || n != 0 || len(w.store.audited) != 0 {
		t.Errorf("an empty inbox: %d, %+v, %v", n, w.store.audited, err)
	}

	w.store.dismissed = []inbox.Entry{{ID: first}, {ID: second}}
	run := kernel.Principal{AccountID: account, Kind: kernel.PrincipalRun, ActorID: kernel.NewULID()}
	if _, err := w.service().DismissGroup(t.Context(), run, "group"); err != nil || len(w.store.audited) != 1 ||
		w.store.audited[0].AffectedResource.ID != "group" || w.store.audited[0].Actor != (kernel.AuditActor{Username: "infraweave", Run: run.ActorID}) {
		t.Errorf("a group: %+v, %v", w.store.audited, err)
	}
	key := kernel.Principal{AccountID: account, ActorID: kernel.NewULID(), Source: "api", Identity: "01KEY"}
	if n, err := w.service().DismissAll(t.Context(), key); err != nil || n != 2 || len(w.store.audited) != 2 ||
		w.store.audited[1].Action != "notification.dismiss_all" || w.store.audited[1].Actor.Username != "api::01KEY" {
		t.Errorf("all: %d, %+v, %v", n, w.store.audited, err)
	}
	w.store.err = errDown
	if _, err := w.service().DismissGroup(t.Context(), admin, "group"); !errors.Is(err, errDown) {
		t.Errorf("a failed write: %v", err)
	}
	if _, err := w.service().DismissAll(t.Context(), admin); !errors.Is(err, errDown) {
		t.Errorf("a failed write of all: %v", err)
	}
}

func (s *store) CountOf(_ context.Context, _ kernel.AccountID, components []kernel.ULID) (map[kernel.ULID]int64, error) {
	return map[kernel.ULID]int64{components[0]: 1 << 40}, s.err
}

func (s *store) CountOpen(context.Context, kernel.AccountID) (int64, error) { return 4, s.err }

// TestUnitCountsAreForAdmins: who may not read the inbox does not learn
// from another entity that it holds something.
func TestUnitCountsAreForAdmins(t *testing.T) {
	w := newWorld()
	p := kernel.Principal{AccountID: account}
	if got, err := w.service().Counts(t.Context(), p, []kernel.ULID{stack}); err != nil || len(got) != 0 {
		t.Errorf("a member reads %v, %v", got, err)
	}
	w.admin = true
	if got, err := w.service().Counts(t.Context(), p, []kernel.ULID{stack}); err != nil || got[stack] != 1<<31-1 {
		t.Errorf("an admin reads %v, %v", got, err)
	}
	if got, err := w.service().Counts(t.Context(), p, nil); err != nil || len(got) != 0 {
		t.Errorf("of nothing: %v, %v", got, err)
	}
	if n, err := w.service().Count(t.Context(), account); err != nil || n != 4 {
		t.Errorf("count %d, %v", n, err)
	}
	w.store.err = errDown
	if _, err := w.service().Counts(t.Context(), p, []kernel.ULID{stack}); !errors.Is(err, errDown) {
		t.Errorf("a failed count: %v", err)
	}
	if _, err := w.service().Count(t.Context(), account); !errors.Is(err, errDown) {
		t.Errorf("a failed count of all: %v", err)
	}
	w.names.err = errDown
	if _, err := w.service().Counts(t.Context(), p, []kernel.ULID{stack}); !errors.Is(err, errDown) {
		t.Errorf("without the decision: %v", err)
	}
}

func TestUnitPruneWorksInBatches(t *testing.T) {
	w := newWorld()
	w.store.pruned = []int64{inbox.Batch, inbox.Batch, 1, 5}
	if err := w.service().Prune(t.Context()); err != nil || len(w.store.pruned) != 1 || !w.store.before.Equal(at.Add(-time.Hour)) {
		t.Errorf("pruned before %s, %d batches left: %v", w.store.before, len(w.store.pruned), err)
	}
	w.store.err = errDown
	if err := w.service().Prune(t.Context()); !errors.Is(err, errDown) {
		t.Errorf("a failed prune: %v", err)
	}
	if !strings.HasPrefix(inbox.New(inbox.Deps{}).Name(), "inbox") {
		t.Error("the sink is not the inbox")
	}
}
