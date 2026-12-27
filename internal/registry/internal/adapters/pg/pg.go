package pg

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// StreamName is the registry stream's name in schema_migrations.
const StreamName = "registry"

// files are the registry stream's migrations.
//
//go:embed migrations/*.sql
var files embed.FS

// Stream is the registry domain's migration stream, which internal/app
// registers after state's.
func Stream() migrate.Stream {
	sub, _ := fs.Sub(files, "migrations") // a valid path, so never an error
	return migrate.Stream{Name: StreamName, Files: sub}
}

// SealedColumns are the registry stream's sealed columns: a module's own
// config element values and the test cases of a version and a proposal.
func SealedColumns() []crypt.Column {
	return []crypt.Column{elementValue, testCasesValue, workspaceCasesValue, changeCasesValue}
}

// Sealer seals and opens a column's values; crypt.Keyring is one.
type Sealer interface {
	SealColumn(ctx context.Context, c crypt.Column, pk []string, plaintext []byte) ([]byte, error)
	OpenColumn(ctx context.Context, c crypt.Column, pk []string, sealed []byte) (crypt.Value, error)
}

// DB is the pool the store queries, and begins a transaction on for a
// write of several statements that its caller has not.
type DB interface {
	tx.Querier
	tx.Beginner
}

// Store keeps modules in PostgreSQL. Every method joins the transaction
// ctx carries.
type Store struct {
	db   DB
	seal Sealer
}

// New returns the store on db, sealing values under seal.
func New(db DB, seal Sealer) *Store { return &Store{db: db, seal: seal} }

var _ port.Store = (*Store)(nil)

// columns are a module's columns as scan reads them, over modules m.
const columns = `m.account_id, m.id, m.slug, m.name, m.terraform_provider, m.space_id, m.provider,
	m.namespace, m.repository, m.repository_url, m.branch, m.project_root, m.sparse_checkout_paths,
	m.labels, m.description, m.workflow_tool, m.administrative, m.is_disabled,
	m.local_preview_enabled, m.protect_from_deletion, m.skip_vendor_binary_download,
	m.github_action_deploy, m.runner_image, m.public, m.worker_pool_id, m.vcs_integration_id,
	m.vcs_detached, m.tracked_commit, m.version, m.created_at, m.updated_at`

// moduleDest is what columns are scanned into.
func moduleDest(m *port.Module) []any {
	return []any{
		&m.Account, &m.ID, &m.Slug, &m.Name, &m.TerraformProvider, &m.Space,
		&m.Provider, &m.Namespace, &m.Repository, &m.RepositoryURL, &m.Branch, &m.ProjectRoot,
		&m.SparsePaths, &m.Labels, &m.Description, &m.WorkflowTool, &m.Administrative,
		&m.Disabled, &m.LocalPreview, &m.Protected, &m.SkipVendor, &m.GithubDeploy,
		&m.RunnerImage, &m.Public, &m.WorkerPool, &m.VCSIntegration, &m.VCSDetached, &m.TrackedCommit,
		&m.Version, &m.CreatedAt, &m.UpdatedAt,
	}
}

// scan reads columns, then extra.
func scan(row pgx.Row, extra ...any) (port.Module, error) {
	var m port.Module
	err := row.Scan(append(moduleDest(&m), extra...)...)
	return m, err //nolint:wrapcheck // callers name the read
}

