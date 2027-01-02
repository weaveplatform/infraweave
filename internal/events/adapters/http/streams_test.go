package eventshttp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	eventshttp "github.com/weaveplatform/infraweave/internal/events/adapters/http"
	"github.com/weaveplatform/infraweave/internal/events/core/streaming"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// source is an account with one event, a run whose log is one state, and one
// stack.
type source struct {
	mu      sync.Mutex
	event   outbox.Placed
	stack   stacksapi.Stack
	matched []outbox.Match
	asked   []string
	down    error
	access  error
}

func (s *source) Head(context.Context, kernel.ULID) (outbox.Place, error) {
	return outbox.Place{}, s.down
}

func (s *source) Locate(context.Context, kernel.ULID, kernel.ULID) (outbox.Place, bool, error) {
	return outbox.Place{}, true, s.down
}

func (s *source) After(_ context.Context, _ kernel.ULID, after outbox.Place, matches []outbox.Match, _ int) ([]outbox.Placed, outbox.Place, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.matched = matches
	if after.Position > 0 {
		return nil, after, s.down
	}
	return []outbox.Placed{s.event}, outbox.Place{ID: s.event.ID, Position: 1}, nil
}

func (s *source) Follow(_ context.Context, _ kernel.AccountID, run, token string, sanitize bool) (runsapi.LogStep, error) {
	s.asked = append(s.asked, run, token, map[bool]string{true: "sanitized"}[sanitize])
	if token != "" {
		return runsapi.LogStep{Ended: true}, nil
	}
	return runsapi.LogStep{Token: "t1", Entered: &runsapi.LogState{State: "QUEUED", Version: 1, At: time.Unix(5, 0)}}, s.down
}

func (*source) Authorize(context.Context, kernel.Principal, accessapi.Action, kernel.ULID) (bool, error) {
	return true, nil
}

func (s *source) recheck(ctx context.Context) (kernel.Principal, time.Time, error) {
	p, _ := kernel.PrincipalFrom(ctx)
	return p, time.Time{}, s.access
}

func (s *source) BySlug(_ context.Context, _ kernel.AccountID, slug string) (stacksapi.Stack, error) {
	if slug != "infra" {
		return stacksapi.Stack{}, stacksapi.ErrNotFound
	}
	return s.stack, s.down
}

func (*source) Opened(context.Context, string)        {}
func (*source) Ended(context.Context, string, string) {}

func newSource() *source {
	s := &source{event: outbox.Placed{
		Event: outbox.Event{ID: kernel.NewULID(), Kind: "run_updated", Space: kernel.NewULID().String(), Document: json.RawMessage(`{"state":"READY"}`)}, Position: 1,
	}}
	s.stack.ID = kernel.NewULID()
	return s
}

func (s *source) serve(limit int, log *slog.Logger) (eventshttp.Server, *streaming.Service) {
	streams := streaming.New(streaming.Deps{
		Events: s, Logs: s, Authz: s, Recheck: s.recheck, Metrics: s, Settings: streaming.Settings{PerIdentity: limit, PerReplica: limit, Buffer: 1 << 10, Retention: time.Hour},
	})
	return eventshttp.New(eventshttp.Deps{Streams: streams, Stacks: s, Log: log}), streams
}

