package health

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// Status is whether an integration works.
type Status string

// The statuses. Unknown is that of an integration nothing was asked of yet, or
// whose first calls failed less often than makes it Failing.
const (
	Unknown Status = "UNKNOWN"
	Healthy Status = "HEALTHY"
	Failing Status = "FAILING"
)

// threshold is how many failures in a row make an integration Failing.
//
// ref: decision 0017 § "Integration status"
const threshold = 3

// fresh is how old a stored success may get before the next one is stored.
const fresh = time.Minute

// Health is how the calls for one integration have ended. Code and Message are
// of the last failure, which a later success leaves.
type Health struct {
	Status        Status
	LastSuccess   *time.Time
	LastFailure   *time.Time
	Code, Message string
}

// DB is the primary pool.
type DB interface {
	tx.Beginner
	tx.Querier
}

// Store keeps each integration's health. A nil Store knows of none.
type Store struct {
	db     DB
	events internalerror.Outbox
	log    *slog.Logger
	calls  chan call
}

type call struct {
	outbound.Call

	at time.Time
}

// waiting is how many calls may wait to be written. Successes may fill half of
// it, so that they never crowd out a failure.
const waiting = 512

// New is a Store on db that reports to events.
func New(db DB, events internalerror.Outbox, log *slog.Logger) *Store {
	return &Store{db: db, events: events, log: log, calls: make(chan call, waiting)}
}

var _ outbound.Recorder = (*Store)(nil)

// Record implements outbound.Recorder. It never waits for the database: the
// call may be made while its caller holds a connection, and waiting for a
// second one could stop every caller. A call that finds no room is dropped.
func (s *Store) Record(c outbound.Call) {
	if c.Succeeded() && len(s.calls) >= waiting/2 {
		return
	}
	select {
	case s.calls <- call{Call: c, at: time.Now()}:
	default:
		s.log.Warn("the health of an integration was not kept: too many calls wait", "kind", c.Kind, "id", c.ID.String())
	}
}

// patience bounds one write, and the writes of what is left at the end.
const patience = 5 * time.Second

// Run writes the recorded calls in order until ctx ends, and then those left.
func (s *Store) Run(ctx context.Context) {
	for {
		select {
		case c := <-s.calls:
			s.write(ctx, c)
		case <-ctx.Done():
			left, cancel := context.WithTimeout(context.WithoutCancel(ctx), patience)
			defer cancel()
			for len(s.calls) > 0 && left.Err() == nil {
				s.write(left, <-s.calls)
			}
			return
		}
	}
}

func (s *Store) write(ctx context.Context, c call) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), patience)
	defer cancel()
	if err := s.Keep(ctx, c.Call, c.at); err != nil {
		s.log.WarnContext(ctx, "the health of an integration was not kept", "kind", c.Kind, "id", c.ID.String(), "error", err)
	}
}

// Keep writes c, which ended at.
func (s *Store) Keep(ctx context.Context, c outbound.Call, at time.Time) error {
	if c.Succeeded() {
		return s.succeeded(ctx, c, at)
	}
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error { return s.failed(ctx, c, at) }) //nolint:wrapcheck // each step names itself
}

// succeeded stores a success that tells something new. It looks before it
// writes, because most calls succeed.
func (s *Store) succeeded(ctx context.Context, c outbound.Call, at time.Time) error {
	_, err := s.db.Exec(ctx, `
INSERT INTO integration_health (account_id, kind, id, status, failures, last_success_at)
SELECT $1, $2, $3, 'HEALTHY', 0, $4
WHERE NOT EXISTS (SELECT FROM integration_health
    WHERE account_id = $1 AND kind = $2 AND id = $3 AND status = 'HEALTHY' AND failures = 0 AND last_success_at > $5)
ON CONFLICT (account_id, kind, id) DO UPDATE SET status = 'HEALTHY', failures = 0, last_success_at = excluded.last_success_at`,
		key(c.Account.ULID), c.Kind, key(c.ID), at, at.Add(-fresh))
	if err != nil {
		return fmt.Errorf("store a success of %s %s: %w", c.Kind, c.ID, sql.Unavailable(err))
	}
	return nil
}

