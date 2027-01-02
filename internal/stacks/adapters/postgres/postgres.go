package postgres

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	sqlsearch "github.com/weaveplatform/infraweave/internal/platform/sql/search"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// StreamName is the stacks stream's name in schema_migrations.
const StreamName = "stacks"

// files are the stacks stream's migrations.
//
//go:embed migrations/*.sql
var files embed.FS

// Stream is the stacks domain's migration stream, which internal/app
// registers after access'.
func Stream() migrate.Stream {
	sub, _ := fs.Sub(files, "migrations") // a valid path, so never an error
	return migrate.Stream{Name: StreamName, Files: sub}
}

// Held are the stacks columns that hold other domains' rows: a stack's
// account, its space within that account, and the worker pool and the VCS
// integration it names.
func Held() []integrity.Held {
	return []integrity.Held{
		{Entity: "account", Table: "stacks", Columns: []string{"account_id"}},
		{Entity: "space", Table: "stacks", Columns: []string{"account_id", "space_id"}},
		{Entity: "worker_pool", Table: "stacks", Columns: []string{"account_id", "worker_pool_id"}},
		{Entity: "vcs_integration", Table: "stacks", Columns: []string{"account_id", "vcs_integration_id"}},
	}
}

// Keys are the stacks domain's rows other domains hold: a stack, by its
// account and ULID.
func Keys() []integrity.Key {
	return []integrity.Key{
		{Entity: "stack", Table: "stacks", Columns: []string{"account_id", "id"}},
	}
}

// DB is the pool the store queries, and begins a transaction on for a
// write of several statements that its caller has not.
type DB interface {
	tx.Querier
	tx.Beginner
}

// Store keeps stacks in PostgreSQL. Every method joins the transaction ctx
// carries.
type Store struct{ db DB }

// New returns the store on db.
func New(db DB) *Store { return &Store{db: db} }

var _ stack.Store = (*Store)(nil)

// columns are a stack's columns as scan reads them, over stacks s. Hooks
// read as one JSON object of each phase's commands in order, and labels
// in order, so one row holds the whole stack.
const columns = `s.account_id, s.id, s.slug, s.space_id, s.name, s.description, s.repository,
	s.repository_url, s.branch, s.provider, s.namespace, s.project_root,
	s.additional_project_globs, s.git_sparse_checkout_paths, s.runner_image, s.worker_pool_id,
	s.vcs_integration_id, s.vcs_detached, s.vendor, s.vendor_config, s.terraform_version, s.autodeploy,
	s.autoretry, s.protect_from_deletion, s.disabled, s.local_preview_enabled,
	s.github_action_deploy, s.enable_sensitive_output_upload,
	s.enable_well_known_secret_masking, s.skip_vendor_binary_download, s.oidc_audiences,
	s.manages_state, s.locked_at,
	s.lock_holder, s.locked_by, s.lock_note, s.created_at, s.version, s.tracked_branch_head,
	s.tracked_commit, s.tracked_commit_set_by, s.state, s.blocked, s.deleting,
	(SELECT coalesce(jsonb_object_agg(phase, commands), '{}') FROM (
		SELECT h.phase, jsonb_agg(h.command ORDER BY h.position) AS commands FROM stack_hooks h
		WHERE h.account_id = s.account_id AND h.stack_id = s.id GROUP BY h.phase) AS p),
	ARRAY(SELECT l.label FROM stack_labels l
		WHERE l.account_id = s.account_id AND l.stack_id = s.id ORDER BY l.label)`

