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

// drifted is a plan's JSON whose refresh found local_file.x deleted
// outside the tool, and which would create it again, change f.g, whose
// code alone changed, leave c.d alone and read data.x.y.
const drifted = `{"format_version":"1.2","resource_drift":[{"address":"local_file.x","mode":"managed",
	"type":"local_file","name":"x","provider_name":"registry.opentofu.org/hashicorp/local",
	"change":{"actions":["delete"]}}],"resource_changes":[
	{"address":"local_file.x","mode":"managed","type":"local_file","name":"x",
	"provider_name":"registry.opentofu.org/hashicorp/local","change":{"actions":["create"]}},
	{"address":"c.d","mode":"managed","change":{"actions":["no-op"]}},
	{"address":"data.x.y","mode":"data","change":{"actions":["read"]}},
	{"address":"f.g","mode":"managed","change":{"actions":["update"]}}]}`

// TestUnitDriftFinish checks a drift detection run's finish: it marks
// every address its plan would change drifted at the finish's time, one
// only its code changed too, and not one the plan leaves alone or reads;
// it appends drift_detected on the stack, naming the run, its trigger
// and each of those resources with what the plan would do to it, and
// hands the hook the same addresses; a plan that changes nothing, though
// its refresh found a resource changed outside the tool, clears the
// stack's marks, and it, an unreadable plan and no plan at all hand the
// hook none and append nothing, the last two leaving the marks alone, as
// a drift detection run that fails does.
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
		*doc.Run.TriggeredBy != "drift-detection/web" || doc.Stack.ID != "web" ||
		!reflect.DeepEqual(doc.Resources, []runsapi.DriftResource{
			{
				Address: "local_file.x", Mode: "managed", Type: "local_file", Name: "x",
				Provider: "registry.opentofu.org/hashicorp/local", Actions: []string{"create"},
			},
			{Address: "f.g", Mode: "managed", Actions: []string{"update"}},
		}) {
		t.Errorf("event %+v, document %+v", ev, doc)
	}
	h := d.h.got[0]
	if h.Run != d.s.run.ID || h.Stack != d.s.run.Stack || h.Commit != "abc" ||
		!reflect.DeepEqual(h.Addresses, []string{"local_file.x", "f.g"}) {
		t.Errorf("hook %+v", h)
	}
	if !reflect.DeepEqual(d.s.drift, []driftWrite{
		{addresses: []string{"local_file.x", "f.g"}, at: time.Unix(1_000, 0).UTC()},
	}) {
		t.Errorf("the marks of a run that found drift = %+v", d.s.drift)
	}

	// A plan that changes only what its code changed marks that address,
	// announces it and hands it to the hook, which reconciles it.
	d = newDriftWorld(`{"format_version":"1.2","resource_changes":[
		{"address":"f.g","mode":"managed","change":{"actions":["update"]}}]}`, true)
	if _, err := d.finish(t); err != nil || len(d.ev.appended) != 1 || len(d.h.got) != 1 ||
		!reflect.DeepEqual(d.h.got[0].Addresses, []string{"f.g"}) || len(d.s.drift) != 1 ||
		!reflect.DeepEqual(d.s.drift[0].addresses, []string{"f.g"}) {
		t.Errorf("a code-only change: %v, events %d, hooks %+v, marks %+v", err, len(d.ev.appended),
			d.h.got, d.s.drift)
	}

	for name, doc := range map[string]string{
		"no change": `{"format_version":"1.2","resource_changes":[
			{"address":"c.d","mode":"managed","change":{"actions":["no-op"]}}],
			"resource_drift":[{"address":"c.d","mode":"managed","change":{"actions":["update"]}}]}`,
		"malformed":     `{`,
		"another shape": `{"format_version":"9.0"}`,
		"no plan":       "",
	} {
		d := newDriftWorld(doc, true)
		if _, err := d.finish(t); err != nil || len(d.ev.appended) != 0 || len(d.h.got) != 1 ||
			len(d.h.got[0].Addresses) != 0 {
			t.Errorf("%s: %v, events %d, hooks %+v", name, err, len(d.ev.appended), d.h.got)
		}
		cleared := len(d.s.drift) == 1 && len(d.s.drift[0].addresses) == 0
		if name == "no change" && !cleared || name != "no change" && len(d.s.drift) != 0 {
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

	d = newDriftWorld(drifted, true)
	if _, err := d.report(t, 2, kernel.RunStatePlanning, workersapi.ReportFailed); err != nil ||
		len(d.s.drift) != 0 || len(d.h.got) != 0 {
		t.Errorf("a failed drift detection run: %v, marks %+v, hooks %+v", err, d.s.drift, d.h.got)
	}
}

// TestUnitTrackedFinishClearsDrift checks that a tracked run that
// finishes clears every drift mark of its stack, after its apply and at
// the plan decision when its plan changes nothing, as a destroy run's
// succeeded destroy does; that a failed apply and a proposed run's finish
// clear none; and that a failed write fails the report.
func TestUnitTrackedFinishClearsDrift(t *testing.T) {
	cleared := func(w *world) bool { return len(w.s.drift) == 1 && len(w.s.drift[0].addresses) == 0 }
	unchanged := workersapi.Report{
		StateVersion: 2, State: kernel.RunStatePlanning, Event: workersapi.ReportSucceeded,
		Delta: &kernel.PlanDelta{},
	}
	applying := func() *world {
		w := newWorld(kernel.RunTypeTracked, kernel.RunStateApplying)
		w.applied(`{}`)
		return w
	}

	w := applying()
	if _, err := w.report(t, 2, kernel.RunStateApplying, workersapi.ReportSucceeded); err != nil || !cleared(w) {
		t.Errorf("an apply left the marks %+v, %v", w.s.drift, err)
	}
	w = applying()
	if _, err := w.report(t, 2, kernel.RunStateApplying, workersapi.ReportFailed); err != nil ||
		len(w.s.drift) != 0 {
		t.Errorf("a failed apply cleared %+v, %v", w.s.drift, err)
	}
	w = newWorld(kernel.RunTypeTracked, kernel.RunStatePlanning)
	got, err := w.send(t, unchanged)
	want(t, got, err, workersapi.ActionExit, kernel.RunStateFinished, 3)
	if !cleared(w) {
		t.Errorf("a tracked run with nothing to apply left the marks %+v", w.s.drift)
	}
	w = newWorld(kernel.RunTypeProposed, kernel.RunStatePlanning)
	if _, err := w.send(t, unchanged); err != nil || len(w.s.drift) != 0 {
		t.Errorf("a proposed run cleared %+v, %v", w.s.drift, err)
	}
	w = newWorld(kernel.RunTypeDestroy, kernel.RunStateDestroying)
	if _, err := w.report(t, 2, kernel.RunStateDestroying, workersapi.ReportSucceeded); err != nil || !cleared(w) {
		t.Errorf("a destroy left the marks %+v, %v", w.s.drift, err)
	}

	for name, failing := range map[string]func() (*world, workersapi.Report){
		"apply": func() (*world, workersapi.Report) {
			return applying(), workersapi.Report{
				StateVersion: 2, State: kernel.RunStateApplying, Event: workersapi.ReportSucceeded,
			}
		},
		"plan": func() (*world, workersapi.Report) {
			return newWorld(kernel.RunTypeTracked, kernel.RunStatePlanning), unchanged
		},
		"destroy": func() (*world, workersapi.Report) {
			return newWorld(kernel.RunTypeDestroy, kernel.RunStateDestroying), workersapi.Report{
				StateVersion: 2, State: kernel.RunStateDestroying, Event: workersapi.ReportSucceeded,
			}
		},
	} {
		w, r := failing()
		w.s.fail = "ReplaceDrift"
		if _, err := w.send(t, r); !errors.Is(err, errDown) {
			t.Errorf("%s whose marks fail to clear: %v", name, err)
		}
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
