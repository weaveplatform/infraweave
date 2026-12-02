package core

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// TestUnitDetectionInput checks the configuration's input rules: one or
// more cron expressions, each parsed at its own pointer, an IANA zone at
// /timezone, and UTC when the zone is absent.
func TestUnitDetectionInput(t *testing.T) {
	w := newWorld()
	for name, tc := range map[string]struct {
		in   DetectionInput
		want []string
	}{
		"no expression":    {DetectionInput{}, []string{"/schedule required"}},
		"a bad expression": {DetectionInput{Cron: []string{"* * * * *", "nope"}}, []string{"/schedule/1 format"}},
		"a bad zone":       {DetectionInput{Cron: []string{"* * * * *"}, Timezone: new("Mars/Olympus")}, []string{"/timezone format"}},
	} {
		_, err := w.svc.checkDetection(tc.in)
		if got := pointers(t, err); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	d, err := w.svc.checkDetection(DetectionInput{Cron: []string{"* * * * *"}, IgnoreState: true})
	if err != nil || d.Timezone != UTC || !d.NextFire.Equal(w.now.Add(time.Minute)) || !d.IgnoreState {
		t.Errorf("every minute: %+v, %v", d, err)
	}
}

// TestUnitDetectionService checks a configuration's create, read, replace
// and delete: one per stack, each write auditing the stack it names under
// DRIFT_DETECTION_INTEGRATION, a replace keeping the latest run and
// clearing the fire time it acted on, a stale version refused, and a
// stack without a configuration missing.
func TestUnitDetectionService(t *testing.T) {
	ctx := t.Context()
	w := newWorld()
	if _, err := w.svc.Detection(ctx, w.p, "web"); !isMissing(err) {
		t.Fatalf("an absent configuration: %v", err)
	}
	if _, err := w.svc.Detection(ctx, w.p, "api"); !isMissing(err) {
		t.Fatalf("an absent stack: %v", err)
	}
	d, err := w.svc.CreateDetection(ctx, w.p, "10.0.0.1", "web", DetectionInput{
		Cron: []string{"0 */6 * * *"}, Reconcile: true,
	})
	if err != nil || d.Version != 1 || d.Timezone != UTC || d.Stack != w.web.ID || !d.Reconcile ||
		!d.NextFire.Equal(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)) || len(w.st.holds) != 1 {
		t.Fatalf("create: %+v, %v", d, err)
	}
	e := w.store.audits[0]
	var meta struct {
		ID      string `json:"id"`
		StackID string `json:"stackId"`
	}
	_ = json.Unmarshal(e.AffectedResource.Metadata, &meta)
	if e.Action != "drift_detection_integration.create" || e.EventType != "CREATE" || e.RemoteIP != "10.0.0.1" ||
		e.AffectedResource.Type != "DRIFT_DETECTION_INTEGRATION" || e.AffectedResource.ID != w.web.ID.String() ||
		meta.ID != w.web.ID.String() || meta.StackID != "web" || e.Actor.Username != "alice" {
		t.Errorf("audit %+v", e)
	}
	var exists *Exists
	if _, err := w.svc.CreateDetection(ctx, w.p, "", "web", DetectionInput{Cron: []string{"0 0 * * *"}}); !errors.As(err, &exists) ||
		exists.Error() != `schedules: stack "web" has a drift detection configuration` {
		t.Errorf("a second create: %v", err)
	}
	if got, err := w.svc.Detection(ctx, w.p, "web"); err != nil || got.Version != 1 {
		t.Errorf("read: %+v, %v", got, err)
	}
	run := kernel.NewULID()
	w.store.dets[w.web.ID] = withFired(w.store.dets[w.web.ID], run)
	if _, err := w.svc.UpdateDetection(ctx, w.p, "", "web", kernel.ExpectVersions(2),
		DetectionInput{Cron: []string{"0 0 * * *"}}); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a stale replace: %v", err)
	}
	up, err := w.svc.UpdateDetection(ctx, w.p, "", "web", kernel.ExpectVersions(1),
		DetectionInput{Cron: []string{"0 0 * * *"}, Timezone: new("Europe/Riga"), IgnoreState: true})
	if err != nil || up.Version != 2 || up.Reconcile || !up.IgnoreState || up.Timezone != "Europe/Riga" ||
		*up.Run != run || w.store.dets[w.web.ID].FiredAt != nil || !up.CreatedAt.Equal(d.CreatedAt) {
		t.Errorf("replace: %+v, %v", up, err)
	}
	w.st.all["api"] = stacksapi.Stack{ID: kernel.NewULID(), Account: w.p.AccountID, Slug: "api"}
	if _, err := w.svc.UpdateDetection(ctx, w.p, "", "api", kernel.Expect{},
		DetectionInput{Cron: []string{"0 0 * * *"}}); !isMissing(err) {
		t.Errorf("a replace of an absent configuration: %v", err)
	}
	if _, err := w.svc.UpdateDetection(ctx, w.p, "", "web", kernel.Expect{}, DetectionInput{}); err == nil {
		t.Error("a refused replace was written")
	}
	if _, err := w.svc.DeleteDetection(ctx, w.p, "", "web", kernel.ExpectVersions(1)); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a stale delete: %v", err)
	}
	gone, err := w.svc.DeleteDetection(ctx, w.p, "", "web", kernel.ExpectAny())
	if err != nil || gone.Version != 2 || len(w.store.dets) != 0 {
		t.Errorf("delete: %+v, %v", gone, err)
	}
	if _, err := w.svc.DeleteDetection(ctx, w.p, "", "web", kernel.Expect{}); !isMissing(err) {
		t.Errorf("a delete of an absent configuration: %v", err)
	}
	if _, err := w.svc.DeleteDetection(ctx, w.p, "", "nope", kernel.Expect{}); !isMissing(err) {
		t.Errorf("a delete on an absent stack: %v", err)
	}
	if _, err := w.svc.CreateDetection(ctx, w.p, "", "nope", DetectionInput{Cron: []string{"0 0 * * *"}}); !isMissing(err) {
		t.Errorf("a create on an absent stack: %v", err)
	}
	if _, err := w.svc.CreateDetection(ctx, w.p, "", "web", DetectionInput{}); err == nil {
		t.Error("a refused create was written")
	}
	if _, err := w.svc.UpdateDetection(ctx, w.p, "", "nope", kernel.Expect{},
		DetectionInput{Cron: []string{"0 0 * * *"}}); !isMissing(err) {
		t.Errorf("a replace on an absent stack: %v", err)
	}
	actions := make([]string, 0, len(w.store.audits))
	for _, a := range w.store.audits {
		actions = append(actions, a.Action)
	}
	if !slices.Equal(actions, []string{
		"drift_detection_integration.create", "drift_detection_integration.update",
		"drift_detection_integration.delete",
	}) {
		t.Errorf("audits %v", actions)
	}
}

