package schedule

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// detect stores web's configuration, due at next.
func (f *firing) detect(next time.Time, change func(*Detection)) Detection {
	d := Detection{
		Account: f.p.AccountID, Stack: f.web.ID, Cron: []string{"*/10 * * * *"}, Timezone: UTC, NextFire: &next,
	}
	if change != nil {
		change(&d)
	}
	f.store.dets[d.Stack] = d
	return d
}

// driftJob is the fire job the ticker enqueued for d at at.
func (f *firing) driftJob(d Detection, at time.Time) queue.Job {
	body, _ := json.Marshal(DriftFire{Stack: d.Stack, At: at})
	return queue.Job{ID: 9, Kind: DriftKind.Name, Payload: body, Account: d.Account.ULID}
}

// TestUnitDriftSourceFires checks the ticker's drift source: a
// configuration that missed several times fires once, at the time it was
// due, keyed by its stack and that time, and moves to its first time
// after now; one whose expression no longer parses stops, logged; one not
// due stays; and a store or queue failure fails the batch.
func TestUnitDriftSourceFires(t *testing.T) {
	ctx := t.Context()
	f := newFiring()
	missed := f.detect(f.now.Add(-time.Hour), nil)
	broken := f.detect(f.now.Add(-2*time.Hour), func(d *Detection) {
		d.Stack, d.Cron = kernel.NewULID(), []string{"@daily"}
	})
	later := f.detect(f.now.Add(time.Minute), func(d *Detection) { d.Stack = kernel.NewULID() })
	src := f.svc.DriftSource()
	if src.Name() != "drift_detection" {
		t.Errorf("name %q", src.Name())
	}
	n, err := src.Fire(ctx, 10)
	if err != nil || n != 2 || len(f.jobs.enqueued) != 2 {
		t.Fatalf("fired %d, %v, enqueued %+v", n, err, f.jobs.enqueued)
	}
	for _, e := range f.jobs.enqueued {
		if e.kind != DriftKind || e.opts != 2 {
			t.Errorf("enqueued %+v", e)
		}
	}
	if p := f.jobs.enqueued[0].payload.(DriftFire); p.Stack != broken.Stack || !p.At.Equal(f.now.Add(-2*time.Hour)) {
		t.Errorf("first fire %+v", p)
	}
	if next := f.store.dets[missed.Stack].NextFire; next == nil || !next.Equal(f.now.Add(10*time.Minute)) {
		t.Errorf("the missed configuration moves to %v", next)
	}
	if next := f.store.dets[broken.Stack].NextFire; next != nil {
		t.Errorf("a broken configuration fires again at %v", next)
	}
	if next := f.store.dets[later.Stack].NextFire; !next.Equal(f.now.Add(time.Minute)) {
		t.Errorf("a configuration not due moved to %v", next)
	}
	if !strings.Contains(f.logs.String(), "drift detection stopped") {
		t.Errorf("logs %s", f.logs)
	}
	if n, err := src.Fire(ctx, 10); err != nil || n != 0 {
		t.Errorf("fired again: %d, %v", n, err)
	}
	boom := errors.New("boom")
	f.detect(f.now.Add(-time.Hour), nil)
	f.store.detErr = boom
	if _, err := src.Fire(ctx, 10); !errors.Is(err, boom) {
		t.Errorf("due: %v", err)
	}
	f.store.detErr, f.jobs.err = nil, boom
	if _, err := src.Fire(ctx, 10); !errors.Is(err, boom) {
		t.Errorf("enqueue: %v", err)
	}
	f.jobs.err, f.store.advanceErr = nil, boom
	if _, err := src.Fire(ctx, 10); !errors.Is(err, boom) {
		t.Errorf("advance: %v", err)
	}
}

