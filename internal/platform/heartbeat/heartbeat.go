package heartbeat

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/buildinfo"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// Every is how often a process writes its row, Recent how lately a process
// that runs has written it, and kept how long a row without a process stays.
//
// ref: decision 0017 § "The installation's status"
const (
	Every  = 15 * time.Second
	Recent = time.Minute
	kept   = 10 * time.Minute
)

// Process is a server process as its last heartbeat left it.
type Process struct {
	ID              kernel.ULID
	Mode            string
	Version, Commit string
	StartedAt       time.Time
	SeenAt          time.Time
	Checks          []observe.Result
}

// Heart writes the row of the process it belongs to.
type Heart struct {
	db   tx.Querier
	id   kernel.ULID
	mode string
}

// New is the heart of this process, which runs mode.
func New(db tx.Querier, mode string) *Heart {
	return &Heart{db: db, id: kernel.NewULID(), mode: mode}
}

// Beat writes that the process runs and how its checks ended.
func (h *Heart) Beat(ctx context.Context, checks []observe.Result) error {
	results, err := json.Marshal(checks)
	if err != nil {
		return fmt.Errorf("heartbeat: %w", err)
	}
	if _, err := h.db.Exec(ctx, `
WITH gone AS (DELETE FROM process_heartbeats WHERE seen_at < now() - $6 * interval '1 microsecond' AND id <> $1)
INSERT INTO process_heartbeats (id, mode, version, commit, started_at, seen_at, checks)
VALUES ($1, $2, $3, $4, now(), now(), $5)
ON CONFLICT (id) DO UPDATE SET seen_at = excluded.seen_at, checks = excluded.checks`,
		h.id, h.mode, buildinfo.Version(), buildinfo.Commit(), results, kept.Microseconds()); err != nil {
		return fmt.Errorf("heartbeat: %w", sql.Unavailable(err))
	}
	return nil
}

// Stop deletes the process's row.
func (h *Heart) Stop(ctx context.Context) error {
	if _, err := h.db.Exec(ctx, `DELETE FROM process_heartbeats WHERE id = $1`, h.id); err != nil {
		return fmt.Errorf("heartbeat: %w", sql.Unavailable(err))
	}
	return nil
}

// Seen lists the processes whose last heartbeat is Recent, by mode and then
// by their start.
func Seen(ctx context.Context, db tx.Querier) ([]Process, error) {
	rows, err := db.Query(ctx, `
SELECT id, mode, version, commit, started_at, seen_at, checks FROM process_heartbeats
WHERE seen_at > now() - $1 * interval '1 microsecond' ORDER BY mode, started_at, id`, Recent.Microseconds())
	if err != nil {
		return nil, fmt.Errorf("list the processes: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Process])
	if err != nil {
		return nil, fmt.Errorf("list the processes: %w", sql.Unavailable(err))
	}
	return out, nil
}