// scan reads columns, then into extra.
func scan(row pgx.Row, extra ...any) (stack.Stack, error) {
	var (
		st                     stack.Stack
		config, hooks          []byte
		head, commit           []byte
		lockedAt               *time.Time
		holder, lockedBy, note *string
	)
	err := row.Scan(append([]any{
		&st.Account, &st.ID, &st.Slug, &st.Space, &st.Name, &st.Description, &st.Repository,
		&st.RepositoryURL, &st.Branch, &st.Provider, &st.Namespace, &st.ProjectRoot,
		&st.AdditionalProjectGlobs, &st.GitSparseCheckoutPaths, &st.RunnerImage, &st.WorkerPool,
		&st.VCSIntegration, &st.VCSDetached, &st.Vendor, &config, &st.TerraformVersion,
		&st.Autodeploy, &st.Autoretry, &st.ProtectFromDeletion, &st.Disabled,
		&st.LocalPreviewEnabled, &st.GithubActionDeploy, &st.EnableSensitiveOutputUpload,
		&st.EnableWellKnownSecretMasking, &st.SkipVendorBinaryDownload, &st.OIDCAudiences,
		&st.ManagesState, &lockedAt,
		&holder, &lockedBy, &note, &st.CreatedAt, &st.Version, &head, &commit,
		&st.TrackedCommitSetBy, &st.State, &st.Blocked, &st.Deleting, &hooks, &st.Labels,
	}, extra...)...)
	if err != nil {
		return stack.Stack{}, err //nolint:wrapcheck // callers name the read
	}
	if st.Description != nil {
		st.Stack.Description = *st.Description
	}
	for _, c := range []struct {
		doc []byte
		to  **stacksapi.Commit
	}{{head, &st.TrackedBranchHead}, {commit, &st.TrackedCommit}} {
		if c.doc != nil {
			if err := json.Unmarshal(c.doc, c.to); err != nil {
				return stack.Stack{}, fmt.Errorf("stacks: tracked commit of %s: %w", st.Slug, err)
			}
		}
	}
	st.VendorConfig = config
	st.ExternalStateAccess = stack.ExternalAccess(st.Vendor, config)
	if err := json.Unmarshal(hooks, &st.Hooks); err != nil {
		return stack.Stack{}, fmt.Errorf("stacks: hooks of %s: %w", st.Slug, err)
	}
	if holder != nil {
		st.Lock = &stacksapi.Lock{Holder: *holder, At: *lockedAt}
		if lockedBy != nil {
			st.Lock.By = *lockedBy
		}
		if note != nil {
			st.Lock.Note = *note
		}
	}
	return st, nil
}

// Get reads acct's stack id.
func (s *Store) Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error) {
	st, err := scanRef(acct, tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+refColumns+` FROM stacks
		WHERE account_id = $1 AND id = $2`, acct, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return stacksapi.Stack{}, fmt.Errorf("%w: stack %s", stacksapi.ErrNotFound, id)
	case err != nil:
		return stacksapi.Stack{}, fmt.Errorf("stacks: read stack %s: %w", id, sql.Unavailable(err))
	}
	return st, nil
}

// refColumns are a stacksapi.Stack's columns as scanRef reads them.
const refColumns = `id, slug, name, space_id, coalesce(description, '')`

// scanRef reads refColumns of acct's stack.
func scanRef(acct kernel.AccountID, row pgx.Row) (stacksapi.Stack, error) {
	st := stacksapi.Stack{Account: acct}
	err := row.Scan(&st.ID, &st.Slug, &st.Name, &st.Space, &st.Description)
	return st, err //nolint:wrapcheck // callers name the read
}

// refs lists the stacks rows holds, closing rows.
func refs(acct kernel.AccountID, rows pgx.Rows) ([]stacksapi.Stack, error) {
	//nolint:wrapcheck // callers name the read
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (stacksapi.Stack, error) {
		return scanRef(acct, row)
	})
}

// ByIDs reads those of acct's stacks ids that it has, keyed by ID.
func (s *Store) ByIDs(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID]stacksapi.Stack, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+refColumns+` FROM stacks
		WHERE account_id = $1 AND id = ANY($2)`, acct, ids)
	if err != nil {
		return nil, fmt.Errorf("stacks: read stacks: %w", sql.Unavailable(err))
	}
	all, err := refs(acct, rows)
	if err != nil {
		return nil, fmt.Errorf("stacks: read stacks: %w", sql.Unavailable(err))
	}
	out := make(map[kernel.ULID]stacksapi.Stack, len(all))
	for _, st := range all {
		out[st.ID] = st
	}
	return out, nil
}

// Read reads acct's stack id whole.
func (s *Store) Read(ctx context.Context, acct kernel.AccountID, id kernel.ULID, lock bool) (stack.Stack, error) {
	return s.one(ctx, "s.id = $2", acct, id, lock)
}

// ReadAll reads those of acct's stacks ids that it has whole, keyed by ID.
func (s *Store) ReadAll(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID]stack.Stack, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+columns+` FROM stacks s
		WHERE s.account_id = $1 AND s.id = ANY($2)`, acct, ids)
	if err != nil {
		return nil, fmt.Errorf("stacks: read whole stacks: %w", sql.Unavailable(err))
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (stack.Stack, error) { return scan(row) })
	if err != nil {
		return nil, fmt.Errorf("stacks: read whole stacks: %w", sql.Unavailable(err))
	}
	out := make(map[kernel.ULID]stack.Stack, len(all))
	for _, st := range all {
		out[st.ID] = st
	}
	return out, nil
}

// TryReadForRun locks only an immediately available assignment target.
func (s *Store) TryReadForRun(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stack.Stack, bool, error) {
	st, err := scan(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+columns+` FROM stacks s
		WHERE s.account_id=$1 AND s.id=$2 FOR UPDATE OF s SKIP LOCKED`, acct, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return stack.Stack{}, false, nil
	}
	if err != nil {
		return stack.Stack{}, false, fmt.Errorf("stacks: fence assignment target %s: %w", id, sql.Unavailable(err))
	}
	return st, true, nil
}

