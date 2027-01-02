package scheduleshttp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/schedules/core/schedule"
)

// detections keeps drift detection configurations by stack; firing is
// not the handlers'.
type detections struct {
	schedule.Detections
	rows map[kernel.ULID]schedule.Detection
}

func (d *detections) CreateDetection(_ context.Context, in schedule.Detection) error {
	if _, ok := d.rows[in.Stack]; ok {
		return schedule.ErrDetectionExists
	}
	d.rows[in.Stack] = in
	return nil
}

func (d *detections) WriteDetection(_ context.Context, in schedule.Detection) error {
	d.rows[in.Stack] = in
	return nil
}

func (d *detections) GetDetection(_ context.Context, _ kernel.AccountID, stack kernel.ULID, _ bool) (schedule.Detection, error) {
	got, ok := d.rows[stack]
	if !ok {
		return schedule.Detection{}, schedule.ErrNotFound
	}
	return got, nil
}

func (d *detections) DeleteDetection(_ context.Context, _ kernel.AccountID, stack kernel.ULID) error {
	delete(d.rows, stack)
	return nil
}

// ends answers every run as not ended while busy is set, or fails with
// err.
type ends struct {
	busy bool
	err  error
}

func (e *ends) NotEnded(_ context.Context, _ kernel.AccountID, runs []kernel.ULID) ([]kernel.ULID, error) {
	if !e.busy {
		return nil, e.err
	}
	return runs, e.err
}

// TestUnitDriftDetection serves a drift detection configuration's create,
// replace, patch and delete: a second create answers 409, a replace and a
// patch answer its ETag, a configuration whose run has not ended answers
// no nextSchedule, a delete answers it marked deleted, and a stack
// without one answers 404.
func TestUnitDriftDetection(t *testing.T) {
	f := newFixture(t)
	in := &api.DriftDetectionIntegrationInput{Schedule: []string{"*/15 * * * *"}, Reconcile: true}
	created, err := f.s.StackIntegrationDriftDetectionCreate(f.ctx, api.StackIntegrationDriftDetectionCreateRequestObject{
		StackId: "web", Body: in,
	})
	if err != nil {
		t.Fatal(err)
	}
	c := created.(api.StackIntegrationDriftDetectionCreate200JSONResponse).Body
	if c.Schedule[0] != "*/15 * * * *" || c.Timezone != "UTC" || !c.Reconcile || c.IgnoreState || c.Deleted ||
		c.NextSchedule == nil {
		t.Errorf("created %+v", c)
	}
	_, err = f.s.StackIntegrationDriftDetectionCreate(f.ctx, api.StackIntegrationDriftDetectionCreateRequestObject{
		StackId: "web", Body: in,
	})
	if code, body := status(err); code != http.StatusConflict || !strings.Contains(body, "already-exists") {
		t.Errorf("a second create: %d %s", code, body)
	}
	res, err := f.s.StackIntegrationDriftDetectionUpdate(f.ctx, api.StackIntegrationDriftDetectionUpdateRequestObject{
		StackId: "web", Body: &api.DriftDetectionIntegrationInput{
			Schedule: []string{"0 * * * *"}, Timezone: new("Europe/Riga"), IgnoreState: new(true),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	up := res.(api.StackIntegrationDriftDetectionUpdate200JSONResponse)
	if *up.Headers.ETag != `"2"` || up.Body.Reconcile || !up.Body.IgnoreState || up.Body.Timezone != "Europe/Riga" {
		t.Errorf("updated %+v", up)
	}
	for stack, d := range f.dets.rows {
		run := kernel.NewULID()
		d.Run = &run
		f.dets.rows[stack] = d
	}
	f.ends.busy = true
	patched, err := f.s.StackIntegrationDriftDetectionPatch(f.ctx, api.StackIntegrationDriftDetectionPatchRequestObject{
		StackId: "web", Params: api.StackIntegrationDriftDetectionPatchParams{IfMatch: new(`"2"`)},
		Body: &api.MergePatch{"reconcile": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := patched.(api.StackIntegrationDriftDetectionPatch200JSONResponse)
	if !p.Body.Reconcile || !p.Body.IgnoreState || p.Body.Timezone != "Europe/Riga" || p.Body.NextSchedule != nil ||
		*p.Headers.ETag != `"3"` {
		t.Errorf("patched %+v", p)
	}
	if _, err := f.s.StackIntegrationDriftDetectionPatch(f.ctx, api.StackIntegrationDriftDetectionPatchRequestObject{
		StackId: "web", Params: api.StackIntegrationDriftDetectionPatchParams{IfMatch: new(`"1"`)},
	}); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a stale patch: %v", err)
	}
	f.ends.busy, f.ends.err = false, errors.New("runs down")
	if _, err := f.s.StackIntegrationDriftDetectionUpdate(f.ctx, api.StackIntegrationDriftDetectionUpdateRequestObject{
		StackId: "web", Body: in,
	}); !errors.Is(err, f.ends.err) {
		t.Errorf("a failed view: %v", err)
	}
	f.ends.err = nil
	gone, err := f.s.StackIntegrationDriftDetectionDelete(f.ctx, api.StackIntegrationDriftDetectionDeleteRequestObject{
		StackId: "web",
	})
	if err != nil {
		t.Fatal(err)
	}
	if g := gone.(api.StackIntegrationDriftDetectionDelete200JSONResponse).Body; !g.Deleted || g.NextSchedule != nil {
		t.Errorf("deleted %+v", g)
	}
	_, err = f.s.StackIntegrationDriftDetectionPatch(f.ctx, api.StackIntegrationDriftDetectionPatchRequestObject{
		StackId: "web", Body: &api.MergePatch{},
	})
	if code, _ := status(err); code != http.StatusNotFound {
		t.Errorf("a patch of an absent configuration answers %d", code)
	}
	_, err = f.s.StackIntegrationDriftDetectionCreate(f.ctx, api.StackIntegrationDriftDetectionCreateRequestObject{
		StackId: "web", Body: &api.DriftDetectionIntegrationInput{},
	})
	if code, body := status(err); code != http.StatusUnprocessableEntity || !strings.Contains(body, "/schedule") {
		t.Errorf("no schedule: %d %s", code, body)
	}
	if _, err := f.s.StackIntegrationDriftDetectionDelete(t.Context(),
		api.StackIntegrationDriftDetectionDeleteRequestObject{StackId: "web"}); err == nil {
		t.Error("a request without a principal was answered")
	}
	for name, err := range map[string]error{
		"update": func() error {
			_, err := f.s.StackIntegrationDriftDetectionUpdate(f.ctx,
				api.StackIntegrationDriftDetectionUpdateRequestObject{StackId: "web", Body: in})
			return err
		}(),
		"delete": func() error {
			_, err := f.s.StackIntegrationDriftDetectionDelete(f.ctx,
				api.StackIntegrationDriftDetectionDeleteRequestObject{StackId: "web"})
			return err
		}(),
	} {
		if code, _ := status(err); code != http.StatusNotFound {
			t.Errorf("%s of an absent configuration answers %d", name, code)
		}
	}
}