// TestUnitDetectionFailures checks that a store, audit or stack failure
// fails each write, and that a login-less principal is audited by its
// actor ID.
func TestUnitDetectionFailures(t *testing.T) {
	ctx := t.Context()
	boom := errors.New("boom")
	w := newWorld()
	w.p.Login = ""
	w.store.auditOK = false
	if _, err := w.svc.CreateDetection(ctx, w.p, "", "web", DetectionInput{Cron: []string{"0 0 * * *"}}); !errors.Is(err, errAudit) {
		t.Errorf("create audit: %v", err)
	}
	// The fake transaction keeps what a failed one wrote.
	w.store.auditOK, w.store.audits = true, nil
	delete(w.store.dets, w.web.ID)
	if _, err := w.svc.CreateDetection(ctx, w.p, "", "web", DetectionInput{Cron: []string{"0 0 * * *"}}); err != nil {
		t.Fatal(err)
	}
	if u := w.store.audits[0].Actor.Username; u != w.p.ActorID.String() {
		t.Errorf("username %q", u)
	}
	w.store.detErr = boom
	for name, err := range map[string]error{
		"create": func() error {
			delete(w.store.dets, w.web.ID)
			_, err := w.svc.CreateDetection(ctx, w.p, "", "web", DetectionInput{Cron: []string{"0 0 * * *"}})
			return err
		}(),
		"read": func() error { _, err := w.svc.Detection(ctx, w.p, "web"); return err }(),
		"view": func() error {
			_, err := w.svc.DriftDetections(ctx, w.p.AccountID, []kernel.ULID{w.web.ID})
			return err
		}(),
		"deleting": w.svc.Deleting(ctx, w.web),
	} {
		if !errors.Is(err, boom) {
			t.Errorf("%s: %v", name, err)
		}
	}
	w.store.detErr = nil
	w.store.dets[w.web.ID] = Detection{Account: w.p.AccountID, Stack: w.web.ID, Cron: []string{"0 0 * * *"}, Version: 1}
	w.store.auditOK = false
	if _, err := w.svc.UpdateDetection(ctx, w.p, "", "web", kernel.Expect{},
		DetectionInput{Cron: []string{"0 0 * * *"}}); !errors.Is(err, errAudit) {
		t.Errorf("update audit: %v", err)
	}
	if _, err := w.svc.DeleteDetection(ctx, w.p, "", "web", kernel.Expect{}); !errors.Is(err, errAudit) {
		t.Errorf("delete audit: %v", err)
	}
	w.store.auditOK = true
	w.st.holdErr = boom
	if _, err := w.svc.UpdateDetection(ctx, w.p, "", "web", kernel.Expect{},
		DetectionInput{Cron: []string{"0 0 * * *"}}); !errors.Is(err, boom) {
		t.Errorf("update hold: %v", err)
	}
	w.st.holdErr = nil
	if err := w.svc.Deleting(ctx, w.web); err != nil || len(w.store.dets) != 0 {
		t.Errorf("deleting: %v, %d left", err, len(w.store.dets))
	}
}

