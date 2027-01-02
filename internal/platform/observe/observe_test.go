package observe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func serve(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, target, nil))
	return rec
}

// wantProblem checks that rec is a problem detail with status and a detail
// containing detail.
func wantProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, detail string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != problem.ContentType {
		t.Errorf("Content-Type %q, want %q", ct, problem.ContentType)
	}
	var p problem.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("body is not a problem: %v: %s", err, rec.Body)
	}
	if want := problem.InstancePrefix + rec.Header().
		Get(problem.RequestIDHeader); p.Instance != want {
		t.Errorf("instance %q, want %q", p.Instance, want)
	}
	if p.Status != status || !registered(p) ||
		!strings.Contains(p.Detail, detail) {
		t.Errorf(
			"problem %+v, want a registered type of status %d and a detail containing %q",
			p,
			status,
			detail,
		)
	}
}

func TestUnitProbes(t *testing.T) {
	admin := Probes(discard(), NewHealth(time.Now))
	rec := serve(t, admin, http.MethodGet, "/livez")
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Errorf("/livez: %d %q", rec.Code, rec.Body)
	}
	wantProblem(
		t,
		serve(t, admin, http.MethodGet, "/api/v1/stacks"),
		http.StatusNotFound,
		"/api/v1/stacks",
	)
	wantProblem(t, serve(t, admin, http.MethodPost, "/livez"), http.StatusMethodNotAllowed, "POST")
}

// registered reports whether p, but for the instance wantProblem checks,
// is exactly what its register type builds, so an untyped problem, or one
// whose title strays from the register, fails.
func registered(p problem.Problem) bool {
	return slices.ContainsFunc(
		problem.Types(),
		func(t problem.Type) bool {
			want := t.New(p.Detail)
			want.Instance = p.Instance
			return reflect.DeepEqual(want, p)
		},
	)
}

// TestUnitRefreshedChecks holds which results the gauge, the heartbeat and
// /readyz show of checks that pass, fail and degrade.
func TestUnitRefreshedChecks(t *testing.T) {
	errDown := errors.New("down")
	now := time.Now()
	h := NewHealth(func() time.Time { return now })
	var store, ready, started error
	h.Startup("objectstore", func(context.Context) error { return started })
	h.Degrading("objectstore", func(context.Context) error { return store })
	h.Ready("postgres", func(context.Context) error { return ready })
	reader := sdkmetric.NewManualReader()
	if err := h.Measure(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")); err != nil {
		t.Fatal(err)
	}
	want := func(step string, code int, body, results string) {
		t.Helper()
		now = now.Add(time.Minute)
		if got := fmt.Sprint(h.Refresh(t.Context())); got != results {
			t.Errorf("%s: results %s, want %s", step, got, results)
		}
		rec := serve(t, Probes(discard(), h), http.MethodGet, "/readyz?verbose")
		if rec.Code != code || strings.TrimSpace(rec.Body.String()) != body {
			t.Errorf("%s: /readyz %d %s", step, rec.Code, rec.Body)
		}
	}
	started, store = errDown, errDown
	want("not started", http.StatusOK, `{"status":"ok","checks":{"postgres":{"status":"ok"}}}`,
		"[{objectstore fail down} {postgres ok }]")
	started, store = nil, nil
	want("started", http.StatusOK, `{"status":"ok","checks":{"postgres":{"status":"ok"}}}`,
		"[{objectstore ok } {postgres ok }]")
	started, store = errDown, errDown
	want("degraded", http.StatusOK,
		`{"status":"ok","checks":{"objectstore":{"status":"degraded","error":"down"},"postgres":{"status":"ok"}}}`,
		"[{objectstore degraded down} {postgres ok }]")
	store, ready = nil, errDown
	want("not ready", http.StatusServiceUnavailable, `{"status":"fail","checks":{"postgres":{"status":"fail","error":"down"}}}`,
		"[{objectstore ok } {postgres fail down}]")

	var read metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &read); err != nil {
		t.Fatal(err)
	}
	points := read.ScopeMetrics[0].Metrics[0].Data.(metricdata.Gauge[int64]).DataPoints
	values := map[string]int64{}
	for _, p := range points {
		check, _ := p.Attributes.Value("check")
		values[check.AsString()] = p.Value
	}
	if fmt.Sprint(values) != "map[objectstore:1 postgres:0]" {
		t.Errorf("the gauge reads %v", values)
	}
}
