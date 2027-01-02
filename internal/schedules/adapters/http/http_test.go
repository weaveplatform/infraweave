package scheduleshttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/schedules/core/schedule"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

type noTx struct{ pgx.Tx }

func (noTx) Commit(context.Context) error   { return nil }
func (noTx) Rollback(context.Context) error { return nil }

type db struct{}

func (db) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return noTx{}, nil }

// memory is a schedule.Store over a map; firing is not the handlers'.
type memory struct {
	schedule.Store
	mu   sync.Mutex
	rows map[kernel.ULID]schedule.Schedule
}

func (m *memory) Create(_ context.Context, s schedule.Schedule) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows[s.ID] = s
	return nil
}

func (m *memory) Write(ctx context.Context, s schedule.Schedule, _ bool) error {
	return m.Create(ctx, s)
}

func (m *memory) Get(_ context.Context, _ kernel.AccountID, id kernel.ULID, _ bool) (schedule.Schedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.rows[id]
	if !ok {
		return schedule.Schedule{}, schedule.ErrNotFound
	}
	return s, nil
}

func (m *memory) Delete(_ context.Context, _ kernel.AccountID, id kernel.ULID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, id)
	return nil
}

func (*memory) ByStacks(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]schedule.Schedule, error) {
	return map[kernel.ULID][]schedule.Schedule{}, nil
}