// Create writes a new module.
func (s *Store) Create(ctx context.Context, m port.Module) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO modules (account_id, id, slug, name,
			terraform_provider, space_id, provider, namespace, repository, repository_url, branch,
			project_root, sparse_checkout_paths, labels, description, workflow_tool, administrative,
			is_disabled, local_preview_enabled, protect_from_deletion, skip_vendor_binary_download,
			github_action_deploy, runner_image, public, worker_pool_id, vcs_integration_id,
			vcs_detached, tracked_commit, version, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18,
			$19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31)`,
		m.Account, m.ID, m.Slug, m.Name, m.TerraformProvider, m.Space, m.Provider, m.Namespace,
		m.Repository, m.RepositoryURL, m.Branch, m.ProjectRoot, m.SparsePaths, m.Labels,
		m.Description, m.WorkflowTool, m.Administrative, m.Disabled, m.LocalPreview, m.Protected,
		m.SkipVendor, m.GithubDeploy, m.RunnerImage, m.Public, m.WorkerPool, m.VCSIntegration,
		m.VCSDetached, m.TrackedCommit, m.Version, m.CreatedAt, m.UpdatedAt)
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == "23505" {
		return &port.SlugTaken{Slug: m.Slug}
	} else if err != nil {
		return fmt.Errorf("registry: write module %s: %w", m.Slug, sql.Unavailable(err))
	}
	return nil
}

// BySlug reads acct's module slug.
func (s *Store) BySlug(ctx context.Context, acct kernel.AccountID, slug string, lock port.Lock) (port.Module, error) {
	q := `SELECT ` + columns + ` FROM modules m WHERE m.account_id = $1 AND m.slug = $2`
	switch lock {
	case port.Update:
		q += ` FOR UPDATE`
	case port.Share:
		q += ` FOR SHARE`
	case port.NoLock:
	}
	m, err := scan(tx.Q(ctx, s.db).QueryRow(ctx, q, acct, slug))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return port.Module{}, fmt.Errorf("%w: module %s", port.ErrNotFound, slug)
	case err != nil:
		return port.Module{}, fmt.Errorf("registry: read module %s: %w", slug, sql.Unavailable(err))
	}
	return m, nil
}

// SetTrackedCommit records commit as the head of acct's module id's
// tracked branch.
func (s *Store) SetTrackedCommit(ctx context.Context, acct kernel.AccountID, id kernel.ULID, commit string) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE modules SET tracked_commit = $3
		WHERE account_id = $1 AND id = $2`, acct, id, commit); err != nil {
		return fmt.Errorf("registry: record module %s's tracked commit: %w", id, sql.Unavailable(err))
	}
	return nil
}

// Write writes m's mutable columns over the row of its ID.
func (s *Store) Write(ctx context.Context, m port.Module) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE modules SET space_id = $3, provider = $4,
			namespace = $5, repository = $6, repository_url = $7, branch = $8, project_root = $9,
			sparse_checkout_paths = $10, labels = $11, description = $12, workflow_tool = $13,
			administrative = $14, is_disabled = $15, local_preview_enabled = $16,
			protect_from_deletion = $17, skip_vendor_binary_download = $18,
			github_action_deploy = $19, runner_image = $20, public = $21, worker_pool_id = $22,
			vcs_integration_id = $23, vcs_detached = $24, tracked_commit = $25, version = $26,
			updated_at = $27
		WHERE account_id = $1 AND id = $2`,
		m.Account, m.ID, m.Space, m.Provider, m.Namespace, m.Repository, m.RepositoryURL, m.Branch,
		m.ProjectRoot, m.SparsePaths, m.Labels, m.Description, m.WorkflowTool, m.Administrative,
		m.Disabled, m.LocalPreview, m.Protected, m.SkipVendor, m.GithubDeploy, m.RunnerImage,
		m.Public, m.WorkerPool, m.VCSIntegration, m.VCSDetached, m.TrackedCommit, m.Version, m.UpdatedAt)
	if err != nil {
		return fmt.Errorf("registry: write module %s: %w", m.Slug, sql.Unavailable(err))
	}
	return nil
}

// Delete deletes acct's module id.
func (s *Store) Delete(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM modules WHERE account_id = $1 AND id = $2`,
		acct, id); err != nil {
		return fmt.Errorf("registry: delete module %s: %w", id, sql.Unavailable(err))
	}
	return nil
}

// ByPool lists acct's modules that name the worker pool id, by slug.
func (s *Store) ByPool(ctx context.Context, acct kernel.AccountID, id kernel.ULID) ([]port.Module, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+columns+` FROM modules m
		WHERE m.account_id = $1 AND m.worker_pool_id = $2 ORDER BY m.slug`, acct, id)
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules of pool %s: %w", id, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.Module, error) { return scan(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules of pool %s: %w", id, sql.Unavailable(err))
	}
	return out, nil
}

