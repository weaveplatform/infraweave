package postgres

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/features/core/catalogue"
	"github.com/weaveplatform/infraweave/internal/features/core/entitlement"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// StreamName is the features stream's name in schema_migrations.
const StreamName = "features"

// files are the features stream's migrations.
//
//go:embed migrations/*.sql
var files embed.FS

// Stream is the features domain's migration stream, which internal/app
// registers first after the platform's, ahead of access.
func Stream() migrate.Stream {
	sub, _ := fs.Sub(files, "migrations") // a valid path, so never an error
	return migrate.Stream{Name: StreamName, Files: sub}
}

// Held are the features columns that hold the access domain's rows: each
// organization's entitlement and grants, and each account's limits and
// feature preview settings.
func Held() []integrity.Held {
	return []integrity.Held{
		{
			Entity:  "organization",
			Table:   "organization_entitlements",
			Columns: []string{"organization_id"},
		},
		{
			Entity:  "organization",
			Table:   "organization_feature_grants",
			Columns: []string{"organization_id"},
		},
		{
			Entity:  "organization",
			Table:   "organization_limit_grants",
			Columns: []string{"organization_id"},
		},
		{Entity: "account", Table: "account_limits", Columns: []string{"account_id"}},
		{Entity: "account", Table: "account_feature_previews", Columns: []string{"account_id"}},
		{
			Entity:  "account",
			Table:   "member_feature_preview_opt_outs",
			Columns: []string{"account_id"},
		},
		{
			Entity:  "account",
			Table:   "member_preview_feature_opt_outs",
			Columns: []string{"account_id"},
		},
	}
}

// DB is what the store needs of PostgreSQL: queries, and transactions for
// a write of several rows.
type DB interface {
	tx.Querier
	tx.Beginner
}

// Store keeps tiers, entitlements, grants, account limits and feature
// preview settings in PostgreSQL. Every method joins the transaction ctx carries.
type Store struct {
	db DB
	// drop takes the payload of each infraweave_invalidate notification
	// the store sends, once the write that sends it commits.
	drop func(payload string)
}

// New returns the store on db, whose writes drop no snapshot of this
// replica until OnCommit names what does.
func New(db DB) *Store { return &Store{db: db, drop: func(string) {}} }

// OnCommit makes drop take the payload of each infraweave_invalidate
// notification a write sends, once the write commits, and never when it
// rolls back. The service the store serves sets it once, before any
// write.
func (s *Store) OnCommit(drop func(payload string)) { s.drop = drop }

// foreignKeyViolation is SQLSTATE 23503: here a tier or an entitlement
// that does not exist.
const foreignKeyViolation = "23503"

// write classifies err of a write: a missing tier or entitlement is
// ErrNotFound naming what, and anything else an error of the store.
func write(err error, what string) error {
	if err == nil {
		return nil
	}
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == foreignKeyViolation {
		return fmt.Errorf("%w: %s", featuresapi.ErrNotFound, what)
	}
	return fmt.Errorf("features: %w", sql.Unavailable(err))
}

// CreateOrganization gives org its entitlement on the default tier,
// Enterprise while the operator has named none. It tells no replica: a
// snapshot never holds an organization without an entitlement, since a
// read of one answers featuresapi.ErrNotFound and keeps nothing.
func (s *Store) CreateOrganization(ctx context.Context, org kernel.OrganizationID) error {
	_, err := tx.Q(ctx, s.db).
		Exec(ctx, `INSERT INTO organization_entitlements (organization_id, tier)
		SELECT $1, coalesce(default_tier, $2) FROM billing`, org, catalogue.Enterprise)
	return write(err, "tier "+catalogue.Enterprise)
}

// deleteOrganization deletes an organization's rows, referencing tables
// first, since every foreign key restricts.
var deleteOrganization = []string{
	`DELETE FROM account_limits WHERE organization_id = $1`,
	`DELETE FROM organization_limit_grants WHERE organization_id = $1`,
	`DELETE FROM organization_feature_grants WHERE organization_id = $1`,
	`DELETE FROM organization_entitlements WHERE organization_id = $1`,
}

// DeleteOrganization deletes org's entitlement, grants and account limits
// and tells every replica to drop its snapshot of the entitlement.
func (s *Store) DeleteOrganization(ctx context.Context, org kernel.OrganizationID) error {
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		q := tx.Q(ctx, s.db)
		for _, stmt := range deleteOrganization {
			if _, err := q.Exec(ctx, stmt, org); err != nil {
				return fmt.Errorf("features: %w", sql.Unavailable(err))
			}
		}
		return s.tell(ctx, q, entitlement.InvalidateKey(org))
	})
	if err != nil {
		return fmt.Errorf("delete organization %s: %w", org, err)
	}
	return nil
}

