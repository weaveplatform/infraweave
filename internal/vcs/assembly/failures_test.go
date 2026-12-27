package assembly

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/feedback"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/push"
)

// raised records the events appended to it, each of which must be in a
// transaction.
type raised struct {
	events []outbox.Event
	err    error
}

func (r *raised) Append(ctx context.Context, ev outbox.Event) (outbox.Event, error) {
	if !tx.In(ctx) {
		return ev, queue.ErrNoTransaction
	}
	r.events = append(r.events, ev)
	return ev, r.err
}

func (r *raised) documents(t *testing.T) []internalerror.Document {
	t.Helper()
	docs := make([]internalerror.Document, len(r.events))
	for i, ev := range r.events {
		if err := json.Unmarshal(ev.Document, &docs[i]); err != nil {
			t.Fatal(err)
		}
	}
	return docs
}

type spacedStacks struct {
	stacksapi.Stacks
	id, space kernel.ULID
}

func (s spacedStacks) Get(_ context.Context, _ kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error) {
	if id != s.id {
		return stacksapi.Stack{}, stacksapi.ErrNotFound
	}
	return stacksapi.Stack{ID: id, Space: s.space}, nil
}

type spacedModules struct {
	registryapi.Modules
	id, space kernel.ULID
}

func (m spacedModules) Get(_ context.Context, _ kernel.AccountID, id kernel.ULID) (registryapi.Module, error) {
	if id != m.id {
		return registryapi.Module{}, registryapi.ErrNotFound
	}
	return registryapi.Module{ID: id, Space: m.space}, nil
}

// TestAccAJobThatEndsInFailureIsReported checks who hears of each job's
// failure and that a job which goes on, or stops with its server, is not
// one.
func TestAccAJobThatEndsInFailureIsReported(t *testing.T) {
	w := newWorld(t)
	stack, module, space, run := kernel.NewULID(), kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	refused := errors.New("HTTP 403 forbidden: no write access")
	comment := func(context.Context, kernel.AccountID, kernel.ULID) (feedback.Comment, error) {
		return feedback.Comment{Stack: stack, Run: run}, nil
	}
	encode := func(v any) json.RawMessage {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	stackOf, moduleOf := internalerror.Component{Kind: internalerror.Stack, ID: stack}, internalerror.Component{Kind: internalerror.Module, ID: module}
	accountOf := internalerror.Component{Kind: internalerror.Account, ID: w.acct.ULID}
	for _, tt := range []struct {
		name      string
		subject   func(context.Context, json.RawMessage) (failed, error)
		payload   any
		component internalerror.Component
		space     string
		run       *kernel.ULID
	}{
		{"a stack's check", checkFailed, feedback.CheckRequest{Binding: feedback.CheckBinding{Stack: stack, Run: run}}, stackOf, space.String(), &run},
		{"a module's check", checkFailed, feedback.CheckRequest{Binding: feedback.CheckBinding{Stack: module, Module: true}}, moduleOf, space.String(), nil},
		{
			"a deployment", deploymentFailed,
			feedback.DeploymentRequest{Deployment: feedback.Deployment{Stack: port.DeploymentStack{ID: stack}, Run: port.DeploymentRun{ID: run}}},
			stackOf, space.String(), &run,
		},
		{"a plan's comment", commentFailed(comment), map[string]any{"account": w.acct, "id": run}, stackOf, space.String(), &run},
		{"a push to a module", evaluationFailed, push.Evaluation{Module: module}, moduleOf, space.String(), nil},
		{"a push to a stack that is gone", evaluationFailed, push.Evaluation{Stack: run}, internalerror.Component{Kind: internalerror.Stack, ID: run}, "", nil},
		{"a delivery", nil, struct{}{}, accountOf, "", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			events := &raised{}
			f := failures{db: w.db, events: events, stacks: spacedStacks{id: stack, space: space}, modules: spacedModules{id: module, space: space}}
			answer := refused
			handler := f.reporting("vcs.some_job", "It failed.", tt.subject, func(context.Context, queue.Job) error { return answer })
			job := queue.Job{Account: w.acct.ULID, Payload: encode(tt.payload), Attempt: 4, MaxAttempts: 5}
			if err := handler(t.Context(), job); !errors.Is(err, refused) || len(events.events) != 0 {
				t.Fatalf("an attempt to be retried: %v, %d events", err, len(events.events))
			}
			job.Attempt = 5
			for _, goesOn := range []error{nil, queue.Snooze(time.Minute), queue.ErrLeaseLost} {
				answer = goesOn
				if err := handler(t.Context(), job); !errors.Is(err, goesOn) || len(events.events) != 0 {
					t.Fatalf("answering %v: %v, %d events", goesOn, err, len(events.events))
				}
			}
			answer = refused
			if err := handler(t.Context(), job); !errors.Is(err, refused) {
				t.Fatal(err)
			}
			want := internalerror.Document{
				Error: "It failed.", Message: refused.Error(), Severity: internalerror.Error, Code: "vcs.some_job",
				Component: tt.component, Cause: internalerror.Integration,
			}
			docs := events.documents(t)
			if len(docs) != 1 {
				t.Fatalf("%d events, want one", len(docs))
			}
			got := docs[0]
			if (got.Run == nil) != (tt.run == nil) || got.Run != nil && *got.Run != *tt.run {
				t.Errorf("run %v, want %v", got.Run, tt.run)
			}
			got.Run = nil
			if got != want || events.events[0].Space != tt.space {
				t.Errorf("reported %+v in %q\nwant %+v in %q", got, events.events[0].Space, want, tt.space)
			}
		})
	}
}