// TestUnitHandleDriftCreates checks a fire on a stack that admits it: it
// creates a PROPOSED drift detection run on the tracked commit and branch,
// triggered by drift-detection/<slug>, records the fire and the run, and
// completes; the same job again creates nothing; and ignoreState fires on
// a stack whose state is not FINISHED.
func TestUnitHandleDriftCreates(t *testing.T) {
	ctx := t.Context()
	f := newFiring()
	at := f.now.Add(-time.Minute)
	d := f.detect(at, nil)
	if err := f.svc.HandleDrift(ctx, f.driftJob(d, at)); err != nil {
		t.Fatal(err)
	}
	if len(f.creator.requests) != 1 || len(f.jobs.completed) != 1 {
		t.Fatalf("requests %+v, completed %v", f.creator.requests, f.jobs.completed)
	}
	r := f.creator.requests[0]
	if r.Type != kernel.RunTypeProposed || !r.DriftDetection || r.TriggeredBy != "drift-detection/web" ||
		r.Commit.Hash != "abc" || r.Commit.Branch != "main" || r.Mode != runsapi.None || r.Stack != f.web.ID {
		t.Errorf("request %+v", r)
	}
	got := f.store.dets[d.Stack]
	if got.Run == nil || !got.FiredAt.Equal(at) {
		t.Errorf("recorded %+v", got)
	}
	if err := f.svc.HandleDrift(ctx, f.driftJob(d, at)); err != nil || len(f.creator.requests) != 1 ||
		len(f.jobs.completed) != 2 {
		t.Errorf("a repeated job: %v, %d requests", err, len(f.creator.requests))
	}
	f.states.state = "FAILED"
	f.store.dets[d.Stack] = Detection{Account: d.Account, Stack: d.Stack, IgnoreState: true}
	if err := f.svc.HandleDrift(ctx, f.driftJob(d, at)); err != nil || len(f.creator.requests) != 2 {
		t.Errorf("ignoreState: %v, %d requests", err, len(f.creator.requests))
	}
	f.st.tracked, f.st.head = nil, &stacksapi.Commit{Hash: "head"}
	f.store.dets[d.Stack] = Detection{Account: d.Account, Stack: d.Stack, IgnoreState: true}
	if err := f.svc.HandleDrift(ctx, f.driftJob(d, at)); err != nil || f.creator.requests[2].Commit.Hash != "head" {
		t.Errorf("the branch head: %v", err)
	}
}

// TestUnitHandleDriftSkips checks each fire that creates nothing but
// records its fire time and completes: on the public pool, while the last
// run has not ended, in a state other than FINISHED, without a tracked
// commit, and refused by the stack.
func TestUnitHandleDriftSkips(t *testing.T) {
	ctx := t.Context()
	at := time.Date(2026, 12, 1, 9, 59, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		change func(*firing, *Detection)
		log    string
	}{
		"public pool": {func(f *firing, _ *Detection) { f.st.pool = nil }, "public worker pool"},
		"in progress": {func(f *firing, d *Detection) {
			run := kernel.NewULID()
			d.Run, f.ends.busy[run] = &run, true
		}, "in progress"},
		"not finished": {func(f *firing, _ *Detection) { f.states.state = "FAILED" }, "the stack is FAILED"},
		"no commit":    {func(f *firing, _ *Detection) { f.st.tracked = nil }, "tracks no commit"},
		"refused": {func(f *firing, _ *Detection) {
			f.creator.err = runsapi.ErrCreationRefused
		}, runsapi.ErrCreationRefused.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFiring()
			d := f.detect(at, nil)
			tc.change(f, &d)
			f.store.dets[d.Stack] = d
			if err := f.svc.HandleDrift(ctx, f.driftJob(d, at)); err != nil {
				t.Fatal(err)
			}
			if len(f.creator.requests) != 0 || len(f.jobs.completed) != 1 ||
				!f.store.dets[d.Stack].FiredAt.Equal(at) || f.store.dets[d.Stack].Run != d.Run {
				t.Errorf("requests %+v, completed %v, %+v", f.creator.requests, f.jobs.completed, f.store.dets[d.Stack])
			}
			if !strings.Contains(f.logs.String(), tc.log) {
				t.Errorf("logs %s", f.logs)
			}
		})
	}
}

