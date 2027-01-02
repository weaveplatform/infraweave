package launcher_test

import (
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/agent/agenttest"
	"github.com/weaveplatform/infraweave/internal/agent/executor"
	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/test/instruments"
)

func measured(t *testing.T, m *agenttest.Metrics) map[string]float64 {
	t.Helper()
	got, err := m.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func wantSeries(t *testing.T, got, want map[string]float64) {
	t.Helper()
	for series, v := range want {
		if n, ok := got[series]; !ok || n != v {
			t.Errorf("%s = %v (present: %t), want %v", series, n, ok, v)
		}
	}
}

// wantListed holds the metrics there are to those the shipped list has under
// prefix.
func wantListed(t *testing.T, m *agenttest.Metrics, prefix string) {
	t.Helper()
	got, err := m.Served(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := instruments.Listed(t, instruments.Agent, prefix); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("serves\n%v\n%s has\n%v", got, instruments.Agent, want)
	}
}

func TestUnitLauncherMeasuresItsPollsAndRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.metrics = agenttest.NewMetrics()
		used := wire.Resources{CpuUtilization: 0.5, MemoryUsedBytes: 1, MemoryTotalBytes: 2, DiskUsedBytes: 3, DiskTotalBytes: 4}
		w.resources = &readings{&used, &used, &used, &used, &used}
		r := w.start(t)
		w.answer(wire.PollResult{})
		wantSeries(t, measured(t, w.metrics), map[string]float64{
			"infraweave.launcher.polls{outcome=ok}": 1, "infraweave.launcher.poll.duration{}": 1, "infraweave.launcher.busy{}": 0,
			"infraweave.launcher.cpu.utilization{}": 0.5,
			"infraweave.launcher.memory.used{}":     1, "infraweave.launcher.memory.total{}": 2,
			"infraweave.launcher.disk.used{}": 3, "infraweave.launcher.disk.total{}": 4,
		})

		w.assign(t, "run-1", wire.AssignmentStatePREPARING, "")
		wantSeries(t, measured(t, w.metrics), map[string]float64{
			"infraweave.launcher.busy{}": 1, "infraweave.launcher.run.startup.duration{}": 1,
		})
		w.exec.Container("worker-1").End(executor.Exit{Code: 137, Reason: wire.OutOfMemory})
		synctest.Wait()
		got := measured(t, w.metrics)
		wantSeries(t, got, map[string]float64{"infraweave.launcher.runs{reason=out-of-memory}": 1})
		wantListed(t, w.metrics, "infraweave_launcher_")
		r.stop(t)
	})
}

func TestUnitLauncherCountsPollsByTheirAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.metrics = agenttest.NewMetrics()
		r := w.start(t)
		for _, status := range []int{http.StatusTooManyRequests, http.StatusBadGateway, http.StatusForbidden, http.StatusBadRequest} {
			w.srv.Refuse("poll", status, 1)
			w.answer(wire.PollResult{})
			<-time.After(time.Minute)
			synctest.Wait()
		}
		got := measured(t, w.metrics)
		wantSeries(t, got, map[string]float64{
			"infraweave.launcher.polls{outcome=throttled}": 1, "infraweave.launcher.polls{outcome=server_error}": 1,
			"infraweave.launcher.polls{outcome=unauthorized}": 1, "infraweave.launcher.polls{outcome=client_error}": 1,
		})
		if _, ok := got["infraweave.launcher.cpu.utilization{}"]; ok {
			t.Error("a launcher without figures shows its CPU")
		}
		r.stop(t)
	})
}
