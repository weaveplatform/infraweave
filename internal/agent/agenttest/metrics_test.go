package agenttest_test

import (
	"fmt"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/weaveplatform/infraweave/internal/agent/agenttest"
)

func TestUnitServedMetrics(t *testing.T) {
	m := agenttest.NewMetrics()
	polls, err := m.Meter().Int64Counter("infraweave.launcher.polls")
	if err != nil {
		t.Fatal(err)
	}
	for _, outcome := range []string{"ok", "throttled"} {
		polls.Add(t.Context(), 1, metric.WithAttributes(attribute.String("outcome", outcome)))
	}
	took, err := m.Meter().Float64Histogram("infraweave.launcher.poll.duration", metric.WithUnit("s"))
	if err != nil {
		t.Fatal(err)
	}
	took.Record(t.Context(), 1)
	got, err := m.Served(t.Context())
	want := "[infraweave_launcher_poll_duration_seconds histogram infraweave_launcher_polls_total counter outcome]"
	if err != nil || fmt.Sprint(got) != want {
		t.Errorf("serves %v, %v, want %s", got, err, want)
	}
}
