package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	statehttp "github.com/weaveplatform/infraweave/internal/state/adapters/http"
	"github.com/weaveplatform/infraweave/internal/state/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/state/adapters/urls"
)

// TestUnitDomain checks that the domain constructs its core and backend,
// declares its stream and held columns, its stack guard, its purge job,
// its versions, its reader of rolled-back stacks, its API partial and its
// workspace resolver, subscribes
// its lock release once, and that its routes need a run on a domain and
// answer 501 on none.
func TestUnitDomain(t *testing.T) {
	d := New(Deps{})
	if d == nil || d.workspaces == nil || d.backend == nil || d.Versions() == nil ||
		d.SpaceOf() == nil || d.StateRollbacks() == nil {
		t.Fatal("the domain has no core, backend, versions, rollbacks or resolver")
	}
	if partial := d.API(); reflect.ValueOf(partial.urls).IsZero() ||
		reflect.ValueOf(partial.workspaces).IsZero() {
		t.Errorf("the domain's partial lacks the signed URLs' or the workspaces': %+v", partial)
	}
	if !reflect.ValueOf((*Domain)(nil).API()).IsZero() {
		t.Error("a nil domain's API is not the zero partial")
	}
	if Stream().Name != postgres.StreamName || !reflect.DeepEqual(Held(), postgres.Held()) {
		t.Errorf("stream %q, held %v", Stream().Name, Held())
	}
	if jobs := d.Jobs(); len(jobs) != 1 || jobs[0].Kind.Name != "state.purge" ||
		jobs[0].Handler == nil || d.StackGuard() == nil || d.ManagedState() == nil {
		t.Errorf("Jobs = %+v, guard %v, managed state %v", jobs, d.StackGuard(), d.ManagedState())
	}
	events := outbox.New(nil, nil, outbox.NewKinds())
	if err := d.Subscribe(events); err != nil {
		t.Fatal(err)
	}
	if err := d.Subscribe(events); !errors.Is(err, outbox.ErrConsumer) {
		t.Errorf("a second subscription = %v, want ErrConsumer", err)
	}
	for _, tc := range []struct {
		d              *Domain
		status, signed int
	}{
		{d, http.StatusUnauthorized, http.StatusForbidden},
		{nil, http.StatusNotImplemented, http.StatusNotImplemented},
	} {
		r := chi.NewRouter()
		tc.d.Routes(r)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet,
			"/state/v1/stacks/one", nil))
		if rec.Code != tc.status {
			t.Errorf("a domain %v answered %d, want %d", tc.d != nil, rec.Code, tc.status)
		}
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet,
			"/state/v1/download/bad", nil))
		if rec.Code != tc.signed {
			t.Errorf("a domain %v answered a download %d, want %d", tc.d != nil, rec.Code,
				tc.signed)
		}
	}
}

// TestUnitStateAPI checks that the partial forwards every operation of
// the API's strict server that either adapter serves, so none is left at
// its 501 stub, and that each forwarded operation reaches its adapter: on
// a caller with no principal, each answers 401.
func TestUnitStateAPI(t *testing.T) {
	strict := reflect.TypeFor[api.StrictServerInterface]()
	partial := reflect.TypeFor[StateAPI]()
	forwarded := 0
	for _, adapter := range []reflect.Type{reflect.TypeFor[urls.Server](), reflect.TypeFor[statehttp.Server]()} {
		for m := range adapter.Methods() {
			if _, ok := strict.MethodByName(m.Name); !ok {
				continue
			}
			forwarded++
			if _, ok := partial.MethodByName(m.Name); !ok {
				t.Errorf("StateAPI does not forward %s", m.Name)
			}
		}
	}
	if forwarded != partial.NumMethod() {
		t.Errorf("StateAPI has %d methods, the adapters serve %d operations",
			partial.NumMethod(), forwarded)
	}
	d := New(Deps{})
	s := reflect.ValueOf(d.API())
	for i := range partial.NumMethod() {
		m := partial.Method(i)
		req := reflect.New(m.Type.In(2)).Elem()
		if body := req.FieldByName("Body"); body.IsValid() && body.Kind() == reflect.Pointer {
			body.Set(reflect.New(body.Type().Elem()))
		}
		out := s.Method(i).Call([]reflect.Value{reflect.ValueOf(t.Context()), req})
		p, ok := errors.AsType[*problem.Error](errOf(out[1]))
		if !ok || p.Problem.Status != http.StatusUnauthorized {
			t.Errorf("%s without a principal = %v, %v", m.Name, out[0], out[1])
		}
	}
}

