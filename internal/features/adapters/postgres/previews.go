package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/features/core/entitlement"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// FeaturePreviews reads acct's opt-in to feature previews; an account
// without a row has not opted in.
func (s *Store) FeaturePreviews(ctx context.Context, acct kernel.AccountID) (bool, error) {
	var on bool
	err := tx.Q(ctx, s.db).QueryRow(ctx,
		`SELECT enabled FROM account_feature_previews WHERE account_id = $1`, acct).Scan(&on)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("features: %w", sql.Unavailable(err))
	}
	return on, nil
}

// SetFeaturePreviews sets acct's opt-in and, on commit, tells every
// replica to drop its snapshot of it.
func (s *Store) SetFeaturePreviews(ctx context.Context, acct kernel.AccountID, enabled bool) error {
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		q := tx.Q(ctx, s.db)
		if _, err := q.Exec(ctx, `
			INSERT INTO account_feature_previews (account_id, enabled) VALUES ($1, $2)
			ON CONFLICT (account_id)
			DO UPDATE SET enabled = EXCLUDED.enabled, updated_at = now()`, acct, enabled); err != nil {
			return fmt.Errorf("features: %w", sql.Unavailable(err))
		}
		return s.tell(ctx, q, entitlement.AccountKey(acct))
	})
	if err != nil {
		return fmt.Errorf("set the feature previews of account %s: %w", acct, err)
	}
	return nil
}

// PersonalFeaturePreviews reads member's setting in acct: true unless the
// member has opted out.
func (s *Store) PersonalFeaturePreviews(ctx context.Context, acct kernel.AccountID, member kernel.MemberID) (bool, error) {
	var out bool
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT NOT EXISTS (
		SELECT 1 FROM member_feature_preview_opt_outs WHERE account_id = $1 AND member_id = $2)`,
		acct, member).Scan(&out); err != nil {
		return false, fmt.Errorf("features: %w", sql.Unavailable(err))
	}
	return out, nil
}

// SetPersonalFeaturePreviews sets member's setting for every preview in
// acct: an opt-out is a row, so opting back in deletes it; the member's
// setting for each preview is unchanged. It tells no replica: no feature
// lookup reads a member's setting, so no snapshot holds it.
func (s *Store) SetPersonalFeaturePreviews(ctx context.Context, acct kernel.AccountID, member kernel.MemberID, enabled bool) error {
	stmt := `INSERT INTO member_feature_preview_opt_outs (account_id, member_id) VALUES ($1, $2)
		ON CONFLICT (account_id, member_id) DO UPDATE SET updated_at = now()`
	if enabled {
		stmt = `DELETE FROM member_feature_preview_opt_outs WHERE account_id = $1 AND member_id = $2`
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, stmt, acct, member); err != nil {
		return fmt.Errorf("features: %w", sql.Unavailable(err))
	}
	return nil
}

// PersonalFeaturePreviewOptOuts reads the features in preview that member
// has opted out of one by one in acct, in name order.
func (s *Store) PersonalFeaturePreviewOptOuts(ctx context.Context, acct kernel.AccountID, member kernel.MemberID) ([]string, error) {
	var out []string
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT coalesce(array_agg(feature ORDER BY feature), '{}')
		FROM member_preview_feature_opt_outs WHERE account_id = $1 AND member_id = $2`,
		acct, member).Scan(&out); err != nil {
		return nil, fmt.Errorf("features: %w", sql.Unavailable(err))
	}
	return out, nil
}

// SetPersonalFeaturePreview sets member's setting for feature in acct: an
// opt-out is a row, so opting back in deletes it. Like
// SetPersonalFeaturePreviews, it tells no replica.
func (s *Store) SetPersonalFeaturePreview(ctx context.Context, acct kernel.AccountID, member kernel.MemberID, feature string, enabled bool) error {
	stmt := `INSERT INTO member_preview_feature_opt_outs (account_id, member_id, feature)
		VALUES ($1, $2, $3)
		ON CONFLICT (account_id, member_id, feature) DO UPDATE SET updated_at = now()`
	if enabled {
		stmt = `DELETE FROM member_preview_feature_opt_outs
			WHERE account_id = $1 AND member_id = $2 AND feature = $3`
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, stmt, acct, member, feature); err != nil {
		return fmt.Errorf("features: %w", sql.Unavailable(err))
	}
	return nil
}

// deleteMember deletes a member's settings in an account, for every
// preview and for each one.
var deleteMember = []string{
	`DELETE FROM member_feature_preview_opt_outs WHERE account_id = $1 AND member_id = $2`,
	`DELETE FROM member_preview_feature_opt_outs WHERE account_id = $1 AND member_id = $2`,
}

// RemoveMember deletes member's settings in acct. Like
// SetPersonalFeaturePreviews, it tells no replica, since no snapshot holds
// a member's setting.
func (s *Store) RemoveMember(ctx context.Context, acct kernel.AccountID, member kernel.MemberID) error {
	q := tx.Q(ctx, s.db)
	for _, stmt := range deleteMember {
		if _, err := q.Exec(ctx, stmt, acct, member); err != nil {
			return fmt.Errorf("features: %w", sql.Unavailable(err))
		}
	}
	return nil
}
