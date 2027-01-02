package postgres

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/core/runfacts"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// StreamName is the runs stream's name in schema_migrations.
const StreamName = "runs"

// files are the runs stream's migrations.
//
//go:embed migrations/*.sql
var files embed.FS

// Stream is the runs domain's migration stream, which internal/app
// registers after configuration's.
func Stream() migrate.Stream {
	sub, _ := fs.Sub(files, "migrations") // a valid path, so never an error
	return migrate.Stream{Name: StreamName, Files: sub}
}

// Held are the runs columns that hold other domains' rows: a run's
// account, the stack or the module each run belongs to, the stack or the
// module each run lock names, the stack each tracked run, output, drift and
// drifted resource names, and an external dependency's account.
func Held() []integrity.Held {
	stack := []string{"account_id", "stack_id"}
	return []integrity.Held{
		{Entity: "account", Table: "runs", Columns: []string{"account_id"}},
		{Entity: "organization", Table: "runs", Columns: []string{"organization_id"}},
		{Entity: "stack", Table: "runs", Columns: stack},
		{Entity: "module", Table: "runs", Columns: []string{"account_id", "module_id"}},
		{Entity: "account", Table: "external_dependencies", Columns: []string{"account_id"}},
		{Entity: "stack", Table: "stack_run_locks", Columns: stack},
		{Entity: "module", Table: "module_run_locks", Columns: []string{"account_id", "module_id"}},
		{Entity: "stack", Table: "stack_run_state", Columns: stack},
		{Entity: "stack", Table: "stack_outputs", Columns: stack},
		{Entity: "stack", Table: "stack_drift", Columns: stack},
		{Entity: "stack", Table: "stack_drifted_resources", Columns: stack},
	}
}

// Keys declares the runs' key, which other domains' held columns name.
func Keys() []integrity.Key {
	return []integrity.Key{{Entity: "run", Table: "runs", Columns: []string{"account_id", "id"}}}
}

// Store is the runs domain's storage over a database, sealing its sealed
// column through seal.
type Store struct {
	db   tx.Querier
	seal Sealer
}

// Sealer seals and opens a column's values; crypt.Keyring is one.
type Sealer interface {
	SealColumn(ctx context.Context, c crypt.Column, pk []string, plaintext []byte) ([]byte, error)
	OpenColumn(ctx context.Context, c crypt.Column, pk []string, sealed []byte) (crypt.Value, error)
}

// New returns the store over db, sealing through seal.
func New(db tx.Querier, seal Sealer) *Store { return &Store{db: db, seal: seal} }

// Blockers reads which run holds the run lock of each of acct's stacks,
// keyed by stack ID, with the run's delta while it waits in UNCONFIRMED;
// a stack whose lock no run holds is absent.
func (s *Store) Blockers(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]stacksapi.Blocker, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT l.stack_id, l.run_id,
		CASE WHEN r.state = 'UNCONFIRMED' THEN r.delta END
		FROM stack_run_locks l JOIN runs r ON r.account_id = l.account_id AND r.id = l.run_id
		WHERE l.account_id = $1 AND l.stack_id = ANY($2)`, acct, stacks)
	if err != nil {
		return nil, fmt.Errorf("runs: read the stacks' run locks: %w", sql.Unavailable(err))
	}
	defer rows.Close()
	out := make(map[kernel.ULID]stacksapi.Blocker)
	for rows.Next() {
		var (
			stack kernel.ULID
			b     stacksapi.Blocker
			d     []byte
		)
		if err := rows.Scan(&stack, &b.Run, &d); err != nil {
			return nil, fmt.Errorf("runs: read a stack's run lock: %w", sql.Unavailable(err))
		}
		if b.Delta, err = deltaOf(d); err != nil {
			return nil, fmt.Errorf("runs: decode the delta of run %s: %w", b.Run, err)
		}
		out[stack] = b
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("runs: read the stacks' run locks: %w", sql.Unavailable(err))
	}
	return out, nil
}

// StackOf reads the stack of acct's run, false when acct lacks it.
func (s *Store) StackOf(ctx context.Context, acct kernel.AccountID, run kernel.ULID) (kernel.ULID, bool, error) {
	var stack kernel.ULID
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT stack_id FROM runs
		WHERE account_id = $1 AND id = $2`, acct, run).Scan(&stack)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return kernel.ULID{}, false, nil
	case err != nil:
		return kernel.ULID{}, false, fmt.Errorf("runs: read the stack of run %s: %w", run,
			sql.Unavailable(err))
	}
	return stack, true, nil
}

