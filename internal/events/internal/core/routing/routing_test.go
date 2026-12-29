package routing_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/routing"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
)

var errStop = errors.New("stop")

// world is a router over fakes. fail names the step that answers errStop.
type world struct {
	port.Occurrences
	fail       string
	routed     bool
	allowed    bool
	spaces     []kernel.ULID
	missing    map[kernel.ULID]bool
	decision   *policyapi.NotificationDecision
	noRun      bool
	facts      []policyapi.NotificationFacts
	inserted   []port.Delivery
	enqueued   []port.Key
	kept       []port.Occurrence
	done       int
	skipped    map[string]int64
	input      string
	reached    []kernel.ULID
	sinks      []string
	hooked     bool
	owned      []kernel.ULID
	ownedBy    []kernel.ULID
	found      []kernel.ULID
	matched    []vcsapi.PullRequestMatch
	followed   []string
	followedBy []kernel.ULID
	module     kernel.ULID
}

func (w *world) at(step string) error {
	if w.fail == step {
		return errStop
	}
	return nil
}

func (w *world) Route(context.Context, outbox.Event, time.Time) (bool, error) {
	return !w.routed, w.at("route")
}

func (w *world) Keep(_ context.Context, o port.Occurrence, _ []port.Delivery) error {
	w.kept = append(w.kept, o)
	return w.at("keep")
}

func (w *world) Insert(_ context.Context, d port.Delivery) (bool, error) {
	w.inserted = append(w.inserted, d)
	return w.fail != "duplicate", w.at("insert")
}

func (w *world) Add(_ context.Context, sink, outcome string, n int64) {
	w.skipped[sink+" "+outcome] += n
}
func (*world) Took(context.Context, string, time.Duration) {}

func (w *world) Evaluate(ctx context.Context, req policyapi.EvaluationRequest) (policyapi.Evaluation, error) {
	w.spaces = append(w.spaces, req.Target.ID)
	if req.Type != policyapi.Notification || req.Target.Kind != policyapi.SpaceTarget {
		return policyapi.Evaluation{}, policyapi.ErrTarget
	}
	if w.missing[req.Target.ID] {
		return policyapi.Evaluation{}, accessapi.ErrNoSpace
	}
	if w.decision == nil {
		return policyapi.Evaluation{}, w.at("evaluate")
	}
	if _, err := req.BuildInput(ctx); err != nil {
		return policyapi.Evaluation{}, err
	}
	return policyapi.Evaluation{HasPolicies: true, Notification: w.decision}, w.at("evaluate")
}

func (w *world) BuildNotificationInput(_ context.Context, f policyapi.NotificationFacts) (json.RawMessage, error) {
	w.facts = append(w.facts, f)
	if w.input != "" {
		return json.RawMessage(w.input), nil
	}
	return json.RawMessage(`{"account":{"name":"` + f.AccountName + `"}}`), w.at("build")
}

func (w *world) RunAt(_ context.Context, account kernel.AccountID, run kernel.ULID, _ int64) (policyapi.RunUpdatedFacts, error) {
	if w.noRun {
		return policyapi.RunUpdatedFacts{}, policyapi.ErrNoEventRun
	}
	return policyapi.RunUpdatedFacts{Subject: policyapi.RunInputFacts{Account: account, Run: policyapi.RunFacts{ID: run, State: kernel.RunStateFinished}}}, w.at("run")
}

func (w *world) Slug(context.Context, kernel.AccountID) (string, error) { return "acme", w.at("slug") }

type modules struct {
	registryapi.Modules
	w *world
}

func (m modules) BySlug(_ context.Context, _ kernel.AccountID, slug string) (registryapi.Module, error) {
	if m.w.module.IsZero() {
		return registryapi.Module{}, registryapi.ErrNotFound
	}
	return registryapi.Module{ID: m.w.module, Slug: slug}, m.w.at("module")
}

