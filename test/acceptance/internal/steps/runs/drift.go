package runs

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// driftSteps read what a stack's drift detection fired: the
// schedules.drift jobs the scheduler's tickers enqueued for it, one per
// unique key of the stack and its fire time, the runs each fire and each
// reconciliation created, which carry drift-detection/<stack> as their
// trigger, the drift_detected events the outbox holds of the stack, and
// the drift marks a stack's view and a run's changes show. A
// stack's drift detection "falls due" as a schedule does: its next fire
// time is set to now, so a scenario reaches a cron time without waiting
// for it.
//
// ref: decision 0011 § "Scheduling and cron"
// ref: decision 0015 § "One event model"
type driftSteps struct {
	w *harness.World
}

func (d *driftSteps) register(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^the drift detection of "([\w-]+)" falls due$`, d.fallsDue)
	harness.ProcessOnly(sc, `^the drift detection of "([\w-]+)" eventually fired (\d+) times?$`, d.fired)
	harness.ProcessOnly(sc, `^the drift detection of "([\w-]+)" created (\d+) (PROPOSED|TRACKED) runs?$`, d.created)
	harness.ProcessOnly(sc, `^the drift detection of "([\w-]+)"'s latest (PROPOSED|TRACKED) run names "(\w+)"$`, d.latest)
	harness.ProcessOnly(sc, `^the run "(\w+)" is at the priority tier (\d+)$`, d.tier)
	harness.ProcessOnly(sc, `^the run "(\w+)" stays in the state "([A-Z_]+)" for (\d+) seconds$`, d.stays)
	harness.ProcessOnly(sc, `^the outbox holds (\d+) drift_detected events? of the stack "([\w-]+)"$`, d.events)
	harness.ProcessOnly(sc, `^the stack "([\w-]+)"'s drift_detected event names the run "(\w+)" and the resources "([^"]*)"$`,
		d.event)
	sc.Step(`^the answer's drift detection, its nextSchedule (aside|left out|set), is '([^']*)'$`, d.view)
	sc.Step(`^the answer's drift detection's nextSchedule is the first time after now of '([^']+)' in "([^"]+)"$`,
		d.next)
	sc.Step(`^the answer shows the stack "([\w-]+)" (not drifted|drifted by the run "(\w+)")$`, d.marked)
	sc.Step(`^the answer's edges are the (DRIFT|PLAN) changes "([^"]*)"$`, d.changes)
	sc.Step(`^the answer's change of "([^"]+)" drifted at a time kept as "(\w+)"$`, d.keepDrifted)
	sc.Step(`^the answer's change of "([^"]+)" drifted at the time kept as "(\w+)"$`, d.driftedAt)
	sc.Step(`^the answer's change of "([^"]+)" is not drifted$`, d.notDrifted)
}

// next checks the nextSchedule of the drift detection in the last
// answer, a stack, against the first instant after now of the cron
// expression expr in zone.
func (d *driftSteps) next(expr, zone string) error {
	var stack struct {
		Integrations *struct {
			DriftDetection *struct {
				NextSchedule *int64 `json:"nextSchedule"`
			} `json:"driftDetection"`
		} `json:"integrations"`
	}
	last := d.w.Last()
	if err := json.Unmarshal(last.Body, &stack); err != nil || stack.Integrations == nil ||
		stack.Integrations.DriftDetection == nil || stack.Integrations.DriftDetection.NextSchedule == nil {
		return fmt.Errorf("%w: no drift detection nextSchedule in %d %s", harness.ErrStep, last.Status, last.Body)
	}
	return firstAfterNow(time.Unix(*stack.Integrations.DriftDetection.NextSchedule, 0), expr, zone)
}