// BySlug reads acct's stack slug whole.
func (s *Store) BySlug(ctx context.Context, acct kernel.AccountID, slug string, lock bool) (stack.Stack, error) {
	return s.one(ctx, "s.slug = $2", acct, slug, lock)
}

func (s *Store) one(ctx context.Context, where string, acct kernel.AccountID, key any, lock bool) (stack.Stack, error) {
	q := `SELECT ` + columns + ` FROM stacks s WHERE s.account_id = $1 AND ` + where
	if lock {
		q += ` FOR UPDATE OF s`
	}
	st, err := scan(tx.Q(ctx, s.db).QueryRow(ctx, q, acct, key))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return stack.Stack{}, fmt.Errorf("%w: stack %v", stacksapi.ErrNotFound, key)
	case err != nil:
		return stack.Stack{}, fmt.Errorf("stacks: read stack %v: %w", key, sql.Unavailable(err))
	}
	return st, nil
}

// ByRepository lists acct's stacks that track branch of repository
// through integration.
func (s *Store) ByRepository(ctx context.Context, acct kernel.AccountID, integration *kernel.ULID, repository, branch string) ([]stacksapi.Stack, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+refColumns+` FROM stacks
		WHERE account_id = $1 AND repository = $2 AND branch = $3
			AND vcs_integration_id IS NOT DISTINCT FROM $4
		ORDER BY slug`, acct, repository, branch, integration)
	if err != nil {
		return nil, fmt.Errorf("stacks: list stacks of %s: %w", repository, sql.Unavailable(err))
	}
	out, err := refs(acct, rows)
	if err != nil {
		return nil, fmt.Errorf("stacks: list stacks of %s: %w", repository, sql.Unavailable(err))
	}
	return out, nil
}

// Hold takes FOR KEY SHARE on acct's stack id in the context's
// transaction, the lock PostgreSQL's own key check takes: a move or
// delete, which locks the row FOR UPDATE before asking its guards, waits
// for the holder to commit and then sees what it wrote.
//
// ref: decision 0004
func (s *Store) Hold(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error {
	var got kernel.ULID
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT id FROM stacks
		WHERE account_id = $1 AND id = $2 FOR KEY SHARE`, acct, id).Scan(&got)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("%w: stack %s", stacksapi.ErrNotFound, id)
	case err != nil:
		return fmt.Errorf("stacks: hold stack %s: %w", id, sql.Unavailable(err))
	}
	return nil
}

// SetRunState writes acct's stack id's state and blocked. The update
// changes no key, so its FOR NO KEY UPDATE lock never waits on a Hold's
// FOR KEY SHARE.
func (s *Store) SetRunState(ctx context.Context, acct kernel.AccountID, id kernel.ULID, state kernel.StackState, blocked bool) error {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE stacks SET state = $3, blocked = $4, updated_at = clock_timestamp()
		WHERE account_id = $1 AND id = $2`, acct, id, state, blocked)
	switch {
	case err != nil:
		return fmt.Errorf("stacks: set run state of %s: %w", id, sql.Unavailable(err))
	case tag.RowsAffected() == 0:
		return fmt.Errorf("%w: stack %s", stacksapi.ErrNotFound, id)
	}
	return nil
}