// TestUnitHandleDriftEnds checks the fires that complete with no effect,
// a payload the queue gives up on, and the failures that fail the job.
func TestUnitHandleDriftEnds(t *testing.T) {
	ctx := t.Context()
	boom := errors.New("boom")
	at := time.Date(2026, 12, 1, 9, 59, 0, 0, time.UTC)
	f := newFiring()
	if err := f.svc.HandleDrift(ctx, queue.Job{Payload: []byte(`{`)}); err == nil ||
		!errors.Is(err, errPayload) {
		t.Errorf("a bad payload: %v", err)
	}
	d := Detection{Account: f.p.AccountID, Stack: f.web.ID}
	if err := f.svc.HandleDrift(ctx, f.driftJob(d, at)); err != nil || len(f.jobs.completed) != 1 {
		t.Errorf("a deleted configuration: %v", err)
	}
	gone := Detection{Account: f.p.AccountID, Stack: kernel.NewULID()}
	if err := f.svc.HandleDrift(ctx, f.driftJob(gone, at)); err != nil || len(f.jobs.completed) != 2 {
		t.Errorf("a deleted stack: %v", err)
	}
	for name, tc := range map[string]func(*firing){
		"lock": func(f *firing) { f.st.lockErr = boom },
		"read": func(f *firing) { f.store.detErr = boom },
		"ends": func(f *firing) {
			f.ends.err = boom
			f.store.dets[f.web.ID] = withFired(f.store.dets[f.web.ID], kernel.NewULID())
		},
		"state":    func(f *firing) { f.states.err = boom },
		"create":   func(f *firing) { f.creator.err = boom },
		"recorded": func(f *firing) { f.store.firedErr = boom },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFiring()
			d := f.detect(at, nil)
			tc(f)
			if fired := f.store.dets[d.Stack].FiredAt; fired != nil {
				d := f.store.dets[d.Stack]
				d.FiredAt = nil
				f.store.dets[d.Stack] = d
			}
			if err := f.svc.HandleDrift(ctx, f.driftJob(d, at)); !errors.Is(err, boom) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

// TestUnitDriftFinished checks the finish hook: a run that found drift on
// a stack whose configuration reconciles creates a TRACKED run on the
// commit it planned, records it and notes the detection; a run that found
// none, a configuration that does not reconcile, a stack or configuration
// deleted since, a commit tracked since and a refused creation create
// nothing; and a failure fails the finish.
func TestUnitDriftFinished(t *testing.T) {
	ctx := t.Context()
	f := newFiring()
	detection := kernel.NewULID()
	drift := runsapi.Drift{
		Account: f.p.AccountID, Run: detection, Stack: f.web.ID, Commit: "abc", Addresses: []string{"local_file.x"},
	}
	if err := f.svc.Finished(ctx, runsapi.Drift{Account: f.p.AccountID, Stack: f.web.ID}); err != nil {
		t.Errorf("no drift: %v", err)
	}
	if err := f.svc.Finished(ctx, drift); err != nil || len(f.creator.requests) != 0 {
		t.Errorf("no configuration: %v", err)
	}
	f.detect(f.now, nil)
	if err := f.svc.Finished(ctx, drift); err != nil || len(f.creator.requests) != 0 {
		t.Errorf("no reconcile: %v", err)
	}
	f.detect(f.now, func(d *Detection) { d.Reconcile = true })
	if err := f.svc.Finished(ctx, drift); err != nil || len(f.creator.requests) != 1 {
		t.Fatalf("reconcile: %v", err)
	}
	r := f.creator.requests[0]
	if r.Type != kernel.RunTypeTracked || r.DriftDetection || r.TriggeredBy != "drift-detection/web" ||
		r.Commit.Hash != "abc" || r.Commit.Branch != "main" || !strings.Contains(r.Note, detection.String()) {
		t.Errorf("request %+v", r)
	}
	if f.store.dets[f.web.ID].Run == nil {
		t.Error("the reconciliation is not recorded")
	}
	moved := drift
	moved.Commit = "def"
	if err := f.svc.Finished(ctx, moved); err != nil || len(f.creator.requests) != 1 ||
		!strings.Contains(f.logs.String(), "tracked commit changed") {
		t.Errorf("a moved commit: %v, %s", err, f.logs)
	}
	gone := drift
	gone.Stack = kernel.NewULID()
	if err := f.svc.Finished(ctx, gone); err != nil {
		t.Errorf("a deleted stack: %v", err)
	}
	f.st.pool = nil
	if err := f.svc.Finished(ctx, drift); err != nil || len(f.creator.requests) != 1 ||
		!strings.Contains(f.logs.String(), "drift not reconciled") {
		t.Errorf("a refused reconciliation: %v", err)
	}
	boom := errors.New("boom")
	for name, tc := range map[string]func(*firing){
		"lock":     func(f *firing) { f.st.lockErr = boom },
		"read":     func(f *firing) { f.store.detErr = boom },
		"create":   func(f *firing) { f.creator.err = boom },
		"recorded": func(f *firing) { f.store.firedErr = boom },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFiring()
			f.detect(f.now, func(d *Detection) { d.Reconcile = true })
			tc(f)
			drift.Account = f.p.AccountID
			drift.Stack = f.web.ID
			if err := f.svc.Finished(ctx, drift); !errors.Is(err, boom) {
				t.Errorf("err = %v", err)
			}
		})
	}
}
