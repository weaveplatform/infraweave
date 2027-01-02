package instruments_test

import (
	"testing"

	"github.com/weaveplatform/infraweave/test/instruments"
)

func TestUnitNames(t *testing.T) {
	t.Parallel()
	for want, got := range map[string]instruments.Metric{
		"infraweave_queue_attempts_total counter kind outcome": instruments.Of(
			"infraweave.queue.attempts", "{attempt}", instruments.Counter, "outcome", "kind"),
		"infraweave_db_size_bytes gauge": instruments.Of("infraweave.db.size", "By", instruments.Gauge),
		"http_server_request_duration_seconds histogram": instruments.Of(
			"http.server.request.duration", "s", instruments.Histogram),
	} {
		if got.String() != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestUnitListed(t *testing.T) {
	t.Parallel()
	for file, prefix := range map[string]string{
		instruments.Server: "infraweave_queue_", instruments.Agent: "infraweave_launcher_",
	} {
		if len(instruments.Listed(t, file, prefix)) == 0 || len(instruments.Listed(t, file, "absent_")) != 0 {
			t.Errorf("%s: the metrics of %s are %v", file, prefix, instruments.Listed(t, file, prefix))
		}
	}
}