// SetAccountLimit sets acct's limit on limit. It tells no replica: no
// snapshot holds an account's limits, which Quota and CheckLimit read from
// storage each time.
func (s *Store) SetAccountLimit(ctx context.Context, org kernel.OrganizationID, acct kernel.AccountID, limit string, value int64) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `
		INSERT INTO account_limits (organization_id, account_id, limit_name, value)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (account_id, limit_name)
		DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, org, acct, limit, value)
	return write(err, "entitlement of organization "+org.String())
}

// ClearAccountLimit deletes acct's limit on limit. Like SetAccountLimit,
// it tells no replica, since no snapshot holds an account's limits.
func (s *Store) ClearAccountLimit(ctx context.Context, acct kernel.AccountID, limit string) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx,
		`DELETE FROM account_limits WHERE account_id = $1 AND limit_name = $2`,
		acct, limit); err != nil {
		return fmt.Errorf("features: %w", sql.Unavailable(err))
	}
	return nil
}

// AccountLimits reads acct's limits by limit name.
func (s *Store) AccountLimits(ctx context.Context, acct kernel.AccountID) (map[string]int64, error) {
	out := map[string]int64{}
	if err := tx.Q(ctx, s.db).
		QueryRow(ctx, `SELECT coalesce(jsonb_object_agg(limit_name, value), '{}')
		FROM account_limits WHERE account_id = $1`, acct).
		Scan(&out); err != nil {
		return nil, fmt.Errorf("features: %w", sql.Unavailable(err))
	}
	return out, nil
}

// deleteAccount deletes an account's rows.
var deleteAccount = []string{
	`DELETE FROM account_limits WHERE account_id = $1`,
	`DELETE FROM account_feature_previews WHERE account_id = $1`,
	`DELETE FROM member_feature_preview_opt_outs WHERE account_id = $1`,
	`DELETE FROM member_preview_feature_opt_outs WHERE account_id = $1`,
}

// DeleteAccount deletes acct's limits and its feature preview settings,
// the account's and its members', and on commit tells every replica to
// drop its snapshot of the account's opt-in.
func (s *Store) DeleteAccount(ctx context.Context, acct kernel.AccountID) error {
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		q := tx.Q(ctx, s.db)
		for _, stmt := range deleteAccount {
			if _, err := q.Exec(ctx, stmt, acct); err != nil {
				return fmt.Errorf("features: %w", sql.Unavailable(err))
			}
		}
		return s.tell(ctx, q, entitlement.AccountKey(acct))
	})
	if err != nil {
		return fmt.Errorf("delete account %s: %w", acct, err)
	}
	return nil
}

// readEntitlement reads an organization's entitlement in one statement: its
// features are its tier's and its grants', and each limit's value is the
// grant's when one exists, else the tier's, a grant of NULL lifting it.
const readEntitlement = `
SELECT e.tier, e.entitlement_version,
  ARRAY(SELECT f.feature FROM (
      SELECT feature FROM tier_features WHERE tier = e.tier
      UNION
      SELECT feature FROM organization_feature_grants WHERE organization_id = e.organization_id
    ) f ORDER BY f.feature COLLATE "C"),
  coalesce((SELECT jsonb_object_agg(l.limit_name, l.value) FROM (
      SELECT limit_name, CASE WHEN g.limit_name IS NULL THEN t.value ELSE g.value END AS value
      FROM (SELECT limit_name, value FROM tier_limits WHERE tier = e.tier) t
      FULL JOIN (SELECT limit_name, value FROM organization_limit_grants
                 WHERE organization_id = e.organization_id) g USING (limit_name)
    ) l WHERE l.value IS NOT NULL), '{}')
FROM organization_entitlements e WHERE e.organization_id = $1`

// Entitlement reads org's entitlement, locking its row until ctx's
// transaction ends when lock is set.
func (s *Store) Entitlement(ctx context.Context, org kernel.OrganizationID, lock bool) (featuresapi.Entitlement, error) {
	query := readEntitlement
	if lock {
		query += ` FOR UPDATE OF e`
	}
	var e featuresapi.Entitlement
	err := tx.Q(ctx, s.db).QueryRow(ctx, query, org).
		Scan(&e.Tier, &e.Version, &e.Features, &e.Limits)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return e, fmt.Errorf("%w: entitlement of organization %s", featuresapi.ErrNotFound, org)
	case err != nil:
		return e, fmt.Errorf("features: %w", sql.Unavailable(err))
	}
	return e, nil
}

// AccountLimit reads acct's limit on limit; ok is false when it has none.
func (s *Store) AccountLimit(ctx context.Context, acct kernel.AccountID, limit string) (value int64, ok bool, err error) {
	err = tx.Q(ctx, s.db).QueryRow(ctx,
		`SELECT value FROM account_limits WHERE account_id = $1 AND limit_name = $2`,
		acct, limit).Scan(&value)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return 0, false, nil
	case err != nil:
		return 0, false, fmt.Errorf("features: %w", sql.Unavailable(err))
	}
	return value, true, nil
}

// Billing reads the billing switch.
func (s *Store) Billing(ctx context.Context) (bool, error) {
	var on bool
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT enabled FROM billing`).Scan(&on); err != nil {
		return false, fmt.Errorf("features: %w", sql.Unavailable(err))
	}
	return on, nil
}

