package pg

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// Keys are how other domains' columns find the registry's rows: a module
// by its account and ID.
func Keys() []integrity.Key {
	return []integrity.Key{{Entity: "module", Table: "modules", Columns: []string{"account_id", "id"}}}
}

// Held are the registry columns that hold other domains' rows: a
// module's account, space, worker pool and VCS integration, and the
// context or the policy each of its attachments names, the run of each
// test run of its versions and of each version's PARSE run, the space or
// account a share of a module names, and a GPG key's account.
func Held() []integrity.Held {
	return []integrity.Held{
		{Entity: "account", Table: "modules", Columns: []string{"account_id"}},
		{Entity: "space", Table: "modules", Columns: []string{"account_id", "space_id"}},
		{Entity: "worker_pool", Table: "modules", Columns: []string{"account_id", "worker_pool_id"}},
		{Entity: "account", Table: "gpg_keys", Columns: []string{"account_id"}},
		{Entity: "account", Table: "terraform_providers", Columns: []string{"account_id"}},
		{Entity: "space", Table: "terraform_providers", Columns: []string{"account_id", "space_id"}},
		{
			Entity: "context", Table: "module_context_attachments",
			Columns: []string{"account_id", "context_id"},
		},
		{
			Entity: "policy", Table: "module_policy_attachments",
			Columns: []string{"account_id", "policy_id"},
		},
		{
			Entity: "aws_integration", Table: "module_aws_attachments",
			Columns: []string{"account_id", "integration_id"},
		},
		{
			Entity: "azure_integration", Table: "module_azure_attachments",
			Columns: []string{"account_id", "integration_id"},
		},
		{
			Entity: "vcs_integration", Table: "modules",
			Columns: []string{"account_id", "vcs_integration_id"},
		},
		{Entity: "run", Table: "module_version_test_runs", Columns: []string{"account_id", "run_id"}},
		{Entity: "space", Table: "module_shares", Columns: []string{"account_id", "target_space_id"}},
		{Entity: "account", Table: "module_shares", Columns: []string{"target_account_id"}},
		{Entity: "run", Table: "module_versions", Columns: []string{"account_id", "parse_run_id"}},
		{Entity: "account", Table: "module_version_consumers", Columns: []string{"consumer_account_id"}},
		{Entity: "stack", Table: "module_version_consumers", Columns: []string{"consumer_account_id", "stack_id"}},
		{Entity: "run", Table: "module_version_consumers", Columns: []string{"consumer_account_id", "run_id"}},
		{Entity: "account", Table: "module_consumers", Columns: []string{"account_id"}},
		{Entity: "stack", Table: "module_consumers", Columns: []string{"account_id", "stack_id"}},
		{Entity: "run", Table: "module_consumers", Columns: []string{"account_id", "used_run"}},
		{Entity: "run", Table: "module_consumers", Columns: []string{"account_id", "finished_run"}},
		{Entity: "run", Table: "module_consumers", Columns: []string{"account_id", "consumer_run"}},
	}
}

// InSpace reports whether a module or a Terraform provider of acct lives
// in space.
func (s *Store) InSpace(ctx context.Context, acct kernel.AccountID, space kernel.ULID) (bool, error) {
	var in bool
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT EXISTS (SELECT FROM modules
		WHERE account_id = $1 AND space_id = $2) OR EXISTS (SELECT FROM terraform_providers
		WHERE account_id = $1 AND space_id = $2)`, acct, space).Scan(&in)
	if err != nil {
		return false, fmt.Errorf("registry: read the modules and providers of space %s: %w", space, sql.Unavailable(err))
	}
	return in, nil
}

// Pooled lists acct's modules in spaces that name a worker pool, by slug.
func (s *Store) Pooled(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID) ([]port.Module, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+columns+` FROM modules m
		WHERE m.account_id = $1 AND m.space_id = ANY($2) AND m.worker_pool_id IS NOT NULL
		ORDER BY m.slug`, acct, spaces)
	if err != nil {
		return nil, fmt.Errorf("registry: read the pooled modules: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.Module, error) { return scan(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read the pooled modules: %w", sql.Unavailable(err))
	}
	return out, nil
}

// PoolIDs lists the worker pools acct's modules name, each once.
func (s *Store) PoolIDs(ctx context.Context, acct kernel.AccountID) ([]kernel.ULID, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT DISTINCT worker_pool_id FROM modules
		WHERE account_id = $1 AND worker_pool_id IS NOT NULL`, acct)
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules' worker pools: %w", sql.Unavailable(err))
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[kernel.ULID])
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules' worker pools: %w", sql.Unavailable(err))
	}
	return ids, nil
}

// Purge deletes up to batch of the deleted account acct's modules; done
// when none was left.
func (s *Store) Purge(ctx context.Context, acct kernel.AccountID, batch int) (bool, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM modules WHERE account_id = $1 AND id IN (
		SELECT id FROM modules WHERE account_id = $1 LIMIT $2)`, acct, batch)
	if err != nil {
		return false, fmt.Errorf("registry: purge account %s's modules: %w", acct, sql.Unavailable(err))
	}
	return tag.RowsAffected() == 0, nil
}

// HandAttached lists acct's module context attachments made by hand, or
// its module policy attachments when policies is set, by module.
func (s *Store) HandAttached(ctx context.Context, acct kernel.AccountID, policies bool) ([]port.Pair, error) {
	q := `SELECT module_id, context_id FROM module_context_attachments
		WHERE account_id = $1 AND NOT auto ORDER BY module_id, context_id`
	if policies {
		q = `SELECT module_id, policy_id FROM module_policy_attachments
		WHERE account_id = $1 AND NOT auto ORDER BY module_id, policy_id`
	}
	rows, err := tx.Q(ctx, s.db).Query(ctx, q, acct)
	if err != nil {
		return nil, fmt.Errorf("registry: read hand attachments: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.Pair, error) {
		var p port.Pair
		err := row.Scan(&p.Module, &p.Entity)
		return p, err //nolint:wrapcheck // the collection names the read
	})
	if err != nil {
		return nil, fmt.Errorf("registry: read hand attachments: %w", sql.Unavailable(err))
	}
	return out, nil
}
