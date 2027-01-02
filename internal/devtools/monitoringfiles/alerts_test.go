package monitoringfiles

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/rulefmt"
	"github.com/prometheus/prometheus/promql/promqltest"
)

// TestUnitAlertsFire asks each alert's query about an installation in trouble
// and one that is well, whose series are in Prometheus' notation for tests: a
// sample a minute, from a value by a step. The query is asked after an hour.
func TestUnitAlertsFire(t *testing.T) {
	t.Parallel()
	cases := map[string]struct{ fires, quiet string }{
		"InfraweaveHealthCheckFailing": {
			`infraweave_health_check{instance="a", check="postgres"} 0x60`,
			`infraweave_health_check{instance="a", check="postgres"} 1x60`,
		},
		"InfraweaveRequestErrors": {
			`http_server_request_duration_seconds_count{http_response_status_code="200"} 0+90x60
			 http_server_request_duration_seconds_count{http_response_status_code="503"} 0+10x60`,
			`http_server_request_duration_seconds_count{http_response_status_code="200"} 0+96x60
			 http_server_request_duration_seconds_count{http_response_status_code="500"} 0+4x60
			 http_server_request_duration_seconds_count{http_response_status_code="501"} 0+50x60`,
		},
		"InfraweaveDependencyFailing": {
			`infraweave_dependency_requests_total{dependency="vcs.github", outcome="ok"} 0+4x60
			 infraweave_dependency_requests_total{dependency="vcs.github", outcome="unauthorized"} 0+3x60
			 infraweave_dependency_requests_total{dependency="vcs.github", outcome="unreachable"} 0+3x60`,
			`infraweave_dependency_requests_total{dependency="vcs.github", outcome="ok"} 0+6x60
			 infraweave_dependency_requests_total{dependency="vcs.github", outcome="server_error"} 0+4x60
			 infraweave_dependency_requests_total{dependency="vcs.gitlab", outcome="client_error"} 0+9x60
			 infraweave_dependency_requests_total{dependency="webhook", outcome="unreachable"} 0+9x60`,
		},
		"InfraweaveJobsWaiting": {
			`infraweave_queue_oldest_pending_seconds{queue="events"} 0+10x60`,
			`infraweave_queue_oldest_pending_seconds{queue="events"} 300x60`,
		},
		"InfraweaveJobsDead": {
			`infraweave_queue_dead{queue="events"} 2x30 3x30`,
			`infraweave_queue_dead{queue="events"} 2x60`,
		},
		"InfraweaveDatabaseConnections": {
			`infraweave_db_pool_connections{instance="a", state="acquired"} 19x60
			 infraweave_db_pool_connections{instance="a", state="max"} 20x60`,
			`infraweave_db_pool_connections{instance="a", state="acquired"} 18x60
			 infraweave_db_pool_connections{instance="a", state="max"} 20x60`,
		},
		"InfraweaveRunsWithoutWorker": {
			`infraweave_runs_pending{instance="a", worker_pool_id="p"} 1x60
			 infraweave_workers_connected{instance="a", worker_pool_id="p", status="idle"} 0x60
			 infraweave_workers_connected{instance="a", worker_pool_id="p", status="busy"} 2x60
			 infraweave_workers_connected{instance="a", worker_pool_id="q", status="idle"} 1x60`,
			`infraweave_runs_pending{instance="a", worker_pool_id="p"} 1x60
			 infraweave_runs_pending{instance="a", worker_pool_id="q"} 0x60
			 infraweave_workers_connected{instance="b", worker_pool_id="p", status="idle"} 1x60`,
		},
		"InfraweaveWorkersOutdated": {
			`infraweave_workers_outdated{worker_pool_id="p"} 1x60`,
			`infraweave_workers_outdated{worker_pool_id="p"} 0x60`,
		},
		"InfraweaveTelemetryExportFailing": {
			`infraweave_telemetry_export_failures_total{instance="a", signal="traces"} 0+1x60`,
			`infraweave_telemetry_export_failures_total{instance="a", signal="traces"} 5x60`,
		},
		"InfraweaveAuditShippingBehind": {
			`infraweave_audit_ship_lag_seconds_bucket{le="900"} 0+8x60
			 infraweave_audit_ship_lag_seconds_bucket{le="3600"} 0+10x60
			 infraweave_audit_ship_lag_seconds_bucket{le="+Inf"} 0+10x60`,
			`infraweave_audit_ship_lag_seconds_bucket{le="900"} 0+10x60
			 infraweave_audit_ship_lag_seconds_bucket{le="3600"} 0+10x60
			 infraweave_audit_ship_lag_seconds_bucket{le="+Inf"} 0+10x60`,
		},
	}
	engine := promqltest.NewTestEngine(t, false, 5*time.Minute, 10_000)
	fires := func(expr, series string) bool {
		store := promqltest.LoadedStorage(t, "load 1m\n "+series)
		query, err := engine.NewInstantQuery(t.Context(), store, nil, expr, time.Unix(0, 0).Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		defer query.Close()
		got, err := query.Exec(t.Context()).Vector()
		if err != nil {
			t.Fatal(err)
		}
		return len(got) > 0
	}
	groups, errs := rulefmt.Parse([]byte(read(t, rulesFile)), false, model.UTF8Validation, promqlParser, discard)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	for _, r := range groups.Groups[0].Rules {
		c, ok := cases[r.Alert]
		delete(cases, r.Alert)
		if !ok || !fires(r.Expr, c.fires) || fires(r.Expr, c.quiet) {
			t.Errorf("%s has no case, doesn't fire in trouble, or fires without", r.Alert)
		}
	}
	if len(cases) > 0 {
		t.Errorf("%s lacks %v", rulesFile, slices.Sorted(maps.Keys(cases)))
	}
}