// tiers reads every tier's content. Names sort in byte order, as Go's
// comparisons and the tier list's cursors do; the database's collation
// may put "modules" before "module-sharing", or a name with a space
// elsewhere, and a page would then skip or repeat a tier.
const tiers = `
SELECT t.name,
  ARRAY(SELECT feature FROM tier_features f WHERE f.tier = t.name ORDER BY feature COLLATE "C"),
  coalesce((SELECT jsonb_object_agg(limit_name, value) FROM tier_limits l
            WHERE l.tier = t.name), '{}')
FROM tiers t ORDER BY t.name COLLATE "C"`

// Tiers reads every tier's content, in name order.
func (s *Store) Tiers(ctx context.Context) ([]catalogue.Tier, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, tiers)
	if err != nil {
		return nil, fmt.Errorf("features: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (catalogue.Tier, error) {
		var t catalogue.Tier
		err := r.Scan(&t.Name, &t.Features, &t.Limits)
		return t, err //nolint:wrapcheck // CollectRows' caller wraps it
	})
	if err != nil {
		return nil, fmt.Errorf("features: %w", sql.Unavailable(err))
	}
	return out, nil
}

// Seed installs each of seeds as a tier the first time, and later replaces
// a seeded tier's content only while it equals what the last seed gave it.
// It holds a lock on tiers that keeps replicas starting together, and any
// tier edit, from interleaving.
func (s *Store) Seed(ctx context.Context, seeds []catalogue.Tier) error {
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		q := tx.Q(ctx, s.db)
		if _, err := q.Exec(ctx, `LOCK TABLE tiers IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return fmt.Errorf("features: %w", sql.Unavailable(err))
		}
		current, err := s.Tiers(ctx)
		if err != nil {
			return err
		}
		changed := false
		for _, seed := range seeds {
			applied, err := s.seed(ctx, seed, current)
			if err != nil {
				return err
			}
			changed = changed || applied
		}
		if !changed {
			return nil
		}
		// Delivered on commit, so a replica already serving drops the
		// tiers and entitlements it read before this release's seeds.
		return s.tell(ctx, q, entitlement.TiersKey)
	})
	if err != nil {
		return fmt.Errorf("seed the tiers: %w", err)
	}
	return nil
}

// seed applies one seeded tier, given every tier's current content, and
// reports whether it wrote one whose content differs from what was there.
func (s *Store) seed(ctx context.Context, seed catalogue.Tier, current []catalogue.Tier) (bool, error) {
	q := tx.Q(ctx, s.db)
	var last catalogue.Tier
	err := q.QueryRow(ctx, `SELECT features, limits FROM tier_seeds WHERE tier = $1`, seed.Name).
		Scan(&last.Features, &last.Limits)
	seeded := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("features: %w", sql.Unavailable(err))
	}
	i := slices.IndexFunc(current, func(t catalogue.Tier) bool { return t.Name == seed.Name })
	switch {
	case seeded && i < 0:
		// The operator deleted it.
		return false, nil
	case seeded && !same(current[i], last):
		// The operator edited it.
		return false, nil
	case !seeded && i >= 0:
		// The operator made a tier of the same name first; it stays theirs.
		return false, nil
	case seeded && same(last, seed):
		return false, nil
	}
	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO tiers (name) VALUES ($1) ON CONFLICT DO NOTHING`, []any{seed.Name}},
		{`DELETE FROM tier_features WHERE tier = $1`, []any{seed.Name}},
		{`DELETE FROM tier_limits WHERE tier = $1`, []any{seed.Name}},
		{
			`INSERT INTO tier_features (tier, feature) SELECT $1, unnest($2::text[])`,
			[]any{seed.Name, seed.Features},
		},
		{`INSERT INTO tier_limits (tier, limit_name, value)
			SELECT $1, key, value::bigint FROM jsonb_each_text($2)`, []any{seed.Name, seed.Limits}},
		{
			`INSERT INTO tier_seeds (tier, features, limits) VALUES ($1, $2, $3)
			ON CONFLICT (tier) DO UPDATE
			SET features = EXCLUDED.features, limits = EXCLUDED.limits, seeded_at = now()`,
			[]any{seed.Name, seed.Features, seed.Limits},
		},
	}
	for _, st := range stmts {
		if _, err := q.Exec(ctx, st.sql, st.args...); err != nil {
			return false, fmt.Errorf("features: %w", sql.Unavailable(err))
		}
	}
	return true, nil
}

// same reports whether two tiers' contents are equal.
func same(a, b catalogue.Tier) bool {
	return slices.Equal(
		slices.Sorted(slices.Values(a.Features)),
		slices.Sorted(slices.Values(b.Features)),
	) &&
		maps.Equal(a.Limits, b.Limits)
}