// TestUnitDetectionViews checks the stack view's projection: a
// configuration whose last run has not ended answers no next fire time,
// one whose run ended or that has none answers it, and a stack without
// one is left out.
func TestUnitDetectionViews(t *testing.T) {
	ctx := t.Context()
	w := newWorld()
	if got, err := w.svc.DriftDetections(ctx, w.p.AccountID, nil); err != nil || len(got) != 0 {
		t.Errorf("no stacks: %v, %v", got, err)
	}
	next := w.now.Add(time.Hour)
	busy, done := kernel.NewULID(), kernel.NewULID()
	other := kernel.NewULID()
	w.ends.busy[busy] = true
	w.store.dets[w.web.ID] = Detection{
		Account: w.p.AccountID, Stack: w.web.ID, Cron: []string{"0 * * * *"}, Timezone: UTC, NextFire: &next, Run: &busy,
	}
	w.store.dets[other] = Detection{Account: w.p.AccountID, Stack: other, Cron: []string{"0 * * * *"}, NextFire: &next, Run: &done}
	got, err := w.svc.DriftDetections(ctx, w.p.AccountID, []kernel.ULID{w.web.ID, other, kernel.NewULID()})
	if err != nil || len(got) != 2 || got[w.web.ID].NextFire != nil || !got[other].NextFire.Equal(next) ||
		got[w.web.ID].Cron[0] != "0 * * * *" {
		t.Errorf("views %+v, %v", got, err)
	}
	if v, err := w.svc.DetectionView(ctx, w.store.dets[w.web.ID]); err != nil || v.NextFire != nil {
		t.Errorf("a busy view: %+v, %v", v, err)
	}
	if v, err := w.svc.DetectionView(ctx, Detection{NextFire: &next}); err != nil || !v.NextFire.Equal(next) {
		t.Errorf("a view without a run: %+v, %v", v, err)
	}
	w.ends.err = errors.New("runs down")
	if _, err := w.svc.DriftDetections(ctx, w.p.AccountID, []kernel.ULID{w.web.ID}); !errors.Is(err, w.ends.err) {
		t.Errorf("view: %v", err)
	}
	if _, err := w.svc.DetectionView(ctx, w.store.dets[w.web.ID]); !errors.Is(err, w.ends.err) {
		t.Errorf("detection view: %v", err)
	}
}

// withFired is d after a fire at its next time that created run.
func withFired(d Detection, run kernel.ULID) Detection {
	d.FiredAt, d.Run = d.NextFire, &run
	return d
}

// isMissing reports whether err is a *Missing.
func isMissing(err error) bool {
	_, ok := errors.AsType[*Missing](err)
	return ok
}
