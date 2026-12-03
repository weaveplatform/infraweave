package runs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// scheduledSteps read what a stack's schedules fired: the schedules.fire
// jobs the scheduler's tickers enqueued for each, one per unique key of
// the schedule and its fire time, and the runs each fire created, which
// carry schedule/<id> as their trigger. A schedule "falls due" as the
// platform's periodic tasks do: its next fire time is set to now, so a
// scenario reaches a cron time without waiting for it; one "was due"
// at a past time while no server ran, as after an outage.
//
// ref: decision 0011 § "Scheduling and cron"
// ref: decision 0016
type scheduledSteps struct {
	w *harness.World
}

func (s *scheduledSteps) register(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^the schedule "(\w+)" eventually fired (\d+) times?$`, s.fired)
	harness.ProcessOnly(sc, `^the schedule "(\w+)" created (\d+) runs?$`, s.created)
	harness.ProcessOnly(sc, `^the schedule "(\w+)"'s latest run names "(\w+)"$`, s.latest)
	harness.ProcessOnly(sc, `^the schedule "(\w+)" falls due$`, s.fallsDue)
	harness.ProcessOnly(sc, `^the schedule "(\w+)" was due at "([^"]+)" while no server ran$`, s.wasDue)
	harness.ProcessOnly(sc, `^servers A and B stop$`, s.stop)
	sc.Step(`^servers A and B start again$`, s.start)
	sc.Step(`^the answer's nextSchedule is the first time after now of '([^']+)' in "([^"]+)"$`, s.next)
	sc.Step(`^the answer's nextSchedule is postponed (\d+) minutes$`, s.postponed)
	sc.Step(`^a server logged "([^"]+)"$`, s.logged)
}

// fired waits until the schedule kept as key has want fire jobs that
// succeeded, and checks that it has no others: each fire time enqueues
// one job however many servers tick.
func (s *scheduledSteps) fired(ctx context.Context, key string, want int) error {
	var done, all int
	err := deps.Eventually(ctx, fmt.Sprintf("schedule %s to fire %d times", key, want),
		func(ctx context.Context) (bool, error) {
			err := s.w.Row(ctx, `SELECT count(*) FILTER (WHERE state = 'succeeded'), count(*)
				FROM jobs WHERE kind = 'schedules.fire' AND unique_key LIKE $1`,
				[]any{s.w.IDs[key] + "@%"}, &done, &all)
			return err == nil && done >= want && done == all, err
		})
	if err != nil {
		return err //nolint:wrapcheck // names what it waited for
	}
	if all != want {
		return fmt.Errorf("%w: schedule %s fired %d times, want %d", harness.ErrStep, key, all, want)
	}
	return nil
}

// created checks how many runs the schedule kept as key created.
func (s *scheduledSteps) created(ctx context.Context, key string, want int) error {
	var got int
	if err := s.w.Row(ctx, `SELECT count(*) FROM runs WHERE triggered_by = $1`,
		[]any{"schedule/" + s.w.IDs[key]}, &got); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if got != want {
		return fmt.Errorf("%w: schedule %s created %d runs, want %d", harness.ErrStep, key, got, want)
	}
	return nil
}

// latest keeps the ID of the newest run the schedule kept as key
// created as name.
func (s *scheduledSteps) latest(ctx context.Context, key, name string) error {
	var id kernel.ULID
	if err := s.w.Row(ctx, `SELECT id FROM runs WHERE triggered_by = $1
		ORDER BY created_at DESC LIMIT 1`, []any{"schedule/" + s.w.IDs[key]}, &id); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	s.w.IDs[name] = id.String()
	return nil
}

// fallsDue sets the next fire time of the schedule kept as key to now.
func (s *scheduledSteps) fallsDue(ctx context.Context, key string) error {
	return s.setNext(ctx, key, "now()")
}

// wasDue sets the next fire time of the schedule kept as key to at, a
// time the servers, stopped, did not fire it at.
func (s *scheduledSteps) wasDue(ctx context.Context, key, at string) error {
	if _, err := time.Parse(time.RFC3339, at); err != nil {
		return fmt.Errorf("%w: %q is not an RFC 3339 time", harness.ErrStep, at)
	}
	return s.setNext(ctx, key, harness.Literal(at)+"::timestamptz")
}

func (s *scheduledSteps) setNext(ctx context.Context, key, at string) error {
	var n int
	if err := s.w.Row(ctx, `WITH s AS (UPDATE scheduled_jobs SET next_fire_at = `+at+`
		WHERE id = $1 RETURNING 1) SELECT count(*) FROM s`,
		[]any{harness.UUIDOf(s.w.IDs[key])}, &n); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if n != 1 {
		return fmt.Errorf("%w: no schedule %s", harness.ErrStep, key)
	}
	return nil
}

// stop stops every server of the scenario, so no ticker runs.
func (s *scheduledSteps) stop(ctx context.Context) error {
	var err error
	for _, srv := range s.w.Servers {
		err = errors.Join(err, srv.Stop(ctx))
	}
	s.w.Servers, s.w.APIs, s.w.APITokens, s.w.API, s.w.Admin = nil, nil, nil, nil, nil
	return err
}

// start starts the scenario's two servers again on its database.
func (s *scheduledSteps) start(ctx context.Context) error { return s.w.TwoReplicas(ctx) }

// nextSchedule is the last answer's nextSchedule, a schedule's.
func (s *scheduledSteps) nextSchedule() (time.Time, error) {
	var out struct {
		NextSchedule *int64 `json:"nextSchedule"`
	}
	last := s.w.Last()
	if err := json.Unmarshal(last.Body, &out); err != nil || out.NextSchedule == nil {
		return time.Time{}, fmt.Errorf("%w: no nextSchedule in %d %s", harness.ErrStep, last.Status, last.Body)
	}
	return time.Unix(*out.NextSchedule, 0), nil
}

// next checks the last answer's nextSchedule against the first instant
// after now of the cron expression expr in zone.
func (s *scheduledSteps) next(expr, zone string) error {
	got, err := s.nextSchedule()
	if err != nil {
		return err
	}
	return firstAfterNow(got, expr, zone)
}

// firstAfterNow checks that got is the first instant after now of the
// cron expression expr in zone.
func firstAfterNow(got time.Time, expr, zone string) error {
	c, err := cron.Parse(expr)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	if want := cron.NextOf([]cron.Schedule{c}, time.Now(), loc); !got.Equal(want) {
		return fmt.Errorf("%w: nextSchedule is %s, want %s", harness.ErrStep, got.UTC(), want.UTC())
	}
	return nil
}

// postponed checks that the last answer's nextSchedule is minutes after
// the fire that postponed it. That fire happened within the last minute,
// as the step that waited for it shows, so nextSchedule lies in the
// minute before now plus minutes.
func (s *scheduledSteps) postponed(minutes int) error {
	got, err := s.nextSchedule()
	if err != nil {
		return err
	}
	latest := time.Now().Add(time.Duration(minutes) * time.Minute)
	if got.After(latest) || got.Before(latest.Add(-time.Minute)) {
		return fmt.Errorf("%w: nextSchedule %s is not %d minutes after a fire in the last minute",
			harness.ErrStep, got.UTC(), minutes)
	}
	return nil
}

// logged checks that a server of the scenario wrote line.
func (s *scheduledSteps) logged(line string) error {
	for _, srv := range s.w.Servers {
		if bytes.Contains(srv.Stdout(), []byte(line)) || bytes.Contains(srv.Stderr(), []byte(line)) {
			return nil
		}
	}
	return fmt.Errorf("%w: no server logged %q", harness.ErrStep, line)
}
