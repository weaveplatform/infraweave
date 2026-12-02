package report_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/report"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// events records each appended event, failing with err.
type events struct {
	appended []outbox.Event
	err      error
}

func (e *events) Append(_ context.Context, ev outbox.Event) (outbox.Event, error) {
	if e.err != nil {
		return outbox.Event{}, e.err
	}
	e.appended = append(e.appended, ev)
	return ev, nil
}

// hook records the drift each finish hands it, failing with err.
type hook struct {
	got []runsapi.Drift
	err error
}

func (h *hook) Finished(_ context.Context, d runsapi.Drift) error {
	h.got = append(h.got, d)
	return h.err
}

// driftWorld is a drift detection run in PLANNING whose plan's JSON, when
// set, is doc, finishing through a service with an outbox and a hook.
type driftWorld struct {
	*world
	ev *events
	h  *hook
}

func newDriftWorld(doc string, withEvents bool) *driftWorld {
	w := newWorld(kernel.RunTypeProposed, kernel.RunStatePlanning)
	w.s.run.DriftDetection, w.s.run.Stack = true, kernel.NewULID()
	w.s.run.Commit.Hash, w.s.run.TriggeredBy = "abc", "drift-detection/web"
	w.st.settings = stacksapi.Settings{Stack: stacksapi.Stack{ID: w.s.run.Stack, Slug: "web", Name: "Web"}}
	if doc != "" {
		w.s.recorded["artifact/"+report.PlanDocument] = report.Artifact{}
		w.o.contents["run-artifacts/"+w.s.run.Account.String()+"/"+w.s.run.ID.String()+
			"/PLANNING-2/"+report.PlanDocument] = doc
	}
	d := &driftWorld{world: w, ev: &events{}, h: &hook{}}
	deps := report.Deps{
		DB: db{}, Store: w.s, Objects: w.o, Lifecycle: w.m, Stacks: w.st,
		Now: func() time.Time { return time.Unix(1_000, 0) },
	}
	if withEvents {
		deps.Events = d.ev
	}
	w.svc = report.New(deps)
	w.svc.BindDriftHooks(d.h)
	return d
}

// finish reports the plan's success with no changes.
func (d *driftWorld) finish(t *testing.T) (workersapi.Step, error) {
	t.Helper()
	return d.send(t, workersapi.Report{
		StateVersion: 2, State: kernel.RunStatePlanning, Event: workersapi.ReportSucceeded,
		Delta: &kernel.PlanDelta{},
	})
}

const drifted = `{"format_version":"1.2","resource_drift":[{"address":"local_file.x","mode":"managed",
	"type":"local_file","name":"x","provider_name":"registry.opentofu.org/hashicorp/local",
	"change":{"actions":["delete"]}}]}`

// TestUnitDriftFinish checks a drift detection run's finish: a plan that
// found drift appends drift_detected on the stack, naming the run, its
// trigger and each resource, and hands the hook its addresses; a plan
// without drift, an unreadable one and no plan at all hand the hook none
// and append nothing.
func TestUnitDriftFinish(t *testing.T) {
	d := newDriftWorld(drifted, true)
	got, err := d.finish(t)
	want(t, got, err, workersapi.ActionExit, kernel.RunStateFinished, 3)
	if len(d.ev.appended) != 1 || len(d.h.got) != 1 {
		t.Fatalf("events %+v, hooks %+v", d.ev.appended, d.h.got)
	}
	ev := d.ev.appended[0]
	var doc runsapi.DriftDetected
	if err := json.Unmarshal(ev.Document, &doc); err != nil {
		t.Fatal(err)
	}
	if ev.Kind != "drift_detected" || ev.Subject.Kind != "stack" || ev.Subject.ID != d.s.run.Stack.String() ||
		ev.Sequence != time.Unix(1_000, 0).UnixNano() || doc.Run.ID != d.s.run.ID || doc.Run.Commit != "abc" ||
		*doc.Run.TriggeredBy != "drift-detection/web" || doc.Stack.ID != "web" || len(doc.Resources) != 1 ||
		doc.Resources[0].Address != "local_file.x" || doc.Resources[0].Actions[0] != "delete" {
		t.Errorf("event %+v, document %+v", ev, doc)
	}
	h := d.h.got[0]
	if h.Run != d.s.run.ID || h.Stack != d.s.run.Stack || h.Commit != "abc" || len(h.Addresses) != 1 {
		t.Errorf("hook %+v", h)
	}
	for name, doc := range map[string]string{
		"no drift":      `{"format_version":"1.2","resource_drift":[]}`,
		"malformed":     `{`,
		"another shape": `{"format_version":"9.0"}`,
		"no plan":       "",
	} {
		d := newDriftWorld(doc, true)
		if _, err := d.finish(t); err != nil || len(d.ev.appended) != 0 || len(d.h.got) != 1 ||
			len(d.h.got[0].Addresses) != 0 {
			t.Errorf("%s: %v, events %d, hooks %+v", name, err, len(d.ev.appended), d.h.got)
		}
	}
	d = newDriftWorld(drifted, true)
	d.s.run.TriggeredBy = ""
	delete(d.o.contents, "run-artifacts/"+d.s.run.Account.String()+"/"+d.s.run.ID.String()+"/PLANNING-2/"+
		report.PlanDocument)
	if _, err := d.finish(t); err != nil || len(d.ev.appended) != 0 {
		t.Errorf("a recorded plan the store lacks: %v", err)
	}
}

// TestUnitDriftFinishFails checks that a failed read of the plan, of the
// stack, of the outbox or of a hook fails the report, so the decision's
// transaction rolls back, and that a run that is not a drift detection
// run reaches no hook.
func TestUnitDriftFinishFails(t *testing.T) {
	for name, tc := range map[string]struct {
		events bool
		change func(*driftWorld)
	}{
		"recorded": {true, func(d *driftWorld) { d.s.fail = "Recorded" }},
		"open":     {true, func(d *driftWorld) { d.o.fail = "Open" }},
		"stack":    {true, func(d *driftWorld) { d.st.err = errDown }},
		"outbox":   {true, func(d *driftWorld) { d.ev.err = errDown }},
		"hook":     {true, func(d *driftWorld) { d.h.err = errDown }},
		"unbound":  {false, func(*driftWorld) {}},
	} {
		d := newDriftWorld(drifted, tc.events)
		tc.change(d)
		if d.st.err != nil {
			// The plan decision reads the stack's settings first.
			d.svc = report.New(report.Deps{
				DB: db{}, Store: d.s, Objects: d.o, Lifecycle: d.m, Stacks: &failingGet{d.st}, Events: d.ev,
				Now: time.Now,
			})
		}
		if _, err := d.finish(t); err == nil || name != "unbound" && !errors.Is(err, errDown) {
			t.Errorf("%s: %v", name, err)
		}
	}
	d := newDriftWorld(drifted, true)
	d.s.run.DriftDetection = false
	if _, err := d.finish(t); err != nil || len(d.h.got) != 0 || len(d.ev.appended) != 0 {
		t.Errorf("a proposed run: %v, %+v", err, d.h.got)
	}
}

// failingGet answers settings as st does and fails every stack read.
type failingGet struct{ st *stacks }

func (f *failingGet) Settings(ctx context.Context, a kernel.AccountID, id kernel.ULID) (stacksapi.Settings, error) {
	return f.st.settings, nil
}

func (f *failingGet) Get(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Stack, error) {
	return stacksapi.Stack{}, errDown
}

func (f *failingGet) LockForRun(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Settings, error) {
	return f.st.settings, nil
}