// marked checks the stack slug in the last answer, a stack or a page of
// a stack search: drifted by the run kept as run, its isDrifted true and
// its driftDetectedBy the run's ID, or not drifted, with neither.
func (d *driftSteps) marked(slug, how, run string) error {
	type stack struct {
		ID              string  `json:"id"`
		IsDrifted       bool    `json:"isDrifted"`
		DriftDetectedBy *string `json:"driftDetectedBy"`
	}
	var body struct {
		stack
		Edges []struct {
			Node stack `json:"node"`
		} `json:"edges"`
	}
	last := d.w.Last()
	if err := json.Unmarshal(last.Body, &body); err != nil {
		return fmt.Errorf("%w: answered %d %s", harness.ErrStep, last.Status, last.Body)
	}
	found := []stack{body.stack}
	for _, e := range body.Edges {
		found = append(found, e.Node)
	}
	for _, st := range found {
		if st.ID != slug {
			continue
		}
		by := ""
		if st.DriftDetectedBy != nil {
			by = *st.DriftDetectedBy
		}
		if how == "not drifted" && (st.IsDrifted || st.DriftDetectedBy != nil) ||
			how != "not drifted" && (!st.IsDrifted || by != d.w.IDs[run]) {
			return fmt.Errorf("%w: stack %s has isDrifted %t and driftDetectedBy %q", harness.ErrStep,
				slug, st.IsDrifted, by)
		}
		return nil
	}
	return fmt.Errorf("%w: no stack %s in %d %s", harness.ErrStep, slug, last.Status, last.Body)
}

// driftedChanges is a page of changes-v2 with each entity's drifted
// time.
type driftedChanges struct {
	Edges []struct {
		Node struct {
			Entity struct {
				ID      string `json:"id"`
				Drifted *int64 `json:"drifted"`
			} `json:"entity"`
			Phase string `json:"phase"`
			Type  string `json:"type"`
		} `json:"node"`
	} `json:"edges"`
}

// changes checks that the last answer, a page of changes-v2, lists want,
// comma-separated, in order, each an address and its change's type, as
// "local_file.marker DELETE", every one of phase.
func (d *driftSteps) changes(phase, want string) error {
	var page driftedChanges
	last := d.w.Last()
	if err := json.Unmarshal(last.Body, &page); err != nil {
		return fmt.Errorf("%w: answered %d %s", harness.ErrStep, last.Status, last.Body)
	}
	got := make([]string, 0, len(page.Edges))
	for _, e := range page.Edges {
		if e.Node.Phase != phase {
			return fmt.Errorf("%w: the change of %s is of the phase %s, want %s", harness.ErrStep,
				e.Node.Entity.ID, e.Node.Phase, phase)
		}
		got = append(got, e.Node.Entity.ID+" "+e.Node.Type)
	}
	if strings.Join(got, ", ") != want {
		return fmt.Errorf("%w: the changes are %q, want %q", harness.ErrStep, got, want)
	}
	return nil
}

// driftedOf reads the drifted time of the change of address in the last
// answer, a page of changes-v2; nil when the entity has none.
func (d *driftSteps) driftedOf(address string) (*int64, error) {
	var page driftedChanges
	last := d.w.Last()
	if err := json.Unmarshal(last.Body, &page); err != nil {
		return nil, fmt.Errorf("%w: answered %d %s", harness.ErrStep, last.Status, last.Body)
	}
	for _, e := range page.Edges {
		if e.Node.Entity.ID == address {
			return e.Node.Entity.Drifted, nil
		}
	}
	return nil, fmt.Errorf("%w: no change of %s in %s", harness.ErrStep, address, last.Body)
}

// keepDrifted keeps the drifted time of the change of address as name.
func (d *driftSteps) keepDrifted(address, name string) error {
	at, err := d.driftedOf(address)
	if err != nil {
		return err
	}
	if at == nil || *at <= 0 {
		return fmt.Errorf("%w: the change of %s has no drifted time", harness.ErrStep, address)
	}
	d.w.IDs[name] = strconv.FormatInt(*at, 10)
	return nil
}

// driftedAt checks that the change of address drifted at the time kept as
// name, the first time drift was detected on it.
func (d *driftSteps) driftedAt(address, name string) error {
	at, err := d.driftedOf(address)
	if err != nil {
		return err
	}
	if at == nil || strconv.FormatInt(*at, 10) != d.w.IDs[name] {
		return fmt.Errorf("%w: the change of %s drifted at %v, want %s", harness.ErrStep, address, at,
			d.w.IDs[name])
	}
	return nil
}

