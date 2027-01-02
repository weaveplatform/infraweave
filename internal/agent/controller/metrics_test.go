package controller

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/agent/agenttest"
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

func (e *env) measure(c *Controller) *agenttest.Metrics {
	e.t.Helper()
	m := agenttest.NewMetrics()
	var err error
	if c.metrics, err = newMetrics(m.Meter(), c.now); err != nil {
		e.t.Fatal(err)
	}
	return m
}

func TestUnitControllerMeasuresItsPools(t *testing.T) {
	e := newEnv(t)
	k := newKubelet(e)
	c := e.executing(k)
	m := e.measure(c)
	t.Cleanup(func() { c.stopSlots(nil) })
	_, remote := e.hosted("build", Existing, 1)
	pool := "{worker_pool_id=" + remote.id + "}"
	const prefix = "infraweave.workerpool.controller."
	same := func(busy int32) func(WorkerPool, []Worker) bool {
		return func(wp WorkerPool, _ []Worker) bool {
			got := measured(t, m)
			s := wp.Status
			return s.Registered == 1 && s.Busy == busy && got[prefix+"worker.total"+pool] == 1 &&
				got[prefix+"worker.idle.total"+pool] == float64(1-busy)
		}
	}
	e.in.refusing("register", http.StatusServiceUnavailable)
	c.Pass(t.Context())
	e.in.refusing("register", 0)
	e.until(c, "build", same(0))
	_, pod := e.runOn(c, remote.id)
	e.until(c, "build", same(1))

	got := measured(t, m)
	for series, want := range map[string]float64{
		"worker.creation.duration": 1, "worker.creation.errors.total": 1, "run.startup.duration": 1,
	} {
		if got[prefix+series+pool] != want {
			t.Errorf("%s = %v, want %v", series, got[prefix+series+pool], want)
		}
	}
	served, err := m.Served(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := instruments.Listed(t, instruments.Agent, "infraweave_workerpool_controller_"); fmt.Sprint(served) != fmt.Sprint(want) {
		t.Errorf("serves\n%v\n%s has\n%v", served, instruments.Agent, want)
	}
	k.end(pod) <- 0
}

func TestUnitAControllerThatStopsLeadingCountsNoWorkers(t *testing.T) {
	e := newEnv(t)
	c := e.controller()
	m := e.measure(c)
	_, remote := e.hosted("build", Existing, 1)
	total := "infraweave.workerpool.controller.worker.total{worker_pool_id=" + remote.id + "}"
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		c.lead(ctx)
	}()
	tick, deadline := time.NewTicker(10*time.Millisecond), time.After(10*time.Second)
	defer tick.Stop()
	for measured(t, m)[total] != 1 {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("the leader counts no worker")
		}
	}
	stop()
	<-ended
	if got, ok := measured(t, m)[total]; ok {
		t.Errorf("a controller that leads no more counts %v workers", got)
	}
}
