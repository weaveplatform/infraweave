package pg

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/consumer"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

var _ consumer.Store = (*Store)(nil)

// ReplaceUsed makes versions what u's stack uses, by u's run. The caller
// holds the stack.
func (s *Store) ReplaceUsed(ctx context.Context, u consumer.Use, versions []version.Version) error {
	q := tx.Q(ctx, s.db)
	fail := func(err error) error {
		return fmt.Errorf("registry: record the versions stack %s uses: %w", u.Stack, sql.Unavailable(err))
	}
	for _, v := range versions {
		// Reading the version locks it, so one deleted since the caller
		// read it is left out rather than failing the run's report.
		if _, err := q.Exec(ctx, `INSERT INTO module_version_consumers (account_id, module_id,
				version_id, consumer_account_id, stack_id, run_id, recorded_at, used, consumer)
			SELECT v.account_id, v.module_id, v.id, $4, $5, $6, $7, true, false FROM module_versions v
			WHERE v.account_id = $1 AND v.module_id = $2 AND v.id = $3 FOR KEY SHARE`,
			v.Account, v.Module, v.ID, u.Account, u.Stack, u.Run, u.At); err != nil {
			return fail(err)
		}
	}
	// What an earlier run resolved and never applied means nothing once a
	// later one initialized; what one applied stays consumed until another
	// applies.
	if _, err := q.Exec(ctx, `DELETE FROM module_version_consumers
		WHERE consumer_account_id = $1 AND stack_id = $2 AND run_id <> $3 AND NOT consumer`,
		u.Account, u.Stack, u.Run); err != nil {
		return fail(err)
	}
	if _, err := q.Exec(ctx, `UPDATE module_version_consumers SET used = false
		WHERE consumer_account_id = $1 AND stack_id = $2 AND run_id <> $3`,
		u.Account, u.Stack, u.Run); err != nil {
		return fail(err)
	}
	return nil
}

// SetApplied makes the versions u's run resolved what u's stack consumes,
// and forgets what an earlier run applied. A run that reported no
// resolution leaves the rows as they are: another run's are still the
// ones in use. The caller holds the stack.
func (s *Store) SetApplied(ctx context.Context, u consumer.Use) error {
	q := tx.Q(ctx, s.db)
	if _, err := q.Exec(ctx, `DELETE FROM module_version_consumers
		WHERE consumer_account_id = $1 AND stack_id = $2 AND run_id <> $3 AND NOT EXISTS (
			SELECT FROM module_version_consumers o
			WHERE o.consumer_account_id = $1 AND o.stack_id = $2 AND o.run_id <> $3 AND o.used)`,
		u.Account, u.Stack, u.Run); err != nil {
		return fmt.Errorf("registry: forget the versions stack %s consumed: %w", u.Stack, sql.Unavailable(err))
	}
	if _, err := q.Exec(ctx, `UPDATE module_version_consumers SET consumer = true
		WHERE consumer_account_id = $1 AND stack_id = $2 AND run_id = $3`, u.Account, u.Stack, u.Run); err != nil {
		return fmt.Errorf("registry: record the versions stack %s consumes: %w", u.Stack, sql.Unavailable(err))
	}
	return nil
}

// DeleteStackUse deletes what acct's stack uses and consumes.
func (s *Store) DeleteStackUse(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM module_version_consumers
		WHERE consumer_account_id = $1 AND stack_id = $2`, acct, stack); err != nil {
		return fmt.Errorf("registry: delete the versions stack %s uses: %w", stack, sql.Unavailable(err))
	}
	return nil
}

// PurgeUse deletes up to batch of the records of the deleted account
// acct's stacks; done when none was left.
func (s *Store) PurgeUse(ctx context.Context, acct kernel.AccountID, batch int) (bool, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM module_version_consumers
		WHERE ctid = ANY(ARRAY(SELECT ctid FROM module_version_consumers WHERE consumer_account_id = $1 LIMIT $2))`,
		acct, batch)
	if err != nil {
		return false, fmt.Errorf("registry: purge the versions account %s uses: %w", acct, sql.Unavailable(err))
	}
	return tag.RowsAffected() == 0, nil
}

// ConsumingStacks reads the IDs of acct's stacks that consume v, and how
// many stacks of any account do.
func (s *Store) ConsumingStacks(ctx context.Context, acct kernel.AccountID, v version.Version) ([]kernel.ULID, int, error) {
	var (
		stacks []kernel.ULID
		all    int
	)
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT count(DISTINCT stack_id),
			coalesce(array_agg(DISTINCT stack_id) FILTER (WHERE consumer_account_id = $4), '{}')
		FROM module_version_consumers
		WHERE account_id = $1 AND module_id = $2 AND version_id = $3 AND consumer`,
		v.Account, v.Module, v.ID, acct).Scan(&all, &stacks); err != nil {
		return nil, 0, fmt.Errorf("registry: read the consumers of version %s: %w", v.ID, sql.Unavailable(err))
	}
	return stacks, all, nil
}

// UsedBy reads the versions each of acct's stacks uses, keyed by stack
// ID, by module ID and then the highest number first.
func (s *Store) UsedBy(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID][]consumer.Used, error) {
	fail := func(err error) (map[kernel.ULID][]consumer.Used, error) {
		return nil, fmt.Errorf("registry: read the versions the stacks use: %w", sql.Unavailable(err))
	}
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+versionColumns+`, c.stack_id, `+columns+`
		FROM module_version_consumers c
		JOIN module_versions v ON v.account_id = c.account_id AND v.module_id = c.module_id AND v.id = c.version_id
		JOIN modules m ON m.account_id = v.account_id AND m.id = v.module_id
		WHERE c.consumer_account_id = $1 AND c.stack_id = ANY($2) AND c.used
		ORDER BY m.id, v.number_order DESC`, acct, stacks)
	if err != nil {
		return fail(err)
	}
	defer rows.Close()
	out := map[kernel.ULID][]consumer.Used{}
	for rows.Next() {
		var (
			stack kernel.ULID
			u     consumer.Used
		)
		if u.Version, err = scanVersion(rows, append([]any{&stack}, moduleDest(&u.Module)...)...); err != nil {
			return fail(err)
		}
		out[stack] = append(out[stack], u)
	}
	if err := rows.Err(); err != nil {
		return fail(err)
	}
	return out, nil
}