func (w *world) service() *routing.Service {
	return routing.New(routing.Deps{
		Store: w, Evaluator: w, Inputs: w, Runs: w, Accounts: w, Metrics: w, Public: "https://weave.example/",
		Sinks:   w.sinks,
		Allowed: func(context.Context, kernel.AccountID) (bool, error) { return w.allowed, w.at("allowed") },
		Webhooks: func(_ context.Context, _ kernel.AccountID, space kernel.ULID) ([]webhooks.Labelled, error) {
			w.reached = append(w.reached, space)
			return []webhooks.Labelled{{Slug: "pager", Labels: []string{"ops"}}}, w.at("webhooks")
		},
		Hooked: func(context.Context, kernel.AccountID) (bool, error) { return w.hooked, w.at("hooked") },
		Owned: func(_ context.Context, _ kernel.AccountID, owner kernel.ULID) ([]kernel.ULID, error) {
			w.ownedBy = append(w.ownedBy, owner)
			return w.owned, w.at("owned")
		},
		Chats: map[string]routing.Follow{routing.Slack: func(_ context.Context, _ kernel.AccountID, owner, run kernel.ULID) ([]string, error) {
			w.followedBy = append(w.followedBy, owner, run)
			return w.followed, w.at("followed")
		}},
		Modules: modules{w: w},
		PullRequests: func(_ context.Context, _ kernel.AccountID, m vcsapi.PullRequestMatch) ([]kernel.ULID, error) {
			w.matched = append(w.matched, m)
			return w.found, w.at("pull requests")
		},
		Enqueue:  func(_ context.Context, k port.Key) error { w.enqueued = append(w.enqueued, k); return w.at("enqueue") },
		Atomic:   func(ctx context.Context, f func(context.Context) error) error { return f(ctx) },
		Complete: func(context.Context, queue.Job) error { w.done++; return w.at("complete") },
	})
}

func newWorld() *world {
	return &world{sinks: []string{routing.Inbox, routing.Slack, routing.Teams}, allowed: true, skipped: map[string]int64{}, missing: map[kernel.ULID]bool{}}
}

func eventOf(t *testing.T, kind string, space kernel.ULID, doc any) outbox.Event {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	ev := outbox.Event{Account: kernel.NewULID(), ID: kernel.NewULID(), Kind: kind, Document: raw, Sequence: 4}
	if !space.IsZero() {
		ev.Space = space.String()
	}
	return ev
}

func failureOf(cause internalerror.Cause) internalerror.Document {
	return internalerror.Document{Error: "It failed.", Message: "HTTP 500", Severity: internalerror.Error, Code: "x", Cause: cause}
}

func TestUnitPolicySelection(t *testing.T) {
	space, top := kernel.NewULID(), kernel.ULID{}
	run := runsapi.Updated{Run: runsapi.UpdatedRun{ID: kernel.NewULID()}}
	for _, tt := range []struct {
		name  string
		event outbox.Event
		gone  bool
		want  []kernel.ULID
	}{
		{"a run's space", eventOf(t, runsapi.UpdatedKind, space, run), false, []kernel.ULID{space}},
		{"a module's space", eventOf(t, registryapi.VersionUpdatedKind, space, struct{}{}), false, []kernel.ULID{space}},
		{"the failing component's space", eventOf(t, internalerror.Kind, space, failureOf(internalerror.Integration)), false, []kernel.ULID{space}},
		{"the top space for a failure without one", eventOf(t, internalerror.Kind, kernel.ULID{}, failureOf(internalerror.Policy)), false, []kernel.ULID{top}},
		{"the top space for a failure whose space is gone", eventOf(t, internalerror.Kind, space, failureOf(internalerror.Policy)), true, []kernel.ULID{space, top}},
		{"none when a run's space is gone", eventOf(t, runsapi.UpdatedKind, space, run), true, []kernel.ULID{space}},
		{"the top space for worker usage", eventOf(t, eventsapi.WorkerUsageKind, space, struct{}{}), false, []kernel.ULID{top}},
		{"no policy for a failed delivery", eventOf(t, internalerror.Kind, space, failureOf(internalerror.Delivery)), false, nil},
		{"no policy for a failed notification policy", eventOf(t, internalerror.Kind, space, failureOf(internalerror.NotificationPolicy)), false, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld()
			w.missing[space] = tt.gone
			if err := w.service().Consume(t.Context(), tt.event, queue.Job{}); err != nil {
				t.Fatal(err)
			}
			for i, id := range tt.want {
				if id.IsZero() {
					tt.want[i] = tt.event.Account
				}
			}
			if !slices.Equal(w.spaces, tt.want) || w.done != 1 {
				t.Errorf("policies looked for in %v, want %v; completed %d times", w.spaces, tt.want, w.done)
			}
		})
	}
}