// SetDeleting marks acct's stack id deleting, or clears the mark. The
// update changes no version, as SetRunState's does not.
func (s *Store) SetDeleting(ctx context.Context, acct kernel.AccountID, id kernel.ULID, on bool) error {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE stacks SET deleting = $3, updated_at = clock_timestamp()
		WHERE account_id = $1 AND id = $2`, acct, id, on)
	switch {
	case err != nil:
		return fmt.Errorf("stacks: set deleting of %s: %w", id, sql.Unavailable(err))
	case tag.RowsAffected() == 0:
		return fmt.Errorf("%w: stack %s", stacksapi.ErrNotFound, id)
	}
	return nil
}

// Find lists acct's stacks in spaces that carry any of labels, by slug.
func (s *Store) Find(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID, labels []string) ([]stacksapi.Stack, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+refColumns+` FROM stacks s
		WHERE s.account_id = $1 AND s.space_id = ANY($2) AND EXISTS (
			SELECT 1 FROM stack_labels l
			WHERE l.account_id = s.account_id AND l.stack_id = s.id AND l.label = ANY($3))
		ORDER BY s.slug`, acct, spaces, labels)
	if err != nil {
		return nil, fmt.Errorf("stacks: find stacks by label: %w", sql.Unavailable(err))
	}
	out, err := refs(acct, rows)
	if err != nil {
		return nil, fmt.Errorf("stacks: find stacks by label: %w", sql.Unavailable(err))
	}
	return out, nil
}

// InSpaces lists acct's stacks in spaces, by slug.
func (s *Store) InSpaces(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID) ([]stacksapi.Stack, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+refColumns+` FROM stacks
		WHERE account_id = $1 AND space_id = ANY($2)
		ORDER BY slug`, acct, spaces)
	if err != nil {
		return nil, fmt.Errorf("stacks: read stacks in spaces: %w", sql.Unavailable(err))
	}
	out, err := refs(acct, rows)
	if err != nil {
		return nil, fmt.Errorf("stacks: read stacks in spaces: %w", sql.Unavailable(err))
	}
	return out, nil
}

// Labels reads the labels of acct's stacks ids, sorted, keyed by ID; a
// stack with none is left out.
func (s *Store) Labels(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID][]string, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT stack_id, label FROM stack_labels
		WHERE account_id = $1 AND stack_id = ANY($2)
		ORDER BY stack_id, label COLLATE "C"`, acct, ids)
	if err != nil {
		return nil, fmt.Errorf("stacks: read stack labels: %w", sql.Unavailable(err))
	}
	defer rows.Close()
	out := map[kernel.ULID][]string{}
	for rows.Next() {
		var id kernel.ULID
		var label string
		if err := rows.Scan(&id, &label); err != nil {
			return nil, fmt.Errorf("stacks: read stack labels: %w", sql.Unavailable(err))
		}
		out[id] = append(out[id], label)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("stacks: read stack labels: %w", sql.Unavailable(err))
	}
	return out, nil
}

// SetTracked sets acct's stack id's branch head and tracked commit,
// leaving either unchanged when nil, and its version as it is.
func (s *Store) SetTracked(ctx context.Context, acct kernel.AccountID, id kernel.ULID, head, commit *stacksapi.Commit, setBy string) error {
	docs := make([][]byte, 2)
	for i, c := range []*stacksapi.Commit{head, commit} {
		if c != nil {
			var err error
			if docs[i], err = json.Marshal(c); err != nil {
				return fmt.Errorf("stacks: encode tracked commit of %s: %w", id, err)
			}
		}
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE stacks SET
			updated_at = clock_timestamp(),
			tracked_branch_head = coalesce($3, tracked_branch_head),
			tracked_commit = coalesce($4, tracked_commit),
			tracked_commit_set_by = CASE WHEN $4::jsonb IS NULL THEN tracked_commit_set_by ELSE $5 END
		WHERE account_id = $1 AND id = $2`, acct, id, docs[0], docs[1], setBy)
	switch {
	case err != nil:
		return fmt.Errorf("stacks: set tracked commit of %s: %w", id, sql.Unavailable(err))
	case tag.RowsAffected() == 0:
		return fmt.Errorf("%w: stack %s", stacksapi.ErrNotFound, id)
	}
	return nil
}

// DetachVCS detaches acct's stacks bound to integration, leaving their
// versions as they are.
func (s *Store) DetachVCS(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE stacks SET vcs_detached = true, updated_at = clock_timestamp(),
			vcs_integration_id = NULL
		WHERE account_id = $1 AND vcs_integration_id = $2`, acct, integration)
	if err != nil {
		return fmt.Errorf(
			"stacks: detach VCS integration %s: %w",
			integration,
			sql.Unavailable(err),
		)
	}
	return nil
}

// ReserveID takes the transaction's lock on acct's ID slug, which a
// stack's and a module's create take, and reports whether a stack holds
// it.
func (s *Store) ReserveID(ctx context.Context, acct kernel.AccountID, slug string) (bool, error) {
	q := tx.Q(ctx, s.db)
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('stack_module_ids'),
		hashtext($1::text || '/' || $2::text))`, acct, slug); err != nil {
		return false, fmt.Errorf("stacks: lock the ID %s: %w", slug, sql.Unavailable(err))
	}
	var taken bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT FROM stacks
		WHERE account_id = $1 AND slug = $2)`, acct, slug).Scan(&taken); err != nil {
		return false, fmt.Errorf("stacks: read the ID %s: %w", slug, sql.Unavailable(err))
	}
	return taken, nil
}