func (*memory) DeleteStack(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

func (*memory) Audit(context.Context, kernel.AuditEntry) error { return nil }

type stacks struct {
	stacksapi.Stacks
	web stacksapi.Stack
}

func (s stacks) BySlug(_ context.Context, _ kernel.AccountID, slug string) (stacksapi.Stack, error) {
	if slug != s.web.Slug {
		return stacksapi.Stack{}, stacksapi.ErrNotFound
	}
	return s.web, nil
}

func (stacks) Hold(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

func (s stacks) Settings(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Settings, error) {
	return stacksapi.Settings{Stack: s.web, Vendor: "terraform"}, nil
}

type authz struct {
	accessapi.Authorizer
	allow bool
}

func (a *authz) Authorize(context.Context, kernel.Principal, accessapi.Action, kernel.ULID) (bool, error) {
	return a.allow, nil
}

// runtime stores a configuration as the API's RuntimeConfig, its
// projectRoot alone, and shows it as stored, or shows public when set.
type runtime struct{ public json.RawMessage }

func (runtime) Check(raw json.RawMessage, _ string) (runsapi.CheckedRuntimeConfig, error) {
	var in struct {
		ProjectRoot string `json:"projectRoot"`
	}
	_ = json.Unmarshal(raw, &in)
	stored, _ := json.Marshal(map[string]string{"projectRoot": in.ProjectRoot})
	return runsapi.CheckedRuntimeConfig{Stored: stored}, nil
}

func (r *runtime) Public(stored json.RawMessage) (json.RawMessage, error) {
	if r.public != nil {
		return r.public, nil
	}
	return stored, nil
}

type fixture struct {
	s     Server
	ctx   context.Context
	authz *authz
	rt    *runtime
	dets  *detections
	ends  *ends
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	acct := kernel.NewAccountID()
	web := stacksapi.Stack{ID: kernel.NewULID(), Account: acct, Slug: "web"}
	a, rt := &authz{}, &runtime{}
	dets, e := &detections{rows: map[kernel.ULID]schedule.Detection{}}, &ends{}
	svc := schedule.New(schedule.Deps{
		Store: &memory{rows: map[kernel.ULID]schedule.Schedule{}}, Detections: dets, DB: db{}, Stacks: stacks{web: web},
		Authz: a, Runtime: rt, Ends: e,
	})
	ctx := kernel.WithPrincipal(t.Context(), kernel.Principal{
		Kind: kernel.PrincipalUser, AccountID: acct, Login: "alice",
	})
	return fixture{s: New(svc), ctx: accessapi.WithClientAddr(ctx, "10.0.0.1"), authz: a, rt: rt, dets: dets, ends: e}
}

// status is err as the problem layer answers it.
func status(err error) (int, string) {
	w := httptest.NewRecorder()
	problem.ResponseError(w, nil, err)
	return w.Code, w.Body.String()
}

// TestUnitRuns serves a scheduled run's create, read, replace, patch and
// delete: a replace and a patch answer its ETag, a patch that does not
// name runtimeConfig keeps the run's, and a runtimeConfig without its
// action answers 403 naming it.
func TestUnitRuns(t *testing.T) {
	f := newFixture(t)
	cron := []string{"0 2 * * *"}
	created, err := f.s.StackScheduledRunCreate(f.ctx, api.StackScheduledRunCreateRequestObject{
		StackId: "web", Body: &api.ScheduledRunInput{Name: "Nightly", CronSchedule: &cron},
	})
	if err != nil {
		t.Fatal(err)
	}
	run := created.(api.StackScheduledRunCreate201JSONResponse).Body
	if run.Name != "Nightly" || *run.Timezone != "UTC" || run.NextSchedule == nil || run.CustomRuntimeConfig != nil {
		t.Errorf("created %+v", run)
	}
	cfg := &api.RuntimeConfigInput{ProjectRoot: new("infra")}
	_, err = f.s.StackScheduledRunUpdate(f.ctx, api.StackScheduledRunUpdateRequestObject{
		StackId: "web", ScheduledRunId: run.Id,
		Body: &api.ScheduledRunInput{Name: "Nightly", CronSchedule: &cron, RuntimeConfig: cfg},
	})
	if code, body := status(err); code != http.StatusForbidden ||
		!strings.Contains(body, "RUN_TRIGGER_WITH_CUSTOM_RUNTIME_CONFIG") {
		t.Errorf("without the action: %d %s", code, body)
	}
	f.authz.allow = true
	res, err := f.s.StackScheduledRunUpdate(f.ctx, api.StackScheduledRunUpdateRequestObject{
		StackId: "web", ScheduledRunId: run.Id,
		Body: &api.ScheduledRunInput{Name: "Nightly", CronSchedule: &cron, RuntimeConfig: cfg},
	})
	if err != nil {
		t.Fatal(err)
	}
	up := res.(api.StackScheduledRunUpdate200JSONResponse)
	if *up.Headers.ETag != `"2"` || up.Body.CustomRuntimeConfig == nil ||
		up.Body.CustomRuntimeConfig.ProjectRoot != "infra" {
		t.Errorf("updated %+v %v", up.Body, *up.Headers.ETag)
	}
	patched, err := f.s.StackScheduledRunPatch(f.ctx, api.StackScheduledRunPatchRequestObject{
		StackId: "web", ScheduledRunId: run.Id,
		Params: api.StackScheduledRunPatchParams{IfMatch: new(`"2"`)},
		Body:   &api.MergePatch{"name": "Renamed", "cronSchedule": nil, "timezone": nil, "timestampSchedule": 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := patched.(api.StackScheduledRunPatch200JSONResponse)
	if p.Body.Name != "Renamed" || p.Body.CronSchedule != nil || p.Body.Timezone != nil ||
		*p.Body.TimestampSchedule != 1 || p.Body.CustomRuntimeConfig == nil || *p.Headers.ETag != `"3"` {
		t.Errorf("patched %+v", p.Body)
	}
	patched, err = f.s.StackScheduledRunPatch(f.ctx, api.StackScheduledRunPatchRequestObject{
		StackId: "web", ScheduledRunId: run.Id, Body: &api.MergePatch{"runtimeConfig": nil},
	})
	if err != nil || patched.(api.StackScheduledRunPatch200JSONResponse).Body.CustomRuntimeConfig != nil {
		t.Errorf("a patch clearing runtimeConfig = %+v, %v", patched, err)
	}
	if _, err := f.s.StackScheduledRunPatch(f.ctx, api.StackScheduledRunPatchRequestObject{
		StackId: "web", ScheduledRunId: run.Id, Params: api.StackScheduledRunPatchParams{IfMatch: new(`"1"`)},
	}); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a stale patch = %v", err)
	}
	read, err := f.s.StackScheduledRun(f.ctx, api.StackScheduledRunRequestObject{
		StackId: "web", Params: api.StackScheduledRunParams{Id: run.Id},
	})
	if err != nil || read.(api.StackScheduledRun200JSONResponse).Body.Name != "Renamed" {
		t.Errorf("read = %+v, %v", read, err)
	}
	f.rt.public = json.RawMessage(`[`)
	if _, err := f.s.StackScheduledRunUpdate(f.ctx, api.StackScheduledRunUpdateRequestObject{
		StackId: "web", ScheduledRunId: run.Id,
		Body: &api.ScheduledRunInput{CronSchedule: &cron, RuntimeConfig: cfg},
	}); err == nil {
		t.Error("a configuration that does not decode was answered")
	}
	f.rt.public = nil
	gone, err := f.s.StackScheduledRunDelete(f.ctx, api.StackScheduledRunDeleteRequestObject{
		StackId: "web", ScheduledRunId: run.Id,
	})
	if err != nil || gone.(api.StackScheduledRunDelete200JSONResponse).Body.Id != run.Id {
		t.Errorf("delete = %+v, %v", gone, err)
	}
	_, err = f.s.StackScheduledRun(f.ctx, api.StackScheduledRunRequestObject{
		StackId: "web", Params: api.StackScheduledRunParams{Id: run.Id},
	})
	if code, _ := status(err); code != http.StatusNotFound {
		t.Errorf("a deleted run answers %d", code)
	}
	_, err = f.s.StackScheduledRunCreate(f.ctx, api.StackScheduledRunCreateRequestObject{
		StackId: "web", Body: &api.ScheduledRunInput{Name: "x"},
	})
	if code, body := status(err); code != http.StatusUnprocessableEntity || !strings.Contains(body, "/cronSchedule") {
		t.Errorf("neither cron nor timestamp: %d %s", code, body)
	}
	if _, err := f.s.StackScheduledRun(t.Context(), api.StackScheduledRunRequestObject{StackId: "web"}); err == nil {
		t.Error("a request without a principal was answered")
	}
}

// TestUnitTasksAndDeletes serves a scheduled task's and a scheduled
// delete's create, read, replace, patch and delete, each answering its
// stack's slug.
func TestUnitTasksAndDeletes(t *testing.T) {
	f := newFixture(t)
	cron := []string{"*/5 * * * *"}
	zone := "Europe/London"
	created, err := f.s.StackScheduledTaskCreate(f.ctx, api.StackScheduledTaskCreateRequestObject{
		StackId: "web", Body: &api.ScheduledTaskInput{Command: "make", CronSchedule: &cron, Timezone: &zone},
	})
	if err != nil {
		t.Fatal(err)
	}
	task := created.(api.StackScheduledTaskCreate201JSONResponse).Body
	if task.Stack != "web" || task.Command != "make" || *task.Timezone != zone {
		t.Errorf("task %+v", task)
	}
	if res, err := f.s.StackScheduledTask(f.ctx, api.StackScheduledTaskRequestObject{
		StackId: "web", Params: api.StackScheduledTaskParams{Id: task.Id},
	}); err != nil || res.(api.StackScheduledTask200JSONResponse).Body.Id != task.Id {
		t.Errorf("read = %v", err)
	}
	if res, err := f.s.StackScheduledTaskUpdate(f.ctx, api.StackScheduledTaskUpdateRequestObject{
		StackId: "web", ScheduledTaskId: task.Id, Body: &api.ScheduledTaskInput{Command: "ls", TimestampSchedule: new(int32(9))},
	}); err != nil || res.(api.StackScheduledTaskUpdate200JSONResponse).Body.Command != "ls" {
		t.Errorf("update = %v", err)
	}
	if res, err := f.s.StackScheduledTaskPatch(f.ctx, api.StackScheduledTaskPatchRequestObject{
		StackId: "web", ScheduledTaskId: task.Id, Body: &api.MergePatch{"command": "pwd"},
	}); err != nil || *res.(api.StackScheduledTaskPatch200JSONResponse).Headers.ETag != `"3"` {
		t.Errorf("patch = %v", err)
	}
	if _, err := f.s.StackScheduledTaskPatch(f.ctx, api.StackScheduledTaskPatchRequestObject{
		StackId: "web", ScheduledTaskId: "nope", Body: &api.MergePatch{},
	}); err == nil {
		t.Error("a patch of a missing task")
	}
	if res, err := f.s.StackScheduledTaskDelete(f.ctx, api.StackScheduledTaskDeleteRequestObject{
		StackId: "web", ScheduledTaskId: task.Id,
	}); err != nil || res.(api.StackScheduledTaskDelete200JSONResponse).Body.Command != "pwd" {
		t.Errorf("delete = %v", err)
	}

	created2, err := f.s.StackScheduledDeleteCreate(f.ctx, api.StackScheduledDeleteCreateRequestObject{
		StackId: "web", Body: &api.ScheduledDeleteInput{TimestampSchedule: new(int32(100))},
	})
	if err != nil {
		t.Fatal(err)
	}
	del := created2.(api.StackScheduledDeleteCreate201JSONResponse).Body
	if del.ShouldDeleteResources || *del.NextSchedule != 100 || del.CronSchedule != nil || del.Stack != "web" {
		t.Errorf("delete %+v", del)
	}
	_, err = f.s.StackScheduledDeleteCreate(f.ctx, api.StackScheduledDeleteCreateRequestObject{
		StackId: "web", Body: &api.ScheduledDeleteInput{TimestampSchedule: new(int32(100)), Timezone: new("UTC")},
	})
	if code, body := status(err); code != http.StatusUnprocessableEntity || !strings.Contains(body, "/timezone") {
		t.Errorf("a deprecated timezone: %d %s", code, body)
	}
	if res, err := f.s.StackScheduledDelete(f.ctx, api.StackScheduledDeleteRequestObject{
		StackId: "web", Params: api.StackScheduledDeleteParams{Id: del.Id},
	}); err != nil || res.(api.StackScheduledDelete200JSONResponse).Body.Id != del.Id {
		t.Errorf("read = %v", err)
	}
	if res, err := f.s.StackScheduledDeleteUpdate(f.ctx, api.StackScheduledDeleteUpdateRequestObject{
		StackId: "web", ScheduledDeleteId: del.Id,
		Body: &api.ScheduledDeleteInput{TimestampSchedule: new(int32(200)), ShouldDeleteResources: true},
	}); err != nil || !res.(api.StackScheduledDeleteUpdate200JSONResponse).Body.ShouldDeleteResources {
		t.Errorf("update = %v", err)
	}
	if res, err := f.s.StackScheduledDeletePatch(f.ctx, api.StackScheduledDeletePatchRequestObject{
		StackId: "web", ScheduledDeleteId: del.Id, Body: &api.MergePatch{"shouldDeleteResources": nil},
	}); err != nil || res.(api.StackScheduledDeletePatch200JSONResponse).Body.ShouldDeleteResources {
		t.Errorf("patch = %v", err)
	}
	if res, err := f.s.StackScheduledDeleteDelete(f.ctx, api.StackScheduledDeleteDeleteRequestObject{
		StackId: "web", ScheduledDeleteId: del.Id,
	}); err != nil || res.(api.StackScheduledDeleteDelete200JSONResponse).Body.Id != del.Id {
		t.Errorf("delete = %v", err)
	}
	_, err = f.s.StackScheduledDelete(f.ctx, api.StackScheduledDeleteRequestObject{
		StackId: "gone", Params: api.StackScheduledDeleteParams{Id: del.Id},
	})
	if code, body := status(err); code != http.StatusNotFound || !strings.Contains(body, "stack") {
		t.Errorf("a missing stack: %d %s", code, body)
	}
}