// RunOf reads run's account, stack, state and trigger, whichever account
// has it, without locking its row, so a state request never waits on a
// move; false when no account does.
func (s *Store) RunOf(ctx context.Context, run kernel.ULID) (runfacts.Run, bool, error) {
	var (
		r     runfacts.Run
		state string
	)
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT account_id, stack_id, state, triggered_by,
		module_id IS NOT NULL FROM runs WHERE id = $1`, run).Scan(&r.Account, &r.Stack, &state, &r.TriggeredBy, &r.Module)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return runfacts.Run{}, false, nil
	case err != nil:
		return runfacts.Run{}, false, fmt.Errorf("runs: read run %s: %w", run, sql.Unavailable(err))
	}
	r.State = kernel.RunState(state)
	return r, true, nil
}

// DeleteStack deletes acct's stack's outputs, drift, tracked run, run lock
// and runs, whose transitions go with them, in the context's transaction. The
// rows keyed by the stack go by its ID, not by cascade alone, so none is
// left even when the run it names belongs to another stack.
func (s *Store) DeleteStack(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error {
	q := tx.Q(ctx, s.db)
	for _, stmt := range []string{
		`DELETE FROM stack_outputs WHERE account_id = $1 AND stack_id = $2`,
		`DELETE FROM stack_drifted_resources WHERE account_id = $1 AND stack_id = $2`,
		`DELETE FROM stack_drift WHERE account_id = $1 AND stack_id = $2`,
		`DELETE FROM stack_run_state WHERE account_id = $1 AND stack_id = $2`,
		`DELETE FROM stack_run_locks WHERE account_id = $1 AND stack_id = $2`,
		`DELETE FROM runs WHERE account_id = $1 AND stack_id = $2`,
	} {
		if _, err := q.Exec(ctx, stmt, acct, stack); err != nil {
			return fmt.Errorf("runs: delete the runs of stack %s: %w", stack, sql.Unavailable(err))
		}
	}
	return nil
}

// Unended reads acct's stack's runs that have not ended, oldest first,
// with their types and states, in the context's transaction.
func (s *Store) Unended(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]runsapi.UnendedRun, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT id, type, state FROM runs
		WHERE account_id = $1 AND stack_id = $2 AND state <> ALL($3)
		ORDER BY id`, acct, stack, terminalStates())
	if err != nil {
		return nil, fmt.Errorf("runs: read the unended runs of stack %s: %w", stack,
			sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (runsapi.UnendedRun, error) {
		var (
			r          runsapi.UnendedRun
			typ, state string
		)
		err := row.Scan(&r.ID, &typ, &state)
		r.Type, r.State = kernel.RunType(typ), kernel.RunState(state)
		return r, err //nolint:wrapcheck // CollectRows' caller names the read
	})
	if err != nil {
		return nil, fmt.Errorf("runs: read the unended runs of stack %s: %w", stack,
			sql.Unavailable(err))
	}
	return out, nil
}

// NotEnded reads those of acct's runs that have not ended, in the order
// of their IDs, in the context's transaction.
func (s *Store) NotEnded(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) ([]kernel.ULID, error) {
	// A failed Query returns rows that carry its error to CollectRows.
	rows, _ := tx.Q(ctx, s.db).Query(ctx, `SELECT id FROM runs
		WHERE account_id = $1 AND id = ANY($2) AND state <> ALL($3)
		ORDER BY id`, acct, runs, terminalStates())
	out, err := pgx.CollectRows(rows, pgx.RowTo[kernel.ULID])
	if err != nil {
		return nil, fmt.Errorf("runs: read which of %d runs have not ended: %w", len(runs),
			sql.Unavailable(err))
	}
	return out, nil
}

// terminalStates are the run states a run that has ended is in.
func terminalStates() []string {
	var out []string
	for _, st := range kernel.RunStates() {
		if st.Terminal() {
			out = append(out, string(st))
		}
	}
	return out
}