// errOf is the error v holds, nil when it holds none.
func errOf(v reflect.Value) error {
	if v.IsNil() {
		return nil
	}
	return v.Interface().(error) //nolint:forcetypeassert // the method answers an error
}

// TestUnitSettings checks that a state version is bounded at 512 MiB and
// kept 2160 hours once it is no longer current by default, that a bound
// that is not positive and a negative retention are refused, and that a
// retention of 0, which keeps every version, is not.
func TestUnitSettings(t *testing.T) {
	if d := DefaultSettings(); d.MaxSize != 512<<20 || d.NoncurrentRetention != 2160*time.Hour ||
		d.Validate() != nil {
		t.Errorf("defaults %+v: %v", d, d.Validate())
	}
	for _, size := range []int64{0, -1} {
		if err := (Settings{MaxSize: size}).Validate(); !errors.Is(err, ErrConfig) ||
			!strings.Contains(err.Error(), "state.max_size") {
			t.Errorf("max_size %d: %v", size, err)
		}
	}
	if err := (Settings{MaxSize: 1, NoncurrentRetention: -time.Second}).Validate(); !errors.Is(err,
		ErrConfig) || !strings.Contains(err.Error(), "state.noncurrent_retention") {
		t.Errorf("a negative retention: %v", err)
	}
	if err := (Settings{MaxSize: 1}).Validate(); err != nil {
		t.Errorf("a retention of 0: %v", err)
	}
}

// TestUnitCron checks that the domain's periodic task is state.retention,
// daily on the maintenance queue under Ignore, so a slow pass never
// overlaps the next, and that a pass under a retention of 0 deletes
// nothing and succeeds.
func TestUnitCron(t *testing.T) {
	tasks := New(Deps{}).Cron(slog.New(slog.DiscardHandler))
	if len(tasks) != 1 {
		t.Fatalf("Cron = %+v, want state.retention alone", tasks)
	}
	k := tasks[0].Kind
	if k.Name != "state.retention" || k.Queue != queue.Maintenance || k.Policy != queue.Ignore ||
		tasks[0].Every != 24*time.Hour || Retention.Name != k.Name {
		t.Errorf("the task is %+v every %s", k, tasks[0].Every)
	}
	if err := tasks[0].Handler(t.Context(), queue.Job{}); err != nil {
		t.Errorf("a pass that keeps every version = %v", err)
	}
}

// TestUnitRunUpdated checks that a run_updated reaches the lock release
// with its account, run and state, and that a document that does not
// decode fails its job for good.
func TestUnitRunUpdated(t *testing.T) {
	type ended struct {
		acct  kernel.AccountID
		run   kernel.ULID
		state kernel.RunState
	}
	var got []ended
	h := runUpdated(func(_ context.Context, acct kernel.AccountID, run kernel.ULID, st kernel.RunState) error {
		got = append(got, ended{acct, run, st})
		return nil
	})
	acct, run := kernel.NewULID(), kernel.NewULID()
	doc, err := json.Marshal(runsapi.Updated{
		State: kernel.RunStateFailed, Run: runsapi.UpdatedRun{ID: run},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h(t.Context(), outbox.Event{Account: acct, Document: doc}, queue.Job{}); err != nil ||
		!reflect.DeepEqual(
			got,
			[]ended{{kernel.AccountID{ULID: acct}, run, kernel.RunStateFailed}},
		) {
		t.Errorf("a run_updated = %v, ended %+v", err, got)
	}
	err = h(
		t.Context(),
		outbox.Event{Kind: runsapi.UpdatedKind, Document: []byte("{")},
		queue.Job{},
	)
	if fmt.Sprintf("%T", err) != fmt.Sprintf("%T", queue.Permanent(err)) || len(got) != 1 {
		t.Errorf("a document that does not decode = %T %v", err, err)
	}
}