// routes serves the stream operations to p as the API's listener does.
func routes(s eventshttp.Server, p kernel.Principal) nethttp.Handler {
	type visitor = func(nethttp.ResponseWriter) error
	serve := func(call func(*nethttp.Request, *string) (visitor, error)) nethttp.HandlerFunc {
		return func(w nethttp.ResponseWriter, r *nethttp.Request) {
			var last *string
			if v := r.Header.Get("Last-Event-ID"); v != "" {
				last = &v
			}
			visit, err := call(r.WithContext(kernel.WithPrincipal(r.Context(), p)), last)
			if err == nil {
				err = visit(w)
			}
			if err != nil {
				problem.ResponseError(w, r, err)
			}
		}
	}
	r := chi.NewRouter()
	r.Get("/logs/{id}", serve(func(r *nethttp.Request, last *string) (visitor, error) {
		sanitize := r.URL.Query().Has("sanitize")
		res, err := s.RunLogsStream(
			r.Context(),
			api.RunLogsStreamRequestObject{RunId: chi.URLParam(r, "id"), Params: api.RunLogsStreamParams{LastEventID: last, Sanitize: &sanitize}},
		)
		if err != nil {
			return nil, err
		}
		return res.VisitRunLogsStreamResponse, nil
	}))
	r.Get("/runs/{id}", serve(func(r *nethttp.Request, last *string) (visitor, error) {
		res, err := s.RunStream(r.Context(), api.RunStreamRequestObject{RunId: chi.URLParam(r, "id"), Params: api.RunStreamParams{LastEventID: last}})
		if err != nil {
			return nil, err
		}
		return res.VisitRunStreamResponse, nil
	}))
	r.Get("/stacks/{id}", serve(func(r *nethttp.Request, last *string) (visitor, error) {
		res, err := s.StackRunsStream(r.Context(), api.StackRunsStreamRequestObject{StackId: chi.URLParam(r, "id"), Params: api.StackRunsStreamParams{LastEventID: last}})
		if err != nil {
			return nil, err
		}
		return res.VisitStackRunsStreamResponse, nil
	}))
	r.Get("/pools/{id}", serve(func(r *nethttp.Request, last *string) (visitor, error) {
		res, err := s.WorkerPoolStream(r.Context(), api.WorkerPoolStreamRequestObject{WorkerPoolId: chi.URLParam(r, "id"), Params: api.WorkerPoolStreamParams{LastEventID: last}})
		if err != nil {
			return nil, err
		}
		return res.VisitWorkerPoolStreamResponse, nil
	}))
	r.Get("/public", serve(func(r *nethttp.Request, last *string) (visitor, error) {
		res, err := s.PublicWorkerPoolStream(r.Context(), api.PublicWorkerPoolStreamRequestObject{Params: api.PublicWorkerPoolStreamParams{LastEventID: last}})
		if err != nil {
			return nil, err
		}
		return res.VisitPublicWorkerPoolStreamResponse, nil
	}))
	return r
}