// notDrifted checks that the change of address has no drifted time.
func (d *driftSteps) notDrifted(address string) error {
	at, err := d.driftedOf(address)
	if err != nil {
		return err
	}
	if at != nil {
		return fmt.Errorf("%w: the change of %s drifted at %d", harness.ErrStep, address, *at)
	}
	return nil
}

// view checks the last answer's integrations.driftDetection, a stack's,
// against want with its nextSchedule set aside, a time the scenario does
// not pick; left out, it checks the answer has none, as while a drift
// detection or its reconciliation is in progress, and set that it has
// one.
func (d *driftSteps) view(how, want string) error {
	var stack struct {
		Integrations *struct {
			DriftDetection map[string]any `json:"driftDetection"`
		} `json:"integrations"`
	}
	last := d.w.Last()
	if err := json.Unmarshal(last.Body, &stack); err != nil || stack.Integrations == nil ||
		stack.Integrations.DriftDetection == nil {
		return fmt.Errorf("%w: no drift detection in %d %s", harness.ErrStep, last.Status, last.Body)
	}
	got := stack.Integrations.DriftDetection
	next, ok := got["nextSchedule"]
	if how == "left out" && ok || how == "set" && (!ok || next == nil) {
		return fmt.Errorf("%w: the drift detection's nextSchedule is %v", harness.ErrStep, next)
	}
	delete(got, "nextSchedule")
	var w map[string]any
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		return fmt.Errorf("%w: %s is not a JSON object", harness.ErrStep, want)
	}
	if !reflect.DeepEqual(got, w) {
		return fmt.Errorf("%w: the drift detection is %v, want %s", harness.ErrStep, got, want)
	}
	return nil
}

// stack is the ID of the scenario's stack slug.
func (d *driftSteps) stack(ctx context.Context, slug string) (kernel.ULID, error) {
	var id kernel.ULID
	if err := d.w.Row(ctx, `SELECT id FROM stacks WHERE slug = $1`, []any{slug}, &id); err != nil {
		return kernel.ULID{}, fmt.Errorf("%w: no stack %s: %w", harness.ErrStep, slug, err)
	}
	return id, nil
}

// fallsDue sets the next fire time of the stack slug's drift detection to
// now.
func (d *driftSteps) fallsDue(ctx context.Context, slug string) error {
	id, err := d.stack(ctx, slug)
	if err != nil {
		return err
	}
	var n int
	if err := d.w.Row(ctx, `WITH s AS (UPDATE drift_detection SET next_fire_at = now()
		WHERE stack_id = $1 RETURNING 1) SELECT count(*) FROM s`, []any{id}, &n); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if n != 1 {
		return fmt.Errorf("%w: stack %s has no drift detection", harness.ErrStep, slug)
	}
	return nil
}

// fired waits until the stack slug's drift detection has want fire jobs
// that succeeded, and checks that it has no others: each fire time
// enqueues one job however many servers tick.
func (d *driftSteps) fired(ctx context.Context, slug string, want int) error {
	id, err := d.stack(ctx, slug)
	if err != nil {
		return err
	}
	var done, all int
	err = deps.Eventually(ctx, fmt.Sprintf("drift detection of %s to fire %d times", slug, want),
		func(ctx context.Context) (bool, error) {
			err := d.w.Row(ctx, `SELECT count(*) FILTER (WHERE state = 'succeeded'), count(*)
				FROM jobs WHERE kind = 'schedules.drift' AND unique_key LIKE $1`,
				[]any{id.String() + "@%"}, &done, &all)
			return err == nil && done >= want && done == all, err
		})
	if err != nil {
		return err //nolint:wrapcheck // names what it waited for
	}
	if all != want {
		return fmt.Errorf("%w: drift detection of %s fired %d times, want %d", harness.ErrStep, slug, all, want)
	}
	return nil
}