func TestUnitEachRuleIsOneDelivery(t *testing.T) {
	a, b, first := kernel.NewULID(), kernel.NewULID(), "first"
	w := newWorld()
	w.decision = &policyapi.NotificationDecision{
		Inbox: []policyapi.InboxMessage{
			{RuleOf: policyapi.RuleOf{Policy: a}, Title: &first},
			{RuleOf: policyapi.RuleOf{Policy: a, Index: 1}},
			{RuleOf: policyapi.RuleOf{Policy: b}},
		},
		Slack:       []policyapi.SlackMessage{{RuleOf: policyapi.RuleOf{Policy: a}, ChannelID: "C1"}},
		Teams:       []policyapi.TeamsMessage{{RuleOf: policyapi.RuleOf{Policy: b}, ChannelID: "19:ops"}},
		Webhook:     []policyapi.WebhookMessage{{RuleOf: policyapi.RuleOf{Policy: a}, EndpointID: "pager"}},
		PullRequest: []policyapi.PullRequestMessage{{RuleOf: policyapi.RuleOf{Policy: b}}},
	}
	event := eventOf(t, internalerror.Kind, kernel.ULID{}, failureOf(internalerror.Integration))
	if err := w.service().Consume(t.Context(), event, queue.Job{}); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(w.inserted))
	for _, d := range w.inserted {
		got = append(got, d.Sink+" "+d.Target+" "+string(rune('0'+d.RuleIndex))+" "+string(d.State))
		if d.Account != event.Account || d.EventID != event.ID || (d.State == port.Skipped) != (d.Reason != "") {
			t.Errorf("delivery %+v", d)
		}
	}
	if want := []string{
		"inbox internal_error 0 enqueued", "inbox " + a.String() + " 1 enqueued", "inbox " + b.String() + " 0 enqueued",
		"slack " + a.String() + "/C1 0 enqueued",
		"teams " + b.String() + "/19:ops 0 enqueued",
		"webhook " + a.String() + "/pager 0 skipped",
		"pull_request " + b.String() + " 0 skipped",
	}; !slices.Equal(got, want) {
		t.Errorf("deliveries\n%v\nwant\n%v", got, want)
	}
	if own := w.inserted[0]; own.Policy != a || string(own.Rule) != `{"title":"first"}` {
		t.Errorf("the error's own entry is changed by %+v, want the first inbox rule", own)
	}
	if len(w.enqueued) != 5 || w.skipped["webhook skipped"] != 1 || w.skipped["pull_request skipped"] != 1 || len(w.skipped) != 2 {
		t.Errorf("enqueued %v, counted %v", w.enqueued, w.skipped)
	}
	if len(w.facts) != 1 || w.facts[0].InternalError == nil || w.facts[0].AccountName != "acme" || len(w.kept) != 1 {
		t.Errorf("built %+v and kept %+v, want each once", w.facts, w.kept)
	}
}

