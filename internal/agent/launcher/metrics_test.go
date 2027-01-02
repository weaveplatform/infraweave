package launcher_test

import (
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/agent/agenttest"
	"github.com/weaveplatform/infraweave/internal/agent/executor"
	"github.com/weaveplatform/infraweave/internal/agent/wire"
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
		for _, fault := range agenttest.Faults(got,
			"infraweave.launcher.polls{outcome}", "infraweave.launcher.poll.duration{}", "infraweave.launcher.runs{reason}",
			"infraweave.launcher.run.startup.duration{}", "infraweave.launcher.busy{}", "infraweave.launcher.cpu.utilization{}",
			"infraweave.launcher.memory.used{}", "infraweave.launcher.memory.total{}",
			"infraweave.launcher.disk.used{}", "infraweave.launcher.disk.total{}") {
			t.Error(fault)
		}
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