// Create writes a new stack with its hooks and labels.
func (s *Store) Create(ctx context.Context, st stack.Stack) error {
	//nolint:wrapcheck // each statement in the transaction names itself
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO stacks (account_id, id, slug, space_id,
				name, created_at, manages_state, repository, branch, provider, vendor, version)
			VALUES ($1, $2, $3, $4, $5, $6, $7, '', '', '', '', $8)`,
			st.Account, st.ID, st.Slug, st.Space, st.Name, st.CreatedAt, st.ManagesState, st.Version)
		if err != nil {
			return writeError(st, err)
		}
		return s.write(ctx, st)
	})
}

// Write replaces the stack's settings, hooks, labels, slug and lock.
func (s *Store) Write(ctx context.Context, st stack.Stack) error {
	//nolint:wrapcheck // each statement in the transaction names itself
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		return s.write(ctx, st)
	})
}

func (s *Store) write(ctx context.Context, st stack.Stack) error {
	q := tx.Q(ctx, s.db)
	var lockedAt *time.Time
	var holder, by, note *string
	if st.Lock != nil {
		lockedAt = &st.Lock.At
		holder, by, note = &st.Lock.Holder, &st.Lock.By, &st.Lock.Note
	}
	config := []byte(st.VendorConfig)
	if len(config) == 0 {
		config = []byte(`{}`)
	}
	audiences := st.OIDCAudiences
	if audiences == nil {
		audiences = []string{}
	}
	tag, err := q.Exec(ctx, `UPDATE stacks SET slug = $3, space_id = $4, name = $5,
			description = $6, repository = $7, repository_url = $8, branch = $9, provider = $10,
			namespace = $11, project_root = $12, additional_project_globs = $13,
			git_sparse_checkout_paths = $14, runner_image = $15, worker_pool_id = $16,
			vcs_integration_id = $17, vendor = $18, vendor_config = $19, terraform_version = $20,
			autodeploy = $21, autoretry = $22, protect_from_deletion = $23, disabled = $24,
			local_preview_enabled = $25, github_action_deploy = $26,
			enable_sensitive_output_upload = $27, enable_well_known_secret_masking = $28,
			skip_vendor_binary_download = $29, locked_at = $30, lock_holder = $31, locked_by = $32,
			lock_note = $33, version = $34, vcs_detached = $35, oidc_audiences = $36,
			updated_at = clock_timestamp()
		WHERE account_id = $1 AND id = $2`,
		st.Account, st.ID, st.Slug, st.Space, st.Name, st.Description, st.Repository,
		st.RepositoryURL, st.Branch, st.Provider, st.Namespace, st.ProjectRoot,
		st.AdditionalProjectGlobs, st.GitSparseCheckoutPaths, st.RunnerImage, st.WorkerPool,
		st.VCSIntegration, st.Vendor, config, st.TerraformVersion, st.Autodeploy, st.Autoretry,
		st.ProtectFromDeletion, st.Disabled, st.LocalPreviewEnabled, st.GithubActionDeploy,
		st.EnableSensitiveOutputUpload, st.EnableWellKnownSecretMasking,
		st.SkipVendorBinaryDownload, lockedAt, holder, by, note, st.Version, st.VCSDetached,
		audiences)
	switch {
	case err != nil:
		return writeError(st, err)
	case tag.RowsAffected() == 0:
		return fmt.Errorf("%w: stack %s", stacksapi.ErrNotFound, st.ID)
	}
	var phases, commands []string
	var positions []int32
	for phase, cmds := range st.Hooks {
		for i, c := range cmds {
			phases, positions, commands = append(
				phases,
				phase,
			), append(
				positions,
				int32(i),
			), //nolint:gosec // a request's hooks are far fewer
				append(
					commands,
					c,
				)
		}
	}
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM stack_hooks WHERE account_id = $1 AND stack_id = $2`, nil},
		{
			`INSERT INTO stack_hooks (account_id, stack_id, phase, position, command)
			SELECT $1, $2, * FROM unnest($3::text[], $4::integer[], $5::text[])`,
			[]any{phases, positions, commands},
		},
		{`DELETE FROM stack_labels WHERE account_id = $1 AND stack_id = $2`, nil},
		{`INSERT INTO stack_labels (account_id, stack_id, label)
			SELECT $1, $2, unnest($3::text[])`, []any{st.Labels}},
	} {
		if _, err := q.Exec(
			ctx,
			stmt.sql,
			append([]any{st.Account, st.ID}, stmt.args...)...); err != nil {
			return fmt.Errorf("stacks: write stack %s: %w", st.Slug, sql.Unavailable(err))
		}
	}
	return nil
}

// writeError names a failed write of st, a *stack.SlugTaken when another
// stack of its account holds its slug.
func writeError(st stack.Stack, err error) error {
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == "23505" {
		return &stack.SlugTaken{Slug: st.Slug}
	}
	return fmt.Errorf("stacks: write stack %s: %w", st.Slug, sql.Unavailable(err))
}