func TestUnitWithoutTheOptionNoPolicyIsEvaluated(t *testing.T) {
	w := newWorld()
	w.allowed = false
	if err := w.service().Consume(t.Context(), eventOf(t, internalerror.Kind, kernel.ULID{}, failureOf(internalerror.Integration)), queue.Job{}); err != nil {
		t.Fatal(err)
	}
	if len(w.spaces) != 0 || len(w.inserted) != 1 || w.inserted[0].Target != port.ErrorTarget {
		t.Errorf("evaluated in %v, delivered %+v; want only the inbox", w.spaces, w.inserted)
	}
}

func TestUnitAChangeOfStateGoesToEachWebhookOfItsStack(t *testing.T) {
	doc := runsapi.Updated{State: kernel.RunStateQueued, Stack: runsapi.UpdatedStack{ULID: kernel.NewULID()}}
	timer := doc
	timer.Timer = runsapi.TimerUnconfirmed
	one, two := kernel.NewULID(), kernel.NewULID()
	for _, tc := range []struct {
		name   string
		doc    runsapi.Updated
		hooked bool
		want   []string
	}{
		{"a change of state", doc, true, []string{one.String(), two.String()}},
		{"a timer that ran out", timer, true, nil},
		{"an account without webhooks", doc, false, nil},
	} {
		w := newWorld()
		w.sinks, w.allowed, w.hooked, w.owned = []string{routing.Webhook}, false, tc.hooked, []kernel.ULID{one, two}
		if err := w.service().Consume(t.Context(), eventOf(t, runsapi.UpdatedKind, kernel.NewULID(), tc.doc), queue.Job{}); err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(w.enqueued))
		for _, k := range w.enqueued {
			got = append(got, k.Target)
		}
		if !slices.Equal(got, tc.want) || len(w.spaces) != 0 {
			t.Errorf("%s goes to %v, want %v; policies evaluated in %v", tc.name, got, tc.want, w.spaces)
		}
		for i, d := range w.inserted {
			if d.Sink != routing.Webhook || !d.Policy.IsZero() || d.Rule != nil || w.ownedBy[0] != doc.Stack.ULID {
				t.Errorf("%s: delivery %d is %+v of %v", tc.name, i, d, w.ownedBy)
			}
		}
	}
}