// created checks how many runs of typ the stack slug's drift detection
// created, a PROPOSED one with the drift detection flag and a TRACKED one
// without.
func (d *driftSteps) created(ctx context.Context, slug string, want int, typ string) error {
	var got int
	if err := d.w.Row(ctx, `SELECT count(*) FROM runs WHERE triggered_by = $1 AND type = $2
		AND drift_detection = ($2 = 'PROPOSED')`, []any{"drift-detection/" + slug, typ}, &got); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if got != want {
		return fmt.Errorf("%w: drift detection of %s created %d %s runs, want %d", harness.ErrStep, slug,
			got, typ, want)
	}
	return nil
}

// latest keeps the ID of the newest run of typ the stack slug's drift
// detection created as name.
func (d *driftSteps) latest(ctx context.Context, slug, typ, name string) error {
	var id kernel.ULID
	if err := d.w.Row(ctx, `SELECT id FROM runs WHERE triggered_by = $1 AND type = $2
		ORDER BY created_at DESC LIMIT 1`, []any{"drift-detection/" + slug, typ}, &id); err != nil {
		return fmt.Errorf("%w: no %s run of the drift detection of %s: %w", harness.ErrStep, typ, slug, err)
	}
	d.w.IDs[name] = id.String()
	return nil
}

// tier checks the priority tier the run kept as key is claimed at.
func (d *driftSteps) tier(ctx context.Context, key string, want int) error {
	var got int
	if err := d.w.Row(ctx, `SELECT priority_tier FROM runs WHERE id = $1`,
		[]any{harness.UUIDOf(d.w.IDs[key])}, &got); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if got != want {
		return fmt.Errorf("%w: run %s is at tier %d, want %d", harness.ErrStep, key, got, want)
	}
	return nil
}

// stays checks the run kept as key's state every half second for
// seconds: a run the claim passes over stays READY although a worker is
// idle.
func (d *driftSteps) stays(ctx context.Context, key, state string, seconds int) error {
	end := time.Now().Add(time.Duration(seconds) * time.Second)
	for {
		var got string
		if err := d.w.Row(ctx, `SELECT state FROM runs WHERE id = $1`,
			[]any{harness.UUIDOf(d.w.IDs[key])}, &got); err != nil {
			return err //nolint:wrapcheck // names the query
		}
		if got != state {
			return fmt.Errorf("%w: run %s moved to %s", harness.ErrStep, key, got)
		}
		if time.Now().After(end) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err() //nolint:wrapcheck // the scenario's deadline
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// events checks how many drift_detected events the outbox holds of the
// stack slug.
func (d *driftSteps) events(ctx context.Context, want int, slug string) error {
	id, err := d.stack(ctx, slug)
	if err != nil {
		return err
	}
	var got int
	if err := d.w.Row(ctx, `SELECT count(*) FROM events WHERE kind = 'drift_detected'
		AND subject_kind = 'stack' AND subject_id = $1`, []any{id.String()}, &got); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if got != want {
		return fmt.Errorf("%w: the outbox holds %d drift_detected events of %s, want %d", harness.ErrStep,
			got, slug, want)
	}
	return nil
}

// event checks the stack slug's latest drift_detected event: the run
// kept as run found the drift, and its resources' addresses are want,
// comma-separated.
func (d *driftSteps) event(ctx context.Context, slug, run, want string) error {
	id, err := d.stack(ctx, slug)
	if err != nil {
		return err
	}
	var gotRun, stack, addresses string
	if err := d.w.Row(ctx, `SELECT document->'run'->>'id', document->'stack'->>'id',
			(SELECT string_agg(r->>'address', ', ') FROM jsonb_array_elements(document->'resources') r)
		FROM events WHERE kind = 'drift_detected' AND subject_kind = 'stack' AND subject_id = $1
		ORDER BY sequence DESC LIMIT 1`, []any{id.String()}, &gotRun, &stack, &addresses); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if gotRun != d.w.IDs[run] || stack != slug || addresses != strings.TrimSpace(want) {
		return fmt.Errorf("%w: the drift_detected event names run %s on %s with %q, want %s with %q",
			harness.ErrStep, gotRun, stack, addresses, d.w.IDs[run], want)
	}
	return nil
}
