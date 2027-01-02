package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

func ptr[T any](v T) *T { return &v }

// pointers are the pointers an error answers, each with its reason.
func pointers(t *testing.T, err error) []string {
	t.Helper()
	inv, ok := errors.AsType[*kernel.Invalid](err)
	if !ok {
		t.Fatalf("got %v, want a *kernel.Invalid", err)
	}
	out := make([]string, 0, len(inv.Errors))
	for _, e := range inv.Errors {
		out = append(out, e.Pointer+" "+e.Reason)
	}
	return out
}

// TestUnitTimingGolden checks each zone's next fire time across its
// daylight-saving changes: London's skipped 01:30 fires once at the end
// of the gap, New York's 09:00 moves with the clocks, and Lord Howe's
// half-hour change fires a repeated 01:45 at its first occurrence.
func TestUnitTimingGolden(t *testing.T) {
	for _, tc := range []struct {
		name, zone, cron, now, want string
	}{
		{"London spring gap", "Europe/London", "30 1 * * *", "2026-03-29T00:00:00Z", "2026-03-29T01:00:00Z"},
		{"London summer", "Europe/London", "30 1 * * *", "2026-03-30T00:00:00Z", "2026-03-30T00:30:00Z"},
		{"New York autumn", "America/New_York", "0 9 * * *", "2026-10-31T14:00:00Z", "2026-11-01T14:00:00Z"},
		{"New York summer", "America/New_York", "0 9 * * *", "2026-10-30T14:00:00Z", "2026-10-31T13:00:00Z"},
		{"Lord Howe repeated", "Australia/Lord_Howe", "45 1 * * *", "2026-04-04T12:00:00Z", "2026-04-04T14:45:00Z"},
		{"Lord Howe after", "Australia/Lord_Howe", "45 1 * * *", "2026-04-04T15:00:00Z", "2026-04-05T15:15:00Z"},
		{"absent zone is UTC", "", "0 0 * * 1,3", "2026-12-01T10:00:00Z", "2026-12-02T00:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, _ := time.Parse(time.RFC3339, tc.now)
			in := Input{Cron: []string{tc.cron}}
			if tc.zone != "" {
				in.Timezone = &tc.zone
			}
			got, err := timing(Run, in, now)
			if err != nil {
				t.Fatal(err)
			}
			if s := got.NextFire.UTC().Format(time.RFC3339); s != tc.want {
				t.Errorf("next = %s, want %s", s, tc.want)
			}
			if want := tc.zone; want == "" && got.Timezone != UTC || want != "" && got.Timezone != want {
				t.Errorf("timezone %q", got.Timezone)
			}
		})
	}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	got, err := timing(Run, Input{Cron: []string{"0 12 * * *", "0 6 * * *"}}, now)
	if err != nil || !got.NextFire.Equal(now.Add(6*time.Hour)) {
		t.Errorf("several expressions: %v, %v", got.NextFire, err)
	}
	past := int64(1_000_000_000)
	got, err = timing(Task, Input{Timestamp: &past}, now)
	if err != nil || got.NextFire.Unix() != past || got.Timestamp.Unix() != past || got.Cron != nil {
		t.Errorf("a past timestamp: %+v, %v", got, err)
	}
	got, err = timing(Delete, Input{Timestamp: &past}, now)
	if err != nil || got.NextFire.Unix() != past {
		t.Errorf("a delete: %+v, %v", got, err)
	}
}