func get(t *testing.T, base, path, last string) *nethttp.Response {
	t.Helper()
	req, err := nethttp.NewRequestWithContext(t.Context(), nethttp.MethodGet, base+path, nethttp.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	if last != "" {
		req.Header.Set("Last-Event-ID", last)
	}
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// TestUnitStreamFormat checks each stream's answer as a client reads it, past
// the server's own write limit.
func TestUnitStreamFormat(t *testing.T) {
	s, run := newSource(), kernel.NewULID().String()
	server, streams := s.serve(1, nil)
	listener := httptest.NewUnstartedServer(routes(server, kernel.Principal{Kind: kernel.PrincipalUser, AccountID: account}))
	listener.Config.WriteTimeout = 50 * time.Millisecond
	listener.Start()
	defer listener.Close()

	resp := get(t, listener.URL, "/logs/"+run+"?sanitize", "") //nolint:bodyclose // get closes it
	body, err := io.ReadAll(resp.Body)
	want := "retry: 3000\n\nid: t1\nevent: state\ndata: {\"state\":\"QUEUED\",\"stateVersion\":1,\"timestamp\":5}\n\nevent: end\ndata: {\"reason\":\"finished\"}\n\n"
	if err != nil || string(body) != want {
		t.Errorf("the log is %q, %v, want %q", body, err, want)
	}
	for name, value := range map[string]string{"Content-Type": "text/event-stream", "Cache-Control": "no-store", "X-Accel-Buffering": "no"} {
		if got := resp.Header.Get(name); got != value {
			t.Errorf("%s is %q, want %q", name, got, value)
		}
	}
	if strings.Join(s.asked, " ") != run+"  sanitized "+run+" t1 sanitized" {
		t.Errorf("read the log as %q", s.asked)
	}

	last := kernel.NewULID().String()
	sent := "retry: 3000\n\nid: " + s.event.ID.String() + "\nevent: run_updated\ndata: {\"state\":\"READY\"}\n\n"
	for path, subject := range map[string]string{
		"/runs/" + run: run, "/stacks/infra": s.stack.ID.String(), "/pools/" + run: run, "/public": `"public":true`,
	} {
		resp := get(t, listener.URL, path, last)
		got := make([]byte, len(sent))
		if _, err := io.ReadFull(resp.Body, got); err != nil || string(got) != sent {
			t.Errorf("%s sent %q, %v, want %q", path, got, err, sent)
		}
		if s.mu.Lock(); !strings.Contains(string(s.matched[0].Document), subject) {
			t.Errorf("%s follows %s", path, s.matched[0].Document)
		}
		s.mu.Unlock()
		refused := get(t, listener.URL, "/public", "") //nolint:bodyclose // get closes it
		if refused.StatusCode != nethttp.StatusTooManyRequests || refused.Header.Get("Retry-After") != "15" {
			t.Errorf("a second stream answered %d after %s", refused.StatusCode, refused.Header.Get("Retry-After"))
		}
		_ = resp.Body.Close()
		for freed := false; !freed; {
			probe := get(t, listener.URL, "/logs/"+run, "t1")
			freed = probe.StatusCode == nethttp.StatusOK
			_, _ = io.Copy(io.Discard, probe.Body)
			_ = probe.Body.Close()
		}
	}
	streams.Stop()
}

// TestUnitStreamRefusals checks who may open a stream, and of what.
func TestUnitStreamRefusals(t *testing.T) {
	run := kernel.NewULID().String()
	paths := []string{"/logs/" + run, "/runs/" + run, "/stacks/infra", "/pools/" + run, "/public"}
	status := func(h nethttp.Handler, path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), nethttp.MethodGet, path, nethttp.NoBody))
		return rec.Code
	}
	s := newSource()
	server, _ := s.serve(9, nil)
	for _, path := range paths {
		if got := status(routes(server, kernel.Principal{Kind: kernel.PrincipalRun, AccountID: account}), path); got != nethttp.StatusForbidden {
			t.Errorf("a run's own token at %s: %d", path, got)
		}
	}
	user := routes(server, kernel.Principal{Kind: kernel.PrincipalUser, AccountID: account})
	for _, path := range []string{"/logs/x", "/runs/x", "/stacks/x", "/pools/x"} {
		if got := status(user, path); got != nethttp.StatusNotFound {
			t.Errorf("%s: %d", path, got)
		}
	}
	s.down = errDown
	for _, path := range paths {
		if got := status(user, path); got != nethttp.StatusInternalServerError {
			t.Errorf("%s without the database: %d", path, got)
		}
	}
	if _, err := server.StackRunsStream(t.Context(), api.StackRunsStreamRequestObject{}); statusOf(err) != nethttp.StatusUnauthorized {
		t.Errorf("without a principal: %v", err)
	}
}

// TestUnitStreamFailureIsLogged checks that what stops an open stream is
// logged, since its client only sees the connection close.
func TestUnitStreamFailureIsLogged(t *testing.T) {
	s, log := newSource(), &bytes.Buffer{}
	server, _ := s.serve(9, slog.New(slog.NewTextHandler(log, nil)))
	s.access = errDown
	rec := httptest.NewRecorder()
	routes(server, kernel.Principal{Kind: kernel.PrincipalUser, AccountID: account}).
		ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), nethttp.MethodGet, "/public", nethttp.NoBody))
	if rec.Code != nethttp.StatusOK || strings.Contains(rec.Body.String(), "event:") || !strings.Contains(log.String(), errDown.Error()) {
		t.Errorf("answered %d %q and logged %q", rec.Code, rec.Body, log)
	}
}

// cut fails its nth write, as a connection the client closed does.
type cut struct {
	*httptest.ResponseRecorder
	writes int
}

func (c *cut) Write(b []byte) (int, error) {
	if c.writes--; c.writes < 0 {
		return 0, errors.New("the client is gone")
	}
	return c.ResponseRecorder.Write(b) //nolint:wrapcheck // never fails
}

// TestUnitStreamEndsWithItsConnection checks that a failed write ends the
// stream.
func TestUnitStreamEndsWithItsConnection(t *testing.T) {
	for writes := range 2 {
		server, streams := newSource().serve(9, nil)
		routes(server, kernel.Principal{Kind: kernel.PrincipalUser, AccountID: account}).
			ServeHTTP(&cut{httptest.NewRecorder(), writes}, httptest.NewRequestWithContext(t.Context(), nethttp.MethodGet, "/public", nethttp.NoBody))
		streams.Stop()
	}
}