// Delete deletes acct's stack id, its hooks, labels and stars with it.
func (s *Store) Delete(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM stacks WHERE account_id = $1 AND id = $2`,
		acct, id); err != nil {
		return fmt.Errorf("stacks: delete stack %s: %w", id, sql.Unavailable(err))
	}
	return nil
}

// Purge deletes up to batch of the deleted account acct's stacks, with
// their hooks, labels and stars, in one statement, and reports whether
// none is left. Each call commits on its own unless ctx carries a
// transaction, so a purge stopped between calls keeps what it deleted and
// resumes from there.
func (s *Store) Purge(ctx context.Context, acct kernel.AccountID, batch int) (bool, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM stacks WHERE account_id = $1 AND id IN (
		SELECT id FROM stacks WHERE account_id = $1 LIMIT $2)`, acct, batch)
	if err != nil {
		return false, fmt.Errorf("stacks: purge account %s: %w", acct, sql.Unavailable(err))
	}
	return tag.RowsAffected() < int64(batch), nil
}

// SetStar stars or unstars acct's stack id for actor.
func (s *Store) SetStar(ctx context.Context, acct kernel.AccountID, id kernel.ULID, actor stack.Actor, on bool) error {
	q := `DELETE FROM stack_stars
		WHERE account_id = $1 AND stack_id = $2 AND actor_kind = $3 AND actor_id = $4`
	if on {
		q = `INSERT INTO stack_stars (account_id, stack_id, actor_kind, actor_id)
			VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, q, acct, id, string(actor.Kind), actor.ID); err != nil {
		return fmt.Errorf("stacks: star stack %s: %w", id, sql.Unavailable(err))
	}
	return nil
}

// Starred is which of acct's stacks ids actor has starred.
func (s *Store) Starred(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID, actor stack.Actor) (map[kernel.ULID]bool, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT stack_id FROM stack_stars
		WHERE account_id = $1 AND stack_id = ANY($2) AND actor_kind = $3 AND actor_id = $4`,
		acct, ids, string(actor.Kind), actor.ID)
	if err != nil {
		return nil, fmt.Errorf("stacks: read stars: %w", sql.Unavailable(err))
	}
	starred, err := pgx.CollectRows(rows, pgx.RowTo[kernel.ULID])
	if err != nil {
		return nil, fmt.Errorf("stacks: read stars: %w", sql.Unavailable(err))
	}
	out := make(map[kernel.ULID]bool, len(starred))
	for _, id := range starred {
		out[id] = true
	}
	return out, nil
}

// PoolInUse lists acct's stacks that name the worker pool id, by slug.
func (s *Store) PoolInUse(ctx context.Context, acct kernel.AccountID, id kernel.ULID) ([]workersapi.PoolUse, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT slug, space_id FROM stacks
		WHERE account_id = $1 AND worker_pool_id = $2 ORDER BY slug`, acct, id)
	if err != nil {
		return nil, fmt.Errorf(
			"stacks: read stacks of worker pool %s: %w",
			id,
			sql.Unavailable(err),
		)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (workersapi.PoolUse, error) {
		var u workersapi.PoolUse
		return u, r.Scan(&u.Stack, &u.Space)
	})
	if err != nil {
		return nil, fmt.Errorf(
			"stacks: read stacks of worker pool %s: %w",
			id,
			sql.Unavailable(err),
		)
	}
	return out, nil
}

// SpaceInUse reports whether a stack of acct lives in space.
func (s *Store) SpaceInUse(ctx context.Context, acct kernel.AccountID, space kernel.ULID) (bool, error) {
	var used bool
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM stacks
		WHERE account_id = $1 AND space_id = $2)`, acct, space).Scan(&used); err != nil {
		return false, fmt.Errorf("stacks: read stacks in space %s: %w", space, sql.Unavailable(err))
	}
	return used, nil
}

// stackColumn is the SQL of each of stack.Fields. The account's space
// tree belongs to the access domain, so space reads it from the scope
// rather than from a table this domain does not own.
var stackColumn = map[string]sqlsearch.Column{
	"id":          {Expr: "s.slug", Cast: "text", Text: true},
	"name":        {Expr: "s.name", Cast: "text", Text: true},
	"description": {Expr: "s.description", Text: true},
	"label": {
		Expr: `ARRAY(SELECT l.label FROM stack_labels l
			WHERE l.account_id = s.account_id AND l.stack_id = s.id)`,
		Many: true, Text: true,
	},
	"space":       {Expr: "s.space_id", SpaceTree: true},
	"repository":  {Expr: "s.repository", Cast: "text", Text: true},
	"branch":      {Expr: "s.branch", Cast: "text"},
	"projectRoot": {Expr: "s.project_root"},
	"provider":    {Expr: "s.provider"},
	"vendor":      {Expr: "s.vendor"},
	"autodeploy":  {Expr: "s.autodeploy"},
	"disabled":    {Expr: "s.disabled"},
	"locked":      {Expr: "(s.locked_at IS NOT NULL)"},
	"starred":     {Expr: "(star.stack_id IS NOT NULL)"},
	"createdAt":   {Expr: "s.created_at", Cast: "timestamptz"},
	"state":       {Expr: "s.state", Cast: "text"},
}

