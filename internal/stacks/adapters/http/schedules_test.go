package stackshttp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
)

// scheduleReader answers schedules for every stack, or fails with err.
type scheduleReader struct {
	schedules []stacksapi.Schedule
	err       error
	detection *stacksapi.DriftDetection
	detectErr error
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
	server := New(stack.New(stack.Deps{Store: requestViewStore{}}), nil, requestViewAuth{}, requestViewSpaces{}, nil)
	account := kernel.NewAccountID()
	stacks := []stack.Stack{{Settings: stacksapi.Settings{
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

// DriftDetections answers detection for every stack when it is set, or
// fails with detectErr.
func (r scheduleReader) DriftDetections(_ context.Context, _ kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]stacksapi.DriftDetection, error) {
	out := map[kernel.ULID]stacksapi.DriftDetection{}
	for _, id := range stacks {
		if r.detection != nil {
			out[id] = *r.detection
		}
	}
	return out, r.detectErr
}

// TestUnitDriftDetectionView checks that a stack without a drift detection
// configuration answers none among its integrations, that one with a configuration
// answers it under integrations.driftDetection beside empty integrations
// of every other kind, its nextSchedule null while detection is in
// progress, and that a failed read fails the view.
func TestUnitDriftDetectionView(t *testing.T) {
	t.Parallel()
	server := New(stack.New(stack.Deps{Store: requestViewStore{}}), nil, requestViewAuth{}, requestViewSpaces{}, nil)
	account := kernel.NewAccountID()
	stacks := []stack.Stack{{Settings: stacksapi.Settings{
		Stack: stacksapi.Stack{ID: kernel.NewULID(), Slug: "web", Space: account.ULID}, VendorConfig: []byte(`{}`),
	}}}
	server.BindSchedules(scheduleReader{})
	views, err := server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...)
	if err != nil || views[0].Integrations == nil || views[0].Integrations.DriftDetection != nil {
		t.Fatal("a stack without drift detection answers one", views, err)
	}
	next := time.Unix(300, 0)
	server.BindSchedules(scheduleReader{detection: &stacksapi.DriftDetection{
		Cron: []string{"*/5 * * * *"}, Timezone: "Europe/Riga", Reconcile: true, NextFire: &next,
	}})
	views, err = server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...)
	if err != nil || views[0].Integrations == nil || views[0].Integrations.DriftDetection == nil {
		t.Fatal("no drift detection", views, err)
	}
	in := views[0].Integrations
	d := in.DriftDetection
	if d.Schedule[0] != "*/5 * * * *" || d.Timezone != "Europe/Riga" || !d.Reconcile || d.IgnoreState ||
		d.Deleted || *d.NextSchedule != 300 || in.Azure == nil || in.Webhooks == nil ||
		in.Slack.ChannelNames == nil || in.AwsV2 == nil {
		t.Errorf("integrations %+v, drift detection %+v", in, d)
	}
	server.BindSchedules(scheduleReader{detection: &stacksapi.DriftDetection{Cron: []string{"@daily"}, Timezone: "UTC"}})
	views, err = server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...)
	if err != nil || views[0].Integrations.DriftDetection.NextSchedule != nil {
		t.Errorf("a detection in progress answers a next time: %v", err)
	}
	broken := errors.New("drift detection unavailable")
	server.BindSchedules(scheduleReader{detectErr: broken})
	if _, err := server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...); !errors.Is(err, broken) {
		t.Fatalf("err = %v", err)
	}
}

func TestUnitStackNotificationCount(t *testing.T) {
	t.Parallel()
	server := New(stack.New(stack.Deps{Store: requestViewStore{}}), nil, requestViewAuth{}, requestViewSpaces{}, nil)
	account := kernel.NewAccountID()
	noted, quiet := kernel.NewULID(), kernel.NewULID()
	stacks := make([]stack.Stack, 0, 2)
	for _, id := range []kernel.ULID{noted, quiet} {
		stacks = append(stacks, stack.Stack{Settings: stacksapi.Settings{
			Stack: stacksapi.Stack{ID: id, Slug: "web", Space: account.ULID}, VendorConfig: []byte(`{}`),
		}})
	}
	var broken error
	server.BindNotificationCounts(func(context.Context, kernel.Principal, []kernel.ULID) (map[kernel.ULID]int32, error) {
		return map[kernel.ULID]int32{noted: 3}, broken
	})
	views, err := server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...)
	if err != nil || views[0].NotificationCount != 3 || views[1].NotificationCount != 0 {
		t.Errorf("views %+v, %v", views, err)
	}
	broken = errors.New("the inbox is away")
	if _, err := server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...); !errors.Is(err, broken) {
		t.Errorf("err = %v", err)
	}
}