func TestUnitAPullRequestRuleReachesOnlyTheEventsOwnRepository(t *testing.T) {
	number, commit, branch := int64(7), "abc", "main"
	stack, module := kernel.NewULID(), kernel.NewULID()
	one, two := kernel.NewULID(), kernel.NewULID()
	run := runsapi.Updated{Stack: runsapi.UpdatedStack{ULID: stack}}
	test := runsapi.Updated{IsModule: true, Stack: runsapi.UpdatedStack{ULID: module}}
	broken, brokenModule := failureOf(internalerror.Integration), failureOf(internalerror.Integration)
	broken.Component, brokenModule.Component = internalerror.Component{Kind: internalerror.Stack, ID: stack}, internalerror.Component{Kind: internalerror.Module, ID: module}
	account := failureOf(internalerror.Integration)
	account.Component = internalerror.Component{Kind: internalerror.Account, ID: kernel.NewULID()}
	version := registryapi.VersionUpdated{Module: registryapi.VersionModule{ID: "vpc"}}
	for _, tc := range []struct {
		name, kind string
		doc        any
		module     kernel.ULID
		found      []kernel.ULID
		owner      kernel.ULID
		ofModule   bool
	}{
		{"a stack's run", runsapi.UpdatedKind, run, module, []kernel.ULID{one, two}, stack, false},
		{"a module's run", runsapi.UpdatedKind, test, module, []kernel.ULID{one}, module, true},
		{"a stack's failure", internalerror.Kind, broken, module, []kernel.ULID{one}, stack, false},
		{"a module's failure", internalerror.Kind, brokenModule, module, []kernel.ULID{one}, module, true},
		{"a module's version", registryapi.VersionUpdatedKind, version, module, []kernel.ULID{one}, module, true},
		{"a version of a module that is gone", registryapi.VersionUpdatedKind, version, kernel.ULID{}, nil, kernel.ULID{}, false},
		{"an account's failure", internalerror.Kind, account, module, nil, kernel.ULID{}, false},
		{"no pull request", runsapi.UpdatedKind, run, module, nil, stack, false},
	} {
		w := newWorld()
		w.sinks, w.found, w.module = append(w.sinks, routing.PullRequest), tc.found, tc.module
		policy := kernel.NewULID()
		w.decision = &policyapi.NotificationDecision{PullRequest: []policyapi.PullRequestMessage{
			{RuleOf: policyapi.RuleOf{Policy: policy}, ID: &number, Commit: &commit, Branch: &branch},
		}}
		if err := w.service().Consume(t.Context(), eventOf(t, tc.kind, kernel.NewULID(), tc.doc), queue.Job{}); err != nil {
			t.Fatal(tc.name, err)
		}
		if tc.owner.IsZero() != (len(w.matched) == 0) {
			t.Errorf("%s looks for %+v", tc.name, w.matched)
		}
		for _, m := range w.matched {
			if m.Owner != tc.owner || m.Module != tc.ofModule || *m.ID != number || m.Commit != commit || m.Branch != branch {
				t.Errorf("%s looks for %+v", tc.name, m)
			}
		}
		want := []string{policy.String() + " " + routing.NoPullRequest}
		if len(tc.found) != 0 {
			want = make([]string, 0, len(tc.found))
			for _, id := range tc.found {
				want = append(want, policy.String()+"/"+id.String()+" ")
			}
		}
		var got []string
		for _, d := range w.inserted {
			if d.Sink == routing.PullRequest {
				got = append(got, d.Target+" "+d.Reason)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s is delivered to %q, want %q", tc.name, got, want)
		}
	}
}

func TestUnitARunsFactsAreThoseOfTheEvent(t *testing.T) {
	w := newWorld()
	w.decision = &policyapi.NotificationDecision{}
	note, user := "looks good", "alice"
	doc := runsapi.Updated{
		State: kernel.RunStateConfirmed, Note: &note, Username: &user,
		Run:            runsapi.UpdatedRun{ID: kernel.NewULID(), Flags: []string{"seen"}, UpdatedAt: 5_000_000_000},
		Stack:          runsapi.UpdatedStack{ID: "infra"},
		PolicyReceipts: []runsapi.PolicyReceiptSummary{{Type: "PLAN", Name: "guard", Outcome: "WARN"}}, PlanPolicyDecision: &runsapi.PlanPolicyDecision{Warn: []string{"careful"}},
	}
	space := kernel.NewULID()
	if err := w.service().Consume(t.Context(), eventOf(t, runsapi.UpdatedKind, space, doc), queue.Job{}); err != nil {
		t.Fatal(err)
	}
	if len(w.facts) != 1 || len(w.inserted) != 0 {
		t.Fatalf("facts %+v, deliveries %+v", w.facts, w.inserted)
	}
	if hooks := w.facts[0].Webhooks; len(hooks) != 1 || hooks[0].ID != "pager" || !slices.Equal(hooks[0].Labels, []string{"ops"}) ||
		!slices.Equal(w.reached, []kernel.ULID{space}) {
		t.Errorf("the policy sees the webhooks %+v of %v", hooks, w.reached)
	}
	got := w.facts[0].Run
	if got.Subject.Run.State != doc.State || !slices.Equal(*got.Subject.Run.Flags.Value, doc.Run.Flags) || got.Subject.Run.UpdatedAt.Unix() != 5 ||
		got.Note != note || got.Username != user || len(got.Receipts) != 1 || got.Plan.Warn[0] != "careful" ||
		got.URL != "https://weave.example/stack/infra/run/"+doc.Run.ID.String() {
		t.Errorf("facts %+v", got)
	}
	doc.IsModule = true
	if got := routing.RunURL("https://weave.example", doc); got != "https://weave.example/module/infra/run/"+doc.Run.ID.String() {
		t.Errorf("a module's run is at %s", got)
	}
}

func TestUnitARunThatIsGoneRoutesNothing(t *testing.T) {
	w := newWorld()
	w.noRun, w.decision = true, &policyapi.NotificationDecision{Inbox: []policyapi.InboxMessage{{}}}
	if err := w.service().
		Consume(t.Context(), eventOf(t, runsapi.UpdatedKind, kernel.NewULID(), runsapi.Updated{}), queue.Job{}); err != nil || len(w.inserted) != 0 ||
		w.done != 1 {
		t.Errorf("%v, delivered %+v, completed %d", err, w.inserted, w.done)
	}
}

func TestUnitARoutedEventIsNotEvaluatedAgain(t *testing.T) {
	w := newWorld()
	w.routed = true
	if err := w.service().Consume(t.Context(), eventOf(t, runsapi.UpdatedKind, kernel.NewULID(), runsapi.Updated{}), queue.Job{}); err != nil || len(w.spaces) != 0 || w.done != 1 {
		t.Errorf("%v, evaluated in %v, completed %d", err, w.spaces, w.done)
	}
}

func TestUnitRoutingFailuresAreAnswered(t *testing.T) {
	for _, step := range []string{"allowed", "route", "evaluate", "build", "slug", "webhooks", "hooked", "owned", "followed", "pull requests", "run", "keep", "insert", "enqueue", "complete"} {
		w := newWorld()
		w.hooked, w.owned, w.fail, w.decision = true, []kernel.ULID{kernel.NewULID()}, step, &policyapi.NotificationDecision{
			Inbox: []policyapi.InboxMessage{{}}, PullRequest: []policyapi.PullRequestMessage{{}},
		}
		if err := w.service().
			Consume(t.Context(), eventOf(t, runsapi.UpdatedKind, kernel.NewULID(), runsapi.Updated{Stack: runsapi.UpdatedStack{ULID: kernel.NewULID()}}), queue.Job{}); !errors.Is(
			err,
			errStop,
		) {
			t.Errorf("%s: %v", step, err)
		}
	}
	versions := newWorld()
	versions.module, versions.fail = kernel.NewULID(), "module"
	versions.decision = &policyapi.NotificationDecision{PullRequest: []policyapi.PullRequestMessage{{}}}
	version := registryapi.VersionUpdated{Module: registryapi.VersionModule{ID: "vpc"}}
	if err := versions.service().Consume(t.Context(), eventOf(t, registryapi.VersionUpdatedKind, kernel.NewULID(), version), queue.Job{}); !errors.Is(err, errStop) {
		t.Errorf("a version's module: %v", err)
	}
	// The input of an error's own entry is built outside an evaluation.
	w := newWorld()
	w.fail, w.allowed = "build", false
	if err := w.service().Consume(t.Context(), eventOf(t, internalerror.Kind, kernel.ULID{}, failureOf(internalerror.Policy)), queue.Job{}); !errors.Is(err, errStop) {
		t.Errorf("the inbox's input: %v", err)
	}
	for _, event := range []outbox.Event{
		{Kind: "stack.changed", Document: json.RawMessage(`{}`)},
		{Kind: runsapi.UpdatedKind, Document: json.RawMessage(`[]`)},
		{Kind: internalerror.Kind, Document: json.RawMessage(`[]`)},
		{Kind: registryapi.VersionUpdatedKind, Document: json.RawMessage(`[]`)},
	} {
		if err := newWorld().service().Consume(t.Context(), event, queue.Job{Attempt: 1, MaxAttempts: 5}); err == nil || !(queue.Job{}).Ends(err) {
			t.Errorf("an unreadable %s event is retried: %v", event.Kind, err)
		}
	}
	w = newWorld()
	w.fail = "duplicate"
	if err := w.service().Consume(t.Context(), eventOf(t, internalerror.Kind, kernel.ULID{}, failureOf(internalerror.Policy)), queue.Job{}); err != nil || len(w.enqueued) != 0 {
		t.Errorf("a recorded delivery is enqueued again: %v, %v", err, w.enqueued)
	}
}

// TestUnitADestinationIsNamedAsTheEventNamesIt has a policy name a channel
// with the event's text, which it sees with marks.
func TestUnitADestinationIsNamedAsTheEventNamesIt(t *testing.T) {
	const input = `{"account":{"name":"${{ x }}"}}`
	policy := kernel.NewULID()
	marked, _, err := expr.Literal(json.RawMessage(input))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Account struct {
			Name string `json:"name"`
		} `json:"account"`
	}
	if err := json.Unmarshal(marked, &document); err != nil {
		t.Fatal(err)
	}
	seen := document.Account.Name
	w := newWorld()
	w.input = input
	w.decision = &policyapi.NotificationDecision{Slack: []policyapi.SlackMessage{{RuleOf: policyapi.RuleOf{Policy: policy}, ChannelID: seen}}}
	if err := w.service().Consume(t.Context(), eventOf(t, runsapi.UpdatedKind, kernel.NewULID(), runsapi.Updated{}), queue.Job{}); err != nil {
		t.Fatal(err)
	}
	if want := policy.String() + "/${{ x }}"; seen == "${{ x }}" || len(w.inserted) != 1 || w.inserted[0].Target != want {
		t.Errorf("deliveries %+v, want one to %s", w.inserted, want)
	}
}