// stackSearch is the stacks table as stack.Fields search it. The caller's
// star joins every query, $2 and $3 naming the caller, and its key holds
// one star per caller and stack, so the join never repeats a stack.
var stackSearch = func() sqlsearch.Entity {
	e := sqlsearch.Entity{
		List: "stacks",
		From: `stacks s LEFT JOIN stack_stars star ON star.account_id = s.account_id
			AND star.stack_id = s.id AND star.actor_kind = $2 AND star.actor_id = $3`,
		Select: columns, Space: "s.space_id", ID: "s.slug",
		Order: []search.Order{{Field: "id"}},
	}
	for _, f := range stack.Fields {
		c := stackColumn[f.Name]
		c.Field = f
		e.Columns = append(e.Columns, c)
	}
	return e
}()

// searchScope is scope as the search of acct's stacks reads it.
func searchScope(acct kernel.AccountID, scope stack.Scope) sqlsearch.Scope {
	spaces := make([]sqlsearch.SpaceNode, len(scope.Spaces))
	for i, n := range scope.Spaces {
		spaces[i] = sqlsearch.SpaceNode{Space: n.ID, Parent: n.Parent, ID: n.Slug, Display: n.Name}
	}
	out := sqlsearch.Scope{
		Where:     "s.account_id = $1",
		Args:      []any{acct, string(scope.Actor.Kind), scope.Actor.ID},
		Reachable: scope.Reachable,
		Spaces:    spaces,
	}
	if scope.Stacks != nil {
		out.Args = append(out.Args, scope.Stacks)
		out.Where += fmt.Sprintf(" AND s.id = ANY($%d::uuid[])", len(out.Args))
	}
	if u := scope.Use; u != nil {
		providers := append([]string{u.Provider}, u.Aliases...)
		out.Args = append(out.Args, u.Integration, u.Default, providers)
		n := len(out.Args)
		out.Where += fmt.Sprintf(" AND (s.vcs_integration_id = $%d OR ($%d AND "+
			"s.vcs_integration_id IS NULL AND s.provider = ANY($%d::text[])))", n-2, n-1, n)
	}
	return out
}

// Search reads a page of acct's stacks in the scope that in keeps.
func (s *Store) Search(ctx context.Context, acct kernel.AccountID, in search.Input, scope stack.Scope) (search.Result[stack.Stack], error) {
	out, err := sqlsearch.Find(
		ctx,
		tx.Q(ctx, s.db),
		stackSearch,
		searchScope(acct, scope),
		in,
		scan,
	)
	if err != nil {
		return out, fmt.Errorf("stacks: %w", err)
	}
	return out, nil
}

// integrationUsers is the stacks that use an integration and the modules the
// scope hands in, as stack.Fields search them in one order, so one cursor
// pages through both. The modules arrive as $7, a JSON array, because
// their rows belong to the registry, which this domain does not read; a
// module answers NULL for state and vendor and false for autodeploy,
// locked and starred, which it lacks. $1 to $6 are integrationUsersScope's.
// Stack and module slugs are unique only within their kind, so the
// tie-breaker marks a module's.
var integrationUsers = func() sqlsearch.Entity {
	e := sqlsearch.Entity{
		List: "integration-users",
		From: `(SELECT s.slug, s.name, s.space_id, false AS is_module, s.description,
				ARRAY(SELECT l.label FROM stack_labels l
					WHERE l.account_id = s.account_id AND l.stack_id = s.id) AS labels,
				s.repository, s.branch, s.project_root, s.provider, s.vendor, s.autodeploy,
				s.disabled, (s.locked_at IS NOT NULL) AS locked,
				(star.stack_id IS NOT NULL) AS starred, s.created_at, s.state
			FROM stacks s LEFT JOIN stack_stars star ON star.account_id = s.account_id
				AND star.stack_id = s.id AND star.actor_kind = $2 AND star.actor_id = $3
			WHERE s.account_id = $1 AND (s.vcs_integration_id = $4 OR ($5 AND
				s.vcs_integration_id IS NULL AND s.provider = ANY($6::text[])))
			UNION ALL
			SELECT m.slug, m.name, m."spaceId", true, m.description, m.labels,
				m.repository, m.branch, m."projectRoot", m.provider, NULL::text, false,
				m.disabled, false, false, m."createdAt", NULL::text
			FROM jsonb_to_recordset($7::jsonb) AS m(slug text, name text, "spaceId" uuid,
				description text, labels text[], repository text, branch text,
				"projectRoot" text, provider text, disabled boolean, "createdAt" timestamptz)
		) u`,
		Select: "u.slug, u.name, u.space_id, u.is_module", Space: "u.space_id",
		ID:    "(u.slug || CASE WHEN u.is_module THEN ' module' ELSE '' END)",
		Order: []search.Order{{Field: "id"}},
	}
	for _, f := range stack.Fields {
		c := stackColumn[f.Name]
		c.Expr, c.Field = "u."+integrationUserColumn[f.Name], f
		e.Columns = append(e.Columns, c)
	}
	return e
}()

