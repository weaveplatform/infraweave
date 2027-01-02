package heartbeat_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/heartbeat"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/sql/schema"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
)

func TestMain(m *testing.M) { os.Exit(sqltest.Main(m, schema.Stream())) }

func TestAccHeartbeats(t *testing.T) {
	ctx, db := t.Context(), sqltest.Open(t).Primary()
	serve, scheduler := heartbeat.New(db, "serve"), heartbeat.New(db, "scheduler")
	failing := []observe.Result{{Name: "postgres", Status: observe.CheckFailed, Error: "no answer"}}
	for _, err := range []error{serve.Beat(ctx, nil), scheduler.Beat(ctx, nil), serve.Beat(ctx, failing)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	seen := func() []heartbeat.Process {
		t.Helper()
		got, err := heartbeat.Seen(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := seen()
	if len(got) != 2 || got[0].Mode != "scheduler" || got[1].Mode != "serve" || got[1].Version == "" || got[1].StartedAt.After(got[1].SeenAt) ||
		len(got[1].Checks) != 1 || got[1].Checks[0] != failing[0] {
		t.Fatalf("processes %+v", got)
	}

	if _, err := db.Exec(ctx, `UPDATE process_heartbeats SET seen_at = now() - interval '61 seconds' WHERE mode = 'scheduler'`); err != nil {
		t.Fatal(err)
	}
	if got := seen(); len(got) != 1 || got[0].Mode != "serve" {
		t.Errorf("a process silent for a minute is still listed: %+v", got)
	}
	if _, err := db.Exec(ctx, `UPDATE process_heartbeats SET seen_at = now() - interval '11 minutes' WHERE mode = 'scheduler'`); err != nil {
		t.Fatal(err)
	}
	if err := serve.Beat(ctx, nil); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM process_heartbeats`).Scan(&rows); err != nil || rows != 1 {
		t.Errorf("%d rows remain, %v", rows, err)
	}
	if err := serve.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if got := seen(); len(got) != 0 {
		t.Errorf("a stopped process is listed: %+v", got)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := heartbeat.Seen(canceled, db); !errors.Is(err, context.Canceled) {
		t.Errorf("a canceled read answers %v", err)
	}
	// A row of another shape stands for one that can't be read.
	if _, err := db.Exec(ctx, `INSERT INTO process_heartbeats (id, mode, version, commit, started_at, seen_at, checks)
VALUES ('0198a000-0000-7000-8000-000000000001', 'serve', '', '', now(), now(), '"none"')`); err != nil {
		t.Fatal(err)
	}
	if got, err := heartbeat.Seen(ctx, db); err == nil {
		t.Errorf("checks that are no list read as %+v", got)
	}

	db.Close()
	if _, err := heartbeat.Seen(ctx, db); err == nil {
		t.Error("a closed database lists processes")
	}
	if serve.Beat(ctx, nil) == nil || serve.Stop(ctx) == nil {
		t.Error("a closed database takes a heartbeat")
	}
}