func TestUnitAChangeOfStateReachesTheChannelsThatFollowTheRun(t *testing.T) {
	doc := runsapi.Updated{State: kernel.RunStateQueued, Run: runsapi.UpdatedRun{ID: kernel.NewULID()}, Stack: runsapi.UpdatedStack{ULID: kernel.NewULID()}}
	timer := doc
	timer.Timer = runsapi.TimerUnconfirmed
	policy, words, blank := kernel.NewULID(), "Look", " "
	rule := func(channel string, message *string) policyapi.SlackMessage {
		return policyapi.SlackMessage{RuleOf: policyapi.RuleOf{Policy: policy}, ChannelID: channel, Message: message}
	}
	for _, tc := range []struct {
		name  string
		doc   runsapi.Updated
		rules []policyapi.SlackMessage
		want  []string
	}{
		{"a change of state", doc, nil, []string{"run/C1", "run/C2"}},
		{"a timer that ran out", timer, nil, nil},
		{"a policy that shows the run in one of them", doc, []policyapi.SlackMessage{rule("C2", nil)}, []string{policy.String() + "/C2", "run/C1"}},
		{"a policy with blank words", doc, []policyapi.SlackMessage{rule("C2", &blank)}, []string{policy.String() + "/C2", "run/C1"}},
		{"a policy with words of its own", doc, []policyapi.SlackMessage{rule("C2", &words)}, []string{policy.String() + "/C2", "run/C1", "run/C2"}},
	} {
		w := newWorld()
		w.followed = []string{"C1", "C2"}
		if tc.rules != nil {
			w.decision = &policyapi.NotificationDecision{Slack: tc.rules}
		}
		if err := w.service().Consume(t.Context(), eventOf(t, runsapi.UpdatedKind, kernel.NewULID(), tc.doc), queue.Job{}); err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(w.enqueued))
		for _, k := range w.enqueued {
			got = append(got, k.Target)
			if k.Sink != routing.Slack {
				t.Errorf("%s: a delivery to %s", tc.name, k.Sink)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s goes to %v, want %v", tc.name, got, tc.want)
		}
		if tc.want != nil && (w.followedBy[0] != doc.Stack.ULID || w.followedBy[1] != doc.Run.ID) {
			t.Errorf("%s: asked for %v", tc.name, w.followedBy)
		}
	}
}