// DetachVCS clears acct's modules' binding to integration and marks them
// detached.
func (s *Store) DetachVCS(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE modules
		SET vcs_integration_id = NULL, vcs_detached = true
		WHERE account_id = $1 AND vcs_integration_id = $2`, acct, integration); err != nil {
		return fmt.Errorf("registry: detach the modules of integration %s: %w", integration,
			sql.Unavailable(err))
	}
	return nil
}

// UsersOf lists acct's modules that use integration, as a stack's search
// of an integration's users counts its stacks: those bound to it, and,
// on each provider of defaults, those that name none.
func (s *Store) UsersOf(ctx context.Context, acct kernel.AccountID, integration kernel.ULID, defaults []string) ([]port.Module, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+columns+` FROM modules m
		WHERE m.account_id = $1 AND (m.vcs_integration_id = $2
			OR (m.vcs_integration_id IS NULL AND m.provider = ANY($3::text[])))
		ORDER BY m.id`, acct, integration, defaults)
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules of integration %s: %w", integration, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.Module, error) { return scan(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules of integration %s: %w", integration, sql.Unavailable(err))
	}
	return out, nil
}

// SetStar stars acct's module id for actor when on is set, and removes
// actor's star otherwise.
func (s *Store) SetStar(ctx context.Context, acct kernel.AccountID, id kernel.ULID, actor port.Actor, on bool) error {
	q := `DELETE FROM module_stars
		WHERE account_id = $1 AND module_id = $2 AND actor_kind = $3 AND actor_id = $4`
	if on {
		q = `INSERT INTO module_stars (account_id, module_id, actor_kind, actor_id)
			VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, q, acct, id, string(actor.Kind), actor.ID); err != nil {
		return fmt.Errorf("registry: star module %s: %w", id, sql.Unavailable(err))
	}
	return nil
}

// Starred reports whether actor has starred acct's module id.
func (s *Store) Starred(ctx context.Context, acct kernel.AccountID, id kernel.ULID, actor port.Actor) (bool, error) {
	var on bool
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM module_stars
		WHERE account_id = $1 AND module_id = $2 AND actor_kind = $3 AND actor_id = $4)`,
		acct, id, string(actor.Kind), actor.ID).Scan(&on); err != nil {
		return false, fmt.Errorf("registry: read the star of module %s: %w", id, sql.Unavailable(err))
	}
	return on, nil
}

// OfPools lists acct's modules that name one of pools, by slug.
func (s *Store) OfPools(ctx context.Context, acct kernel.AccountID, pools []kernel.ULID) ([]port.Module, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+columns+` FROM modules m
		WHERE m.account_id = $1 AND m.worker_pool_id = ANY($2) ORDER BY m.slug`, acct, pools)
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules of pools: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.Module, error) { return scan(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules of pools: %w", sql.Unavailable(err))
	}
	return out, nil
}

// ByRepository lists the modules UsersOf lists whose repository is
// namespace/name and that are not detached.
func (s *Store) ByRepository(ctx context.Context, acct kernel.AccountID, integration kernel.ULID, defaults []string, namespace, name string) ([]port.Module, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+columns+` FROM modules m
		WHERE m.account_id = $1 AND (m.vcs_integration_id = $2
			OR (m.vcs_integration_id IS NULL AND m.provider = ANY($3::text[])))
			AND NOT m.vcs_detached AND m.namespace = $4 AND m.repository = $5
		ORDER BY m.id`, acct, integration, defaults, namespace, name)
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules of %s/%s: %w", namespace, name, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.Module, error) { return scan(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules of %s/%s: %w", namespace, name, sql.Unavailable(err))
	}
	return out, nil
}

// Hold locks acct's module id against a delete until the context's
// transaction ends.
//
// ref: decision 0004
func (s *Store) Hold(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error {
	var got kernel.ULID
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT id FROM modules WHERE account_id = $1 AND id = $2 FOR KEY SHARE`, acct, id).Scan(&got)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("%w: module %s", port.ErrNotFound, id)
	case err != nil:
		return fmt.Errorf("registry: hold module %s: %w", id, sql.Unavailable(err))
	}
	return nil
}

// ByID reads acct's module id.
func (s *Store) ByID(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (port.Module, error) {
	m, err := scan(tx.Q(ctx, s.db).QueryRow(ctx,
		`SELECT `+columns+` FROM modules m WHERE m.account_id = $1 AND m.id = $2`, acct, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return port.Module{}, fmt.Errorf("%w: module %s", port.ErrNotFound, id)
	case err != nil:
		return port.Module{}, fmt.Errorf("registry: read module %s: %w", id, sql.Unavailable(err))
	}
	return m, nil
}
