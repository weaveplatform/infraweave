package queue

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
)

// stopsOnClaim is a database that ends the replica once it has committed a
// claim and before it answers. As pgx does, it answers a caller whose context
// has ended with that context's error, and not with the rows.
type stopsOnClaim struct {
	DB

	stop context.CancelFunc
}

func (s stopsOnClaim) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if sql != claim {
		return s.DB.Query(ctx, sql, args...)
	}
	rows, err := s.DB.Query(context.WithoutCancel(ctx), sql, args...)
	if err != nil {
		return nil, err
	}
	s.stop()
	if ctx.Err() != nil {
		rows.Close()
		return nil, ctx.Err()
	}
	return rows, nil
}

// TestAccAJobClaimedAsTheReplicaStopsIsHandedBack checks that the job is
// pending once the workers have stopped, and that the attempt is not counted.
// A job that stays running waits for its lease to lapse, which takes minutes.
func TestAccAJobClaimedAsTheReplicaStopsIsHandedBack(t *testing.T) {
	db := sqltest.Open(t)
	k := Kind{Name: "test.stopped", Queue: Default, Policy: Ignore, MaxAttempts: 5}
	id, err := New(db.Primary()).Enqueue(t.Context(), k, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRegistry()
	if err := r.Register(k, func(context.Context, Job) error {
		t.Error("a stopping replica started a job")
		return nil
	}, HandlerOptions{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	NewWorkers(New(stopsOnClaim{db.Primary(), cancel}), r, Defaults(), AllowAll{}, nil, slog.New(slog.DiscardHandler), "t").Run(ctx)
	var state string
	var attempt int
	if err := db.Primary().QueryRow(t.Context(), "SELECT state, attempt FROM jobs WHERE id = $1", id).Scan(&state, &attempt); err != nil {
		t.Fatal(err)
	}
	if state != "pending" || attempt != 0 {
		t.Errorf("the job is %s after %d attempts, want pending after none", state, attempt)
	}
}
