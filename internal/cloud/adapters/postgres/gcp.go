package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

var _ integration.GCPStore = (*Store)(nil)

// gcpColumns are a Google Cloud integration's columns as scanGCP reads
// them.
const gcpColumns = `account_id, stack_id, worker, service_account_email, service_account_unique_id,
	token_scopes, workload_identity_provider, audience, created_at, updated_at, version`

func scanGCP(row pgx.Row) (integration.GCPIntegration, error) {
	var i integration.GCPIntegration
	var unique, provider, audience *string
	err := row.Scan(&i.Account, &i.Stack, &i.Worker, &i.ServiceAccountEmail, &unique, &i.TokenScopes,
		&provider, &audience, &i.Created, &i.Updated, &i.Version)
	if unique != nil {
		i.ServiceAccountUniqueID = *unique
	}
	if provider != nil {
		i.WorkloadIdentityProvider = *provider
	}
	if audience != nil {
		i.Audience = *audience
	}
	return i, err //nolint:wrapcheck // callers name the read
}

// orNull is s, or NULL when it is empty.
func orNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// GetGCP reads the Google Cloud integration of acct's stack.
func (s *Store) GetGCP(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) (integration.GCPIntegration, error) {
	i, err := scanGCP(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+gcpColumns+` FROM gcp_integrations
		WHERE account_id = $1 AND stack_id = $2`, acct, stack))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return integration.GCPIntegration{}, fmt.Errorf("%w: Google Cloud integration of stack %s", integration.ErrNotFound, stack)
	case err != nil:
		return integration.GCPIntegration{}, fmt.Errorf("cloud: read the Google Cloud integration of stack %s: %w", stack,
			sql.Unavailable(err))
	}
	return i, nil
}

// PutGCP writes i, replacing the stack's integration when it has one.
func (s *Store) PutGCP(ctx context.Context, i integration.GCPIntegration) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO gcp_integrations (`+gcpColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (account_id, stack_id) DO UPDATE SET worker = EXCLUDED.worker,
			service_account_email = EXCLUDED.service_account_email,
			service_account_unique_id = EXCLUDED.service_account_unique_id,
			token_scopes = EXCLUDED.token_scopes,
			workload_identity_provider = EXCLUDED.workload_identity_provider,
			audience = EXCLUDED.audience,
			updated_at = EXCLUDED.updated_at, version = EXCLUDED.version`,
		i.Account, i.Stack, i.Worker, i.ServiceAccountEmail, orNull(i.ServiceAccountUniqueID), i.TokenScopes,
		orNull(i.WorkloadIdentityProvider), orNull(i.Audience), i.Created, i.Updated, i.Version)
	if err != nil {
		return fmt.Errorf("cloud: write the Google Cloud integration of stack %s: %w", i.Stack, sql.Unavailable(err))
	}
	return nil
}

// DeleteGCP deletes the Google Cloud integration of acct's stack.
func (s *Store) DeleteGCP(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM gcp_integrations
		WHERE account_id = $1 AND stack_id = $2`, acct, stack); err != nil {
		return fmt.Errorf("cloud: delete the Google Cloud integration of stack %s: %w", stack, sql.Unavailable(err))
	}
	return nil
}

// GCPOf reads the Google Cloud integrations of those of acct's stacks
// that have one, keyed by stack ID.
func (s *Store) GCPOf(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]integration.GCPIntegration, error) {
	all, err := s.manyGCP(ctx, `SELECT `+gcpColumns+` FROM gcp_integrations
		WHERE account_id = $1 AND stack_id = ANY($2)`, acct, stacks)
	if err != nil {
		return nil, err
	}
	out := make(map[kernel.ULID]integration.GCPIntegration, len(all))
	for _, i := range all {
		out[i.Stack] = i
	}
	return out, nil
}

// OldestGCP reads up to n of acct's Google Cloud integrations, oldest
// first.
func (s *Store) OldestGCP(ctx context.Context, acct kernel.AccountID, n int) ([]integration.GCPIntegration, error) {
	return s.manyGCP(ctx, `SELECT `+gcpColumns+` FROM gcp_integrations
		WHERE account_id = $1 ORDER BY created_at, stack_id LIMIT $2`, acct, n)
}

func (s *Store) manyGCP(ctx context.Context, q string, args ...any) ([]integration.GCPIntegration, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("cloud: read Google Cloud integrations: %w", sql.Unavailable(err))
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (integration.GCPIntegration, error) {
		return scanGCP(row)
	})
	if err != nil {
		return nil, fmt.Errorf("cloud: read Google Cloud integrations: %w", sql.Unavailable(err))
	}
	return all, nil
}