// failed counts a failure, and reports the one that makes an integration
// Failing. The row's lock makes that one call among all replicas.
func (s *Store) failed(ctx context.Context, c outbound.Call, at time.Time) error {
	var failures int
	err := tx.Q(ctx, s.db).QueryRow(ctx, `
INSERT INTO integration_health AS h (account_id, kind, id, status, failures, last_failure_at, error_code, error_message)
VALUES ($1, $2, $3, 'UNKNOWN', 1, $4, $5, $6)
ON CONFLICT (account_id, kind, id) DO UPDATE SET failures = h.failures + 1, last_failure_at = excluded.last_failure_at,
    error_code = excluded.error_code, error_message = excluded.error_message,
    status = CASE WHEN h.failures + 1 >= $7 THEN 'FAILING' ELSE h.status END
RETURNING failures`, key(c.Account.ULID), c.Kind, key(c.ID), at, c.Code, c.Message, threshold).Scan(&failures)
	if err != nil {
		return fmt.Errorf("store a failure of %s %s: %w", c.Kind, c.ID, sql.Unavailable(err))
	}
	if failures != threshold || c.Account.IsZero() {
		return nil
	}
	return internalerror.Append(ctx, s.events, internalerror.Report{ //nolint:wrapcheck // names the report
		Account: c.Account, At: at, Document: internalerror.Document{
			Error: names[c.Kind] + " is failing.", Message: c.Code + ": " + c.Message, Code: "integration.failing",
			Component: internalerror.Component{Kind: c.Kind, ID: c.ID}, Cause: internalerror.Integration,
		},
	})
}

// names are what an account reads of each kind of integration.
var names = map[string]string{
	internalerror.VCSIntegration:   "A VCS integration",
	internalerror.AWSIntegration:   "An AWS integration",
	internalerror.AzureIntegration: "An Azure integration",
	internalerror.SlackIntegration: "The Slack integration",
	internalerror.TeamsIntegration: "The Microsoft Teams integration",
}

// key is id as the table holds it: a zero one, which is otherwise NULL, is the
// installation's.
func key(id kernel.ULID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }

const columns = `status, last_success_at, last_failure_at, coalesce(error_code, ''), coalesce(error_message, '')`

func (h *Health) fields() []any {
	return []any{&h.Status, &h.LastSuccess, &h.LastFailure, &h.Code, &h.Message}
}

// Of answers the health of account's integrations ids of kind, Unknown for one
// that no call was made for.
func (s *Store) Of(ctx context.Context, account kernel.AccountID, kind string, ids ...kernel.ULID) (map[kernel.ULID]Health, error) {
	out, keys := make(map[kernel.ULID]Health, len(ids)), make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		out[id], keys = Health{Status: Unknown}, append(keys, key(id))
	}
	if s == nil || len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT id, `+columns+` FROM integration_health
WHERE account_id = $1 AND kind = $2 AND id = ANY($3)`, key(account.ULID), kind, keys)
	if err == nil {
		var (
			id kernel.ULID
			h  Health
		)
		_, err = pgx.ForEachRow(rows, append([]any{&id}, h.fields()...), func() error {
			out[id] = h
			return nil
		})
	}
	if err != nil {
		return nil, fmt.Errorf("read the health of integrations: %w", sql.Unavailable(err))
	}
	return out, nil
}

// Delete forgets account's integration id of kind, in the transaction on ctx or
// else on db, as the deletion of the integration itself is.
func Delete(ctx context.Context, db tx.Querier, account kernel.AccountID, kind string, id kernel.ULID) error {
	_, err := tx.Q(ctx, db).Exec(ctx, `DELETE FROM integration_health WHERE account_id = $1 AND kind = $2 AND id = $3`, account, kind, id)
	if err != nil {
		return fmt.Errorf("forget the health of %s %s: %w", kind, id, sql.Unavailable(err))
	}
	return nil
}

// Purge forgets the health of every integration of a deleted account.
func (s *Store) Purge(ctx context.Context, account kernel.AccountID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM integration_health WHERE account_id = $1`, account); err != nil {
		return fmt.Errorf("forget the health of account %s's integrations: %w", account, sql.Unavailable(err))
	}
	return nil
}
