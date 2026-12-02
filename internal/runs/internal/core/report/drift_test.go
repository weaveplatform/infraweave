package report_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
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
// found drift marks its resources drifted at the finish's time, appends
// drift_detected on the stack, naming the run, its trigger and each
// resource, and hands the hook its addresses; a plan without drift
// clears the stack's marks, and it, an unreadable plan and no plan at
// all hand the hook none and append nothing, the last two leaving the
// marks alone.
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
	if !reflect.DeepEqual(d.s.drift, []driftWrite{
		{addresses: []string{"local_file.x"}, at: time.Unix(1_000, 0).UTC()},
	}) {
		t.Errorf("the marks of a run that found drift = %+v", d.s.drift)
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
		cleared := len(d.s.drift) == 1 && len(d.s.drift[0].addresses) == 0 && !d.s.drift[0].cleared
		if name == "no drift" && !cleared || name != "no drift" && len(d.s.drift) != 0 {
			t.Errorf("%s: the marks were written as %+v", name, d.s.drift)
		}
	}
	d = newDriftWorld(drifted, true)
	d.s.run.TriggeredBy = ""
	delete(d.o.contents, "run-artifacts/"+d.s.run.Account.String()+"/"+d.s.run.ID.String()+"/PLANNING-2/"+
		report.PlanDocument)
	if _, err := d.finish(t); err != nil || len(d.ev.appended) != 0 || len(d.s.drift) != 0 {
		t.Errorf("a recorded plan the store lacks: %v, marks %+v", err, d.s.drift)
	}
}

// repairs is a plan's JSON that changes a.b in place, leaves c.d alone,
// reads data.x.y, moves e.old to e.new and creates f.g.
const repairs = `{"format_version":"1.2","resource_changes":[
	{"address":"a.b","mode":"managed","change":{"actions":["update"]}},
	{"address":"c.d","mode":"managed","change":{"actions":["no-op"]}},
	{"address":"data.x.y","mode":"data","change":{"actions":["read"]}},
	{"address":"e.new","previous_address":"e.old","mode":"managed","change":{"actions":["no-op"]}},
	{"address":"f.g","mode":"managed","change":{"actions":["create"]}}]}`

// newRepair is a tracked run in APPLYING that recorded its outputs and,
// while planning, the plan's JSON doc.
func newRepair(doc string) *world {
	w := newWorld(kernel.RunTypeTracked, kernel.RunStateApplying)
	w.applied(`{}`)
	w.s.plan = w.s.run.Account.String() + "/" + w.s.run.ID.String() + "/PLANNING-1/" +
		report.PlanDocument
	w.o.contents["run-artifacts/"+w.s.plan] = doc
	return w
}

// TestUnitApplyClearsDrift checks that a tracked run's succeeded apply
// clears the drift marks of the addresses its plan changes, a moved
// resource's under both its addresses, and none for a plan that changes
// nothing, one it cannot read, one retention removed or none at all; that
// a failed apply clears none; that a destroy run's succeeded destroy
// clears every mark of its stack; and that a failed read or write fails
// the report.
func TestUnitApplyClearsDrift(t *testing.T) {
	apply := func(w *world, ev workersapi.ReportEvent) error {
		_, err := w.report(t, 2, kernel.RunStateApplying, ev)
		return err
	}
	w := newRepair(repairs)
	if err := apply(w, workersapi.ReportSucceeded); err != nil || !reflect.DeepEqual(w.s.drift,
		[]driftWrite{{cleared: true, addresses: []string{"a.b", "e.new", "e.old", "f.g"}}}) {
		t.Errorf("an apply cleared %+v, %v", w.s.drift, err)
	}
	w = newRepair(repairs)
	if err := apply(w, workersapi.ReportFailed); err != nil || len(w.s.drift) != 0 {
		t.Errorf("a failed apply cleared %+v, %v", w.s.drift, err)
	}
	for name, change := range map[string]func(*world){
		"no changes": func(w *world) {
			w.o.contents["run-artifacts/"+w.s.plan] = `{"format_version":"1.2","resource_changes":[
				{"address":"c.d","mode":"managed","change":{"actions":["no-op"]}}]}`
		},
		"another format": func(w *world) {
			w.o.contents["run-artifacts/"+w.s.plan] = `{"format_version":"9.0"}`
		},
		"expired": func(w *world) { delete(w.o.contents, "run-artifacts/"+w.s.plan) },
		"no plan": func(w *world) { w.s.plan = "" },
	} {
		w := newRepair(repairs)
		change(w)
		if err := apply(w, workersapi.ReportSucceeded); err != nil || len(w.s.drift) != 0 {
			t.Errorf("%s: cleared %+v, %v", name, w.s.drift, err)
		}
	}
	for name, change := range map[string]func(*world){
		"planned": func(w *world) { w.s.fail = "Planned again" },
		"open":    func(w *world) { w.o.failAgain = w.s.plan },
		"clear":   func(w *world) { w.s.fail = "ClearDrifted" },
	} {
		// The outputs' descriptions read the plan first, so each read
		// fails the second time, which is the repair's.
		w := newRepair(repairs)
		change(w)
		if err := apply(w, workersapi.ReportSucceeded); !errors.Is(err, errDown) || len(w.m.reqs) != 0 {
			t.Errorf("%s: %v, moved %+v", name, err, w.m.reqs)
		}
	}

	w = newWorld(kernel.RunTypeDestroy, kernel.RunStateDestroying)
	if _, err := w.report(t, 2, kernel.RunStateDestroying, workersapi.ReportSucceeded); err != nil ||
		len(w.s.drift) != 1 || w.s.drift[0].cleared || len(w.s.drift[0].addresses) != 0 {
		t.Errorf("a destroy left the marks %+v, %v", w.s.drift, err)
	}
	w = newWorld(kernel.RunTypeDestroy, kernel.RunStateDestroying)
	w.s.fail = "ReplaceDrift"
	if _, err := w.report(t, 2, kernel.RunStateDestroying, workersapi.ReportSucceeded); !errors.Is(err,
		errDown) || len(w.m.reqs) != 0 {
		t.Errorf("a destroy whose marks fail to clear: %v, moved %+v", err, w.m.reqs)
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
		"marks":    {true, func(d *driftWorld) { d.s.fail = "ReplaceDrift" }},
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
