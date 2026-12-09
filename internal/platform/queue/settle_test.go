package queue

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
)

// TestAccWorkersRecordATimedOutFailure checks that a handler that spends
// its whole timeout still has its failure recorded and its job put back on
// its backoff. The settle time is shorter than the handler's timeout, so
// recording succeeds only when its deadline starts after the handler
// returns; otherwise the job stays running until its lease lapses.
func TestAccWorkersRecordATimedOutFailure(t *testing.T) {
	db := sqltest.Open(t)
	q := New(db.Primary())
	cfg := Defaults()
	cfg.PollInterval = 20 * time.Millisecond
	k := Kind{Name: "test.stalled", Queue: Default, Policy: Ignore, MaxAttempts: 5}
	r := NewRegistry()
	returned := make(chan time.Time, 1)
	if err := r.Register(k, func(ctx context.Context, _ Job) error {
		<-ctx.Done()
		returned <- time.Now()
		return ctx.Err()
	}, HandlerOptions{
		Timeout:    400 * time.Millisecond,
		RetryDelay: func(int) time.Duration { return time.Hour },
	}); err != nil {
		t.Fatal(err)
	}
	var out syncBuffer
	w := NewWorkers(q, r, cfg, AllowAll{}, nil, slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug})), "t")
	w.settleTimeout = 200 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { w.Run(ctx) })
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	id, err := q.Enqueue(t.Context(), k, nil)
	if err != nil {
		t.Fatal(err)
	}
	var at time.Time
	select {
	case at = <-returned:
	case <-time.After(15 * time.Second):
		t.Fatal("the handler never ran")
	}
	var state, lastError string
	var attempt int
	var runAt time.Time
	deadline := time.Now().Add(15 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := db.Primary().QueryRow(t.Context(),
			"SELECT state, attempt, coalesce(last_error, ''), run_at FROM jobs WHERE id = $1", id,
		).Scan(&state, &attempt, &lastError, &runAt); err != nil {
			t.Fatal(err)
		}
		if state != "running" || time.Now().After(deadline) {
			break
		}
		<-tick.C
	}
	if state != "pending" || attempt != 1 || runAt.Before(at.Add(30*time.Minute)) ||
		!strings.HasPrefix(lastError, "job timed out after 400ms") {
		t.Errorf("job %s, attempt %d, run at %s, last error %q; want pending, attempt 1, an hour on, timed out\n%s",
			state, attempt, runAt.Sub(at), lastError, out.String())
	}
	if strings.Contains(out.String(), "job outcome not recorded") {
		t.Errorf("the outcome was not recorded:\n%s", out.String())
	}
}
