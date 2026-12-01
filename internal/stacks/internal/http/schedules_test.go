package http

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/internal/core"
)

// scheduleReader answers schedules for every stack, or fails with err.
type scheduleReader struct {
	schedules []stacksapi.Schedule
	err       error
}

func (r scheduleReader) Schedules(_ context.Context, _ kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID][]stacksapi.Schedule, error) {
	out := map[kernel.ULID][]stacksapi.Schedule{}
	for _, id := range stacks {
		out[id] = r.schedules
	}
	return out, r.err
}

// TestUnitScheduleViews checks that a stack's view lists its schedules by
// kind, each task and delete in the stack's slug, a run with its runtime
// configuration, and that a failed read or a configuration that does not
// decode fails the view.
func TestUnitScheduleViews(t *testing.T) {
	t.Parallel()
	server := New(core.New(core.Deps{Store: requestViewStore{}}), nil, requestViewAuth{}, requestViewSpaces{}, nil)
	account := kernel.NewAccountID()
	stacks := []core.Stack{{Settings: stacksapi.Settings{
		Stack: stacksapi.Stack{ID: kernel.NewULID(), Slug: "web", Space: account.ULID}, VendorConfig: []byte(`{}`),
	}}}
	views, err := server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...)
	if err != nil || len(views[0].ScheduledRuns)+len(views[0].ScheduledTasks)+len(views[0].ScheduledDeletes) != 0 {
		t.Fatal("an unbound domain lists schedules", views, err)
	}
	at, next := time.Unix(100, 0), time.Unix(200, 0)
	zone := "UTC"
	run := stacksapi.Schedule{
		ID: kernel.NewULID(), Kind: stacksapi.ScheduleRun, Name: "Nightly", Cron: []string{"0 2 * * *"},
		Timezone: &zone, NextFire: &next, RuntimeConfig: json.RawMessage(`{"projectRoot":"infra"}`),
	}
	server.BindSchedules(scheduleReader{schedules: []stacksapi.Schedule{
		run,
		{ID: kernel.NewULID(), Kind: stacksapi.ScheduleTask, Command: "make", Timestamp: &at, NextFire: &at},
		{ID: kernel.NewULID(), Kind: stacksapi.ScheduleDelete, DeleteResources: true, Timestamp: &at, NextFire: &at},
	}})
	views, err = server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...)
	if err != nil {
		t.Fatal(err)
	}
	v := views[0]
	if len(v.ScheduledRuns) != 1 || v.ScheduledRuns[0].Name != "Nightly" ||
		(*v.ScheduledRuns[0].CronSchedule)[0] != "0 2 * * *" || *v.ScheduledRuns[0].NextSchedule != 200 ||
		v.ScheduledRuns[0].CustomRuntimeConfig.ProjectRoot != "infra" || v.ScheduledRuns[0].TimestampSchedule != nil {
		t.Errorf("runs %+v", v.ScheduledRuns)
	}
	if len(v.ScheduledTasks) != 1 || v.ScheduledTasks[0].Stack != "web" || v.ScheduledTasks[0].Command != "make" ||
		*v.ScheduledTasks[0].TimestampSchedule != 100 || v.ScheduledTasks[0].CronSchedule != nil {
		t.Errorf("tasks %+v", v.ScheduledTasks)
	}
	if len(v.ScheduledDeletes) != 1 || v.ScheduledDeletes[0].Stack != "web" || !v.ScheduledDeletes[0].ShouldDeleteResources {
		t.Errorf("deletes %+v", v.ScheduledDeletes)
	}
	run.RuntimeConfig = json.RawMessage(`[`)
	server.BindSchedules(scheduleReader{schedules: []stacksapi.Schedule{run}})
	if _, err := server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...); err == nil {
		t.Error("a configuration that does not decode was answered")
	}
	broken := errors.New("schedules unavailable")
	server.BindSchedules(scheduleReader{err: broken})
	if _, err := server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...); !errors.Is(err, broken) {
		t.Fatalf("err = %v", err)
	}
}
