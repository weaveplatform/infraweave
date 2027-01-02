package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

// policyColumns are a module policy attachment's columns as scanPolicy
// reads them.
const policyColumns = `account_id, id, module_id, policy_id, auto, created_at`

func scanPolicy(row pgx.Row) (policyapi.ModulePolicyAttachment, error) {
	var a policyapi.ModulePolicyAttachment
	err := row.Scan(&a.Account, &a.ID, &a.Module, &a.Policy, &a.Auto, &a.CreatedAt)
	return a, err //nolint:wrapcheck // callers name the read
}

// AttachPolicy writes a, or makes the attachment its policy already has
// to its module one by hand. An automatic a leaves an existing attachment
// as it is, so a label never takes over an attachment an admin made.
func (s *Store) AttachPolicy(ctx context.Context, a policyapi.ModulePolicyAttachment) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO module_policy_attachments AS m
			(`+policyColumns+`) VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (account_id, module_id, policy_id) DO UPDATE SET auto = m.auto AND EXCLUDED.auto`,
		a.Account, a.ID, a.Module, a.Policy, a.Auto, a.CreatedAt)
	if err != nil {
		return fmt.Errorf("registry: attach policy %s to module %s: %w", a.Policy, a.Module,
			sql.Unavailable(err))
	}
	return nil
}

// DetachPolicy deletes acct's module policy attachment id and answers it
// as it was.
func (s *Store) DetachPolicy(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (policyapi.ModulePolicyAttachment, bool, error) {
	a, err := scanPolicy(tx.Q(ctx, s.db).QueryRow(ctx, `DELETE FROM module_policy_attachments
		WHERE account_id = $1 AND id = $2 RETURNING `+policyColumns, acct, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return policyapi.ModulePolicyAttachment{}, false, nil
	case err != nil:
		return policyapi.ModulePolicyAttachment{}, false, fmt.Errorf(
			"registry: detach module policy attachment %s: %w", id, sql.Unavailable(err))
	}
	return a, true, nil
}

// PolicyAttachment reads acct's module policy attachment id.
func (s *Store) PolicyAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (policyapi.ModulePolicyAttachment, bool, error) {
	a, err := scanPolicy(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+policyColumns+`
		FROM module_policy_attachments WHERE account_id = $1 AND id = $2`, acct, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return policyapi.ModulePolicyAttachment{}, false, nil
	case err != nil:
		return policyapi.ModulePolicyAttachment{}, false, fmt.Errorf(
			"registry: read module policy attachment %s: %w", id, sql.Unavailable(err))
	}
	return a, true, nil
}

// PolicyAttachments lists the module attachments of acct's policies, by
// policy and then module.
func (s *Store) PolicyAttachments(ctx context.Context, acct kernel.AccountID, policies ...kernel.ULID) ([]policyapi.ModulePolicyAttachment, error) {
	return s.policyAttachments(ctx, `SELECT `+policyColumns+` FROM module_policy_attachments
		WHERE account_id = $1 AND policy_id = ANY($2::uuid[]) ORDER BY policy_id, module_id`, acct, policies)
}

// ModulePolicies lists the policy attachments of acct's module, by policy.
func (s *Store) ModulePolicies(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]policyapi.ModulePolicyAttachment, error) {
	return s.policyAttachments(ctx, `SELECT `+policyColumns+` FROM module_policy_attachments
		WHERE account_id = $1 AND module_id = $2 ORDER BY policy_id`, acct, module)
}

// PolicyDeleted deletes every module attachment of acct's policy.
func (s *Store) PolicyDeleted(ctx context.Context, acct kernel.AccountID, policy kernel.ULID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM module_policy_attachments
		WHERE account_id = $1 AND policy_id = $2`, acct, policy); err != nil {
		return fmt.Errorf("registry: detach deleted policy %s from modules: %w", policy,
			sql.Unavailable(err))
	}
	return nil
}

func (s *Store) policyAttachments(ctx context.Context, q string, args ...any) ([]policyapi.ModulePolicyAttachment, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("registry: read module policy attachments: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (policyapi.ModulePolicyAttachment, error) {
		return scanPolicy(row)
	})
	if err != nil {
		return nil, fmt.Errorf("registry: read module policy attachments: %w", sql.Unavailable(err))
	}
	return out, nil
}