// TestUnitTimingRefusals checks that each refused timing answers the
// field it names, with its reason.
func TestUnitTimingRefusals(t *testing.T) {
	at := int64(2_000_000_000)
	for _, tc := range []struct {
		name string
		kind Kind
		in   Input
		want []string
	}{
		{"both", Run, Input{Cron: []string{"* * * * *"}, Timestamp: &at}, []string{"/timestampSchedule rule"}},
		{"neither", Task, Input{}, []string{"/cronSchedule required"}},
		{"empty list", Run, Input{Cron: []string{}}, []string{"/cronSchedule required"}},
		{"zone beside a timestamp", Run, Input{Timestamp: &at, Timezone: ptr("UTC")}, []string{"/timezone rule"}},
		{"macro", Run, Input{Cron: []string{"0 0 * * *", "@daily"}}, []string{"/cronSchedule/1 format"}},
		{"name", Run, Input{Cron: []string{"0 0 * * MON"}}, []string{"/cronSchedule/0 format"}},
		{"impossible day", Task, Input{Cron: []string{"0 0 30 2 *"}}, []string{"/cronSchedule/0 format"}},
		{"abbreviation", Run, Input{Cron: []string{"0 0 * * *"}, Timezone: ptr("PST")}, []string{"/timezone format"}},
		{"offset", Run, Input{Cron: []string{"0 0 * * *"}, Timezone: ptr("+01:00")}, []string{"/timezone format"}},
		{"host zone", Run, Input{Cron: []string{"0 0 * * *"}, Timezone: ptr("Local")}, []string{"/timezone format"}},
		{"empty zone", Run, Input{Cron: []string{"0 0 * * *"}, Timezone: ptr("")}, []string{"/timezone format"}},
		{"delete cron", Delete, Input{Cron: []string{}, Timestamp: &at}, []string{"/cronSchedule rule"}},
		{"delete zone", Delete, Input{Timezone: ptr("UTC"), Timestamp: &at}, []string{"/timezone rule"}},
		{"delete no time", Delete, Input{}, []string{"/timestampSchedule required"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := timing(tc.kind, tc.in, time.Now())
			if got := pointers(t, err); !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
	for _, zone := range []string{"CET", "Europe/London", "UTC"} {
		if _, err := timing(Run, Input{Cron: []string{"0 0 * * *"}, Timezone: &zone}, time.Now()); err != nil {
			t.Errorf("%s: %v", zone, err)
		}
	}
	_, err := timing(Run, Input{Cron: []string{"@daily"}}, time.Now())
	if inv, _ := errors.AsType[*kernel.Invalid](err); inv == nil ||
		!strings.HasPrefix(inv.Errors[0].Message, "Not a five-field cron expression: ") ||
		strings.Contains(inv.Errors[0].Message, "invalid cron expression") {
		t.Errorf("the macro's message: %v", err)
	}
}

// world is a service over fakes, with one stack, "web", and its admin.
type world struct {
	svc    *Service
	store  *memory
	st     *stacks
	authz  *authz
	rt     *runtime
	states *states
	ends   *ends
	p      kernel.Principal
	web    stacksapi.Stack
	now    time.Time
}

func newWorld() *world {
	acct := kernel.NewAccountID()
	web := stacksapi.Stack{ID: kernel.NewULID(), Account: acct, Slug: "web", Space: kernel.NewULID()}
	w := &world{
		store: newMemory(), st: &stacks{all: map[string]stacksapi.Stack{"web": web}, vendor: "terraform"},
		authz: &authz{}, rt: &runtime{}, web: web,
		states: &states{state: finished}, ends: &ends{busy: map[kernel.ULID]bool{}},
		p:   kernel.Principal{Kind: kernel.PrincipalUser, AccountID: acct, Login: "alice", Source: "oidc", Identity: "alice"},
		now: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	}
	w.svc = New(Deps{
		Store: w.store, Detections: w.store, DB: db{}, Stacks: w.st, States: w.states, Authz: w.authz,
		Runtime: w.rt, Ends: w.ends, Now: func() time.Time { return w.now },
	})
	return w
}

// TestUnitService checks the service's reads and writes of each kind: a
// write holds the stack and records its audit entry, a read of another
// stack's, kind's or account's schedule is missing, a replace keeps or
// replaces the runtime configuration, and a stale version is refused.
func TestUnitService(t *testing.T) {
	ctx := t.Context()
	w := newWorld()
	run, err := w.svc.Create(ctx, w.p, "10.0.0.1", "web", Run, Input{
		Name: "  Nightly  ", Cron: []string{"0 2 * * *"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Name != "Nightly" || run.Timezone != UTC || run.Version != 1 || run.Stack != w.web.ID ||
		!run.NextFire.Equal(time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC)) || len(w.st.holds) != 1 {
		t.Errorf("created %+v, holds %v", run, w.st.holds)
	}
	if e := w.store.audits[0]; e.Action != "scheduled_run.create" || e.EventType != "CREATE" ||
		e.AffectedResource.Type != "SCHEDULED_RUN" || e.Actor.Username != "oidc::alice" ||
		e.RemoteIP != "10.0.0.1" ||
		string(e.AffectedResource.Metadata) != `{"id":"`+run.ID.String()+`","stackId":"web"}` {
		t.Errorf("audit %+v", e)
	}
	got, err := w.svc.Get(ctx, w.p, "web", Run, run.ID.String())
	if err != nil || got.ID != run.ID {
		t.Errorf("get = %+v, %v", got, err)
	}
	for _, tc := range []struct {
		slug string
		kind Kind
		id   string
		want string
	}{
		{"web", Task, run.ID.String(), "scheduled task"},
		{"web", Run, "nope", "scheduled run"},
		{"web", Run, kernel.NewULID().String(), "scheduled run"},
		{"gone", Run, run.ID.String(), "stack"},
	} {
		_, err := w.svc.Get(ctx, w.p, tc.slug, tc.kind, tc.id)
		if m, ok := errors.AsType[*Missing](err); !ok || m.Kind != tc.want {
			t.Errorf("get %+v = %v", tc, err)
		}
	}
	other := w.p
	other.AccountID = kernel.NewAccountID()
	if _, err := w.svc.Get(ctx, other, "web", Run, run.ID.String()); err == nil {
		t.Error("another account read the schedule")
	}

	// A runtime configuration needs its action.
	cfg := json.RawMessage(`{"environment":[{"key":"A","value":"secret"}]}`)
	_, err = w.svc.Update(ctx, w.p, "", "web", Run, run.ID.String(), kernel.Expect{},
		Input{Cron: []string{"0 3 * * *"}, RuntimeConfig: cfg})
	if d, ok := errors.AsType[*Denied](err); !ok || d.Action != accessapi.ActionRunTriggerWithCustomRuntimeConfig {
		t.Errorf("without the action = %v", err)
	}
	w.authz.held = []accessapi.Action{accessapi.ActionRunTriggerWithCustomRuntimeConfig}
	up, err := w.svc.Update(ctx, w.p, "", "web", Run, run.ID.String(), kernel.ExpectVersions(1),
		Input{Name: "", Cron: []string{"0 3 * * *"}, Timezone: ptr("Europe/London"), RuntimeConfig: cfg})
	if err != nil || up.Version != 2 || up.Name != "" || string(up.RuntimeConfig) != `{"vendor":"terraform"}` ||
		w.store.rows[run.ID].Environment[0].Value != "secret" || !up.CreatedAt.Equal(run.CreatedAt) {
		t.Errorf("update = %+v, %v", up, err)
	}
	if _, err := w.svc.Update(ctx, w.p, "", "web", Run, run.ID.String(), kernel.ExpectVersions(1),
		Input{Cron: []string{"0 3 * * *"}}); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a stale update = %v", err)
	}
	kept, err := w.svc.Update(ctx, w.p, "", "web", Run, run.ID.String(), kernel.Expect{},
		Input{Cron: []string{"0 4 * * *"}, KeepRuntimeConfig: true})
	if err != nil || string(kept.RuntimeConfig) != `{"vendor":"terraform"}` ||
		w.store.rows[run.ID].Environment[0].Value != "secret" || !w.store.kept[len(w.store.kept)-1] {
		t.Errorf("a kept configuration = %+v, %v", kept, err)
	}
	cleared, err := w.svc.Update(ctx, w.p, "", "web", Run, run.ID.String(), kernel.Expect{},
		Input{Cron: []string{"0 4 * * *"}})
	if err != nil || cleared.RuntimeConfig != nil || w.store.rows[run.ID].Environment != nil {
		t.Errorf("a cleared configuration = %+v, %v", cleared, err)
	}
	if _, err := w.svc.Update(ctx, w.p, "", "web", Run, run.ID.String(), kernel.Expect{},
		Input{Cron: []string{"0 4 * * *"}, RuntimeConfig: json.RawMessage(`[`)}); err == nil {
		t.Error("a refused configuration was stored")
	}

	task, err := w.svc.Create(ctx, w.p, "", "web", Task, Input{Command: "make", Timestamp: ptr(int64(1))})
	if err != nil || task.Command != "make" || task.Timezone != "" || task.NextFire.Unix() != 1 {
		t.Errorf("task = %+v, %v", task, err)
	}
	del, err := w.svc.Create(ctx, w.p, "", "web", Delete, Input{Timestamp: ptr(int64(5)), DeleteResources: true})
	if err != nil || !del.DeleteResources {
		t.Errorf("delete = %+v, %v", del, err)
	}

	all, err := w.svc.Schedules(ctx, w.p.AccountID, []kernel.ULID{w.web.ID, kernel.NewULID()})
	if err != nil || len(all) != 1 {
		t.Fatalf("schedules = %v, %v", all, err)
	}
	kinds := make([]string, 0, len(all[w.web.ID]))
	for _, p := range all[w.web.ID] {
		kinds = append(kinds, p.Kind)
	}
	if !slices.Equal(kinds, []string{"run", "task", "delete"}) || *all[w.web.ID][0].Timezone != "UTC" ||
		all[w.web.ID][1].Timezone != nil {
		t.Errorf("projections %v", all[w.web.ID])
	}
	if none, err := w.svc.Schedules(ctx, w.p.AccountID, nil); err != nil || len(none) != 0 {
		t.Errorf("no stacks = %v, %v", none, err)
	}

	gone, err := w.svc.Delete(ctx, w.p, "", "web", Task, task.ID.String(), kernel.ExpectAny())
	if err != nil || gone.ID != task.ID || len(w.store.rows) != 2 {
		t.Errorf("delete = %+v, %v", gone, err)
	}
	if _, err := w.svc.Delete(ctx, w.p, "", "web", Delete, del.ID.String(), kernel.ExpectVersions(9)); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a stale delete = %v", err)
	}
	if _, err := w.svc.Delete(ctx, w.p, "", "web", Task, task.ID.String(), kernel.Expect{}); err == nil {
		t.Error("a deleted schedule was deleted again")
	}
	actions := make([]string, 0, len(w.store.audits))
	for _, e := range w.store.audits {
		actions = append(actions, e.Action)
	}
	if want := []string{
		"scheduled_run.create", "scheduled_run.update", "scheduled_run.update", "scheduled_run.update",
		"scheduled_task.create", "scheduled_delete.create", "scheduled_task.delete",
	}; !slices.Equal(actions, want) {
		t.Errorf("audits %v, want %v", actions, want)
	}

	if lost, err := w.svc.LostOnMove(ctx, stacksapi.StackMove{Stack: w.web}); lost != nil || err != nil {
		t.Errorf("a move loses %v, %v", lost, err)
	}
	if err := w.svc.Deleting(ctx, w.web); err != nil || len(w.store.rows) != 0 {
		t.Errorf("a stack's delete = %v, left %d", err, len(w.store.rows))
	}
}

// TestUnitServiceRefusals checks the input refusals that precede any
// write, and that each dependency's failure fails the write.
func TestUnitServiceRefusals(t *testing.T) {
	ctx := t.Context()
	w := newWorld()
	_, err := w.svc.Create(ctx, w.p, "", "web", Task, Input{Command: " ", Cron: []string{"bad"}})
	if got := pointers(t, err); !slices.Equal(got, []string{"/command required", "/cronSchedule/0 format"}) {
		t.Errorf("task refusals %v", got)
	}
	_, err = w.svc.Create(ctx, w.p, "", "web", Delete, Input{
		Timestamp:     ptr(int64(1)),
		RuntimeConfig: json.RawMessage(`{}`),
	})
	if got := pointers(t, err); !slices.Equal(got, []string{"/runtimeConfig rule"}) {
		t.Errorf("delete refusals %v", got)
	}
	if _, err := w.svc.Update(ctx, w.p, "", "web", Run, "x", kernel.Expect{}, Input{}); err == nil {
		t.Error("an invalid update was accepted")
	}
	in := Input{Cron: []string{"0 0 * * *"}}
	if _, err := w.svc.Create(ctx, w.p, "", "gone", Run, in); err == nil {
		t.Error("a create on a missing stack")
	}
	w.st.holdErr = stacksapi.ErrNotFound
	if _, err := w.svc.Create(ctx, w.p, "", "web", Run, in); !errors.As(err, new(*Missing)) {
		t.Errorf("a stack deleted before its hold = %v", err)
	}
	w.st.holdErr = nil
	w.store.auditOK = false
	if _, err := w.svc.Create(ctx, w.p, "", "web", Run, in); !errors.Is(err, errAudit) {
		t.Errorf("a failed audit = %v", err)
	}
	w.store.auditOK = true
	sc, err := w.svc.Create(ctx, w.p, "", "web", Run, in)
	if err != nil {
		t.Fatal(err)
	}
	w.authz.err = errors.New("down")
	if _, err := w.svc.Create(ctx, w.p, "", "web", Run, Input{
		Cron:          in.Cron,
		RuntimeConfig: json.RawMessage(`{}`),
	}); err == nil {
		t.Error("a failed authorizer admitted a configuration")
	}
	w.authz.err = nil
	w.authz.held = []accessapi.Action{accessapi.ActionRunTriggerWithCustomRuntimeConfig}
	// A stack whose settings are gone between its hold and their read.
	w.svc.stacks = settingsGone{w.st}
	if _, err := w.svc.Create(ctx, w.p, "", "web", Run, Input{
		Cron:          in.Cron,
		RuntimeConfig: json.RawMessage(`{}`),
	}); !errors.Is(err, stacksapi.ErrNotFound) {
		t.Errorf("settings gone = %v", err)
	}
	w.svc.stacks = w.st
	w.store.err = errors.New("store down")
	for name, call := range map[string]func() error{
		"create": func() error { _, err := w.svc.Create(ctx, w.p, "", "web", Run, in); return err },
		"update": func() error {
			_, err := w.svc.Update(ctx, w.p, "", "web", Run, sc.ID.String(), kernel.Expect{}, in)
			return err
		},
		"delete": func() error {
			_, err := w.svc.Delete(ctx, w.p, "", "web", Run, sc.ID.String(), kernel.Expect{})
			return err
		},
		"schedules": func() error {
			_, err := w.svc.Schedules(ctx, w.p.AccountID, []kernel.ULID{w.web.ID})
			return err
		},
	} {
		if err := call(); err == nil {
			t.Errorf("%s with the store down succeeded", name)
		}
	}
	w.store.err = nil
	w.st.err = errors.New("stacks down")
	if _, err := w.svc.Get(ctx, w.p, "web", Run, sc.ID.String()); err == nil || errors.As(err, new(*Missing)) {
		t.Errorf("a read with stacks down = %v", err)
	}
	w.st.err = nil
	w.store.err = nil
	w.store.rows[sc.ID] = Schedule{
		Account: w.p.AccountID, ID: sc.ID, Stack: w.web.ID, Kind: Run,
		RuntimeConfig: json.RawMessage(`{}`),
	}
	w.rt.publicErr = errors.New("bad stored form")
	if _, err := w.svc.Schedules(ctx, w.p.AccountID, []kernel.ULID{w.web.ID}); err == nil {
		t.Error("a stored configuration that does not show was listed")
	}
	w.store.err = errors.New("store down")
	if err := w.svc.Deleting(ctx, w.web); err == nil {
		t.Error("a stack's delete with the store down succeeded")
	}
	if (&Missing{Kind: "stack", ID: "web"}).Error() == "" || (&Denied{Action: "X"}).Error() == "" {
		t.Error("an error says nothing")
	}
}

// settingsGone is stacks whose every stack's settings are gone.
type settingsGone struct{ *stacks }

func (settingsGone) Settings(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Settings, error) {
	return stacksapi.Settings{}, stacksapi.ErrNotFound
}