func TestAccARefusedNotificationCommentIsItsPolicysErrorInTheInboxOnly(t *testing.T) {
	w := newWorld(t)
	events := &raised{}
	policy, space := kernel.NewULID(), kernel.NewULID()
	f := failures{db: w.db, events: events}
	refused := queue.Permanent(errors.New("HTTP 403 forbidden: no write access"))
	comment := func(context.Context, kernel.AccountID, kernel.ULID) (feedback.Comment, error) {
		return feedback.Comment{Policy: policy, Space: space, Body: "b"}, nil
	}
	handler := f.reporting("vcs.comment", "It failed.", commentFailed(comment), func(context.Context, queue.Job) error { return refused })
	if err := handler(t.Context(), queue.Job{Account: w.acct.ULID, Payload: []byte(`{}`)}); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	want := internalerror.Document{
		Error: "A notification to pull_request could not be sent.", Message: refused.Error(), Severity: internalerror.Error, Code: "delivery.pull_request",
		Component: internalerror.Component{Kind: internalerror.PolicyComponent, ID: policy}, Cause: internalerror.Delivery,
	}
	if got := events.documents(t); len(got) != 1 || got[0] != want || !got[0].Cause.InboxOnly() || events.events[0].Space != space.String() {
		t.Errorf("reported %+v, want %+v", got, want)
	}
}

// TestAccEveryJobReportsItsFailure gives each of the domain's jobs a
// payload it refuses for good.
func TestAccEveryJobReportsItsFailure(t *testing.T) {
	w := newWorld(t)
	events := &raised{}
	w.events = events
	w.start("")
	want := make([]string, 0, len(w.domain.Jobs()))
	for _, r := range w.domain.Jobs() {
		want = append(want, r.Kind.Name)
		if err := r.Handler(t.Context(), queue.Job{Account: w.acct.ULID, Payload: []byte(`[]`)}); err == nil {
			t.Errorf("%s accepts a payload that does not decode", r.Kind.Name)
		}
	}
	codes := map[string]bool{}
	for _, doc := range events.documents(t) {
		codes[doc.Code] = true
	}
	if len(events.events) != len(want) || len(codes) != len(want) {
		t.Errorf("the failures of %v are reported as %v", want, codes)
	}
}

func TestAccAStackWithoutItsBranchIsReported(t *testing.T) {
	w := newWorld(t)
	events := &raised{}
	w.events = events
	w.start("")
	stack := kernel.NewULID()
	doc, err := json.Marshal(stacksapi.Changed{Stack: stack, Source: true})
	if err != nil {
		t.Fatal(err)
	}
	missing := queue.Permanent(errors.New("branch main does not exist"))
	track := stackChanged(w.domain.failures, func(context.Context, kernel.AccountID, kernel.ULID) error { return missing })
	if err := track(t.Context(), outbox.Event{Account: w.acct.ULID, Document: doc}, queue.Job{Attempt: 1, MaxAttempts: 5}); !errors.Is(err, missing) {
		t.Fatal(err)
	}
	got := events.documents(t)
	if len(got) != 1 || got[0].Code != "vcs.track" || got[0].Component != (internalerror.Component{Kind: internalerror.Stack, ID: stack}) {
		t.Errorf("reported %+v", got)
	}
}

func TestAccAFailureThatCannotBeReportedStaysTheJobs(t *testing.T) {
	w := newWorld(t)
	refused, broken := errors.New("refused"), errors.New("broken")
	job := queue.Job{Account: w.acct.ULID, Payload: []byte(`{}`)}
	handler := func(context.Context, queue.Job) error { return queue.Permanent(refused) }
	f := failures{db: w.db, events: &raised{err: broken}}
	if err := f.reporting("vcs.some_job", "It failed.", nil, handler)(t.Context(), job); !errors.Is(err, refused) || !errors.Is(err, broken) || !job.Ends(err) {
		t.Errorf("the job ends with %v", err)
	}
	f.events = &raised{}
	subject := func(context.Context, json.RawMessage) (failed, error) { return failed{}, broken }
	if err := f.reporting("vcs.some_job", "It failed.", subject, handler)(t.Context(), job); !errors.Is(err, refused) || !errors.Is(err, broken) {
		t.Errorf("the job ends with %v", err)
	}
	stopping, cancel := context.WithCancel(t.Context())
	cancel()
	events := &raised{}
	f.events = events
	if err := f.reporting("vcs.some_job", "It failed.", nil, handler)(stopping, job); !errors.Is(err, refused) || len(events.events) != 0 {
		t.Errorf("a server that is stopping reports %d failures, %v", len(events.events), err)
	}
}