// integrationUserColumn is integrationUsers's column of each of stack.Fields.
var integrationUserColumn = map[string]string{
	"id": "slug", "name": "name", "description": "description", "label": "labels",
	"space": "space_id", "repository": "repository", "branch": "branch",
	"projectRoot": "project_root", "provider": "provider", "vendor": "vendor",
	"autodeploy": "autodeploy", "disabled": "disabled", "locked": "locked",
	"starred": "starred", "createdAt": "created_at", "state": "state",
}

// moduleRow is a stacksapi.ModuleUser as integrationUsers's $7 reads it.
type moduleRow struct {
	Slug        string    `json:"slug"`
	Name        string    `json:"name"`
	Space       string    `json:"spaceId"`
	Description *string   `json:"description"`
	Labels      []string  `json:"labels"`
	Repository  string    `json:"repository"`
	Branch      string    `json:"branch"`
	ProjectRoot *string   `json:"projectRoot"`
	Provider    string    `json:"provider"`
	Disabled    bool      `json:"disabled"`
	CreatedAt   time.Time `json:"createdAt"`
}

// integrationUsersScope is scope as integrationUsers reads it: $1 to $3 as searchScope's,
// $4 to $6 the integration, whether it is its providers' default and
// those providers, and $7 the modules.
func integrationUsersScope(acct kernel.AccountID, scope stack.Scope) (sqlsearch.Scope, error) {
	out := searchScope(acct, stack.Scope{
		Reachable: scope.Reachable, Spaces: scope.Spaces, Actor: scope.Actor,
	})
	u := scope.Use
	rows := make([]moduleRow, len(u.Modules))
	for i, m := range u.Modules {
		rows[i] = moduleRow{
			Slug: m.Slug, Name: m.Name, Space: m.Space.UUID(), Description: m.Description,
			Labels: m.Labels, Repository: m.Repository, Branch: m.Branch,
			ProjectRoot: m.ProjectRoot, Provider: m.Provider, Disabled: m.Disabled,
			CreatedAt: m.CreatedAt,
		}
		if rows[i].Labels == nil {
			rows[i].Labels = []string{}
		}
	}
	modules, err := json.Marshal(rows)
	if err != nil {
		return sqlsearch.Scope{}, fmt.Errorf("stacks: encode the integration's modules: %w", err)
	}
	out.Where = ""
	out.Args = append(out.Args, u.Integration, u.Default,
		append([]string{u.Provider}, u.Aliases...), string(modules))
	return out, nil
}

// SearchIntegrationUsers reads a page of acct's stacks that use scope.Use, and of
// its modules, in the scope's reachable spaces.
func (s *Store) SearchIntegrationUsers(ctx context.Context, acct kernel.AccountID, in search.Input, scope stack.Scope) (search.Result[stacksapi.User], error) {
	sc, err := integrationUsersScope(acct, scope)
	if err != nil {
		return search.Result[stacksapi.User]{}, err
	}
	out, err := sqlsearch.Find(ctx, tx.Q(ctx, s.db), integrationUsers, sc, in,
		func(row pgx.Row, extra ...any) (stacksapi.User, error) {
			u := stacksapi.User{}
			err := row.Scan(append([]any{&u.Slug, &u.Name, &u.Space, &u.IsModule}, extra...)...)
			return u, err //nolint:wrapcheck // Find names the read
		})
	if err != nil {
		return out, fmt.Errorf("stacks: %w", err)
	}
	return out, nil
}

// Suggest lists the values acct's stacks in the scope that in keeps hold.
func (s *Store) Suggest(ctx context.Context, acct kernel.AccountID, in search.SuggestionsInput, scope stack.Scope) (search.Suggestions, error) {
	out, err := sqlsearch.Suggest(ctx, tx.Q(ctx, s.db), stackSearch, searchScope(acct, scope), in)
	if err != nil {
		return out, fmt.Errorf("stacks: %w", err)
	}
	return out, nil
}
