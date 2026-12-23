package pg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

var _ version.Store = (*Store)(nil)

// commitJSON is a version's commit as module_versions.commit keeps it.
type commitJSON struct {
	Hash        string    `json:"hash"`
	Tag         string    `json:"tag,omitempty"`
	URL         string    `json:"url"`
	Message     string    `json:"message"`
	AuthorName  string    `json:"authorName"`
	AuthorLogin *string   `json:"authorLogin,omitempty"`
	Timestamp   time.Time `json:"timestamp"`
}

func toCommitJSON(c registryapi.Commit) commitJSON {
	return commitJSON{
		Hash: c.Hash, Tag: c.Tag, URL: c.URL, Message: c.Message, AuthorName: c.AuthorName,
		AuthorLogin: c.AuthorLogin, Timestamp: c.Timestamp,
	}
}

func (c commitJSON) commit() registryapi.Commit {
	return registryapi.Commit{
		Hash: c.Hash, Tag: c.Tag, URL: c.URL, Message: c.Message, AuthorName: c.AuthorName,
		AuthorLogin: c.AuthorLogin, Timestamp: c.Timestamp,
	}
}

// versionColumns are a version's columns as scanVersion reads them, over
// module_versions v.
const versionColumns = `v.account_id, v.module_id, v.id, v.number, v.state, v.commit,
	v.triggered_by, v.archive_key, v.archive_sha256, v.archive_size, v.metadata, v.notes, v.yanked_at, v.yanked_by, v.yank_note,
	v.created_at, v.test_count, v.version_count, v.last_pulled_at, v.parse_run_id,
	v.parse_failed`

// scanVersion reads versionColumns, then extra.
func scanVersion(row pgx.Row, extra ...any) (version.Version, error) {
	var (
		v            version.Version
		number       string
		state        string
		commit       commitJSON
		by, key, sum *string
		size         *int64
		yankedBy     *string
	)
	if err := row.Scan(append([]any{
		&v.Account, &v.Module, &v.ID, &number, &state, &commit, &by, &key, &sum, &size, &v.Metadata, &v.Notes,
		&v.YankedAt, &yankedBy, &v.YankNote, &v.CreatedAt, &v.TestCount, &v.VersionCount, &v.LastPulledAt, &v.ParseRun,
		&v.ParseFailed,
	}, extra...)...); err != nil {
		return version.Version{}, err //nolint:wrapcheck // callers name the read
	}
	n, err := version.Parse(number)
	if err != nil {
		return version.Version{}, fmt.Errorf("registry: version %s holds number %q: %w", v.ID, number, err)
	}
	v.Number, v.State, v.Commit = n, version.State(state), commit.commit()
	v.TriggeredBy, v.ArchiveKey, v.ArchiveSHA256 = deref(by), deref(key), deref(sum)
	v.YankedBy = deref(yankedBy)
	if size != nil {
		v.ArchiveSize = *size
	}
	return v, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// CreateVersion writes v. The insert does nothing where the partial
// unique index holds v's number, so the transaction it joins stays
// usable and the holder is read in it.
func (s *Store) CreateVersion(ctx context.Context, v version.Version) error {
	by := &v.TriggeredBy
	if v.TriggeredBy == "" {
		by = nil
	}
	sealed, err := s.sealTestCases(ctx, v)
	if err != nil {
		return err
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO module_versions (account_id, module_id, id,
			number, number_order, state, commit, triggered_by, created_at, test_cases_sealed, test_count, version_count,
			parse_run_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		ON CONFLICT (account_id, module_id, number) WHERE state IN ('PENDING', 'ACTIVE') DO NOTHING`,
		v.Account, v.Module, v.ID, v.Number.String(), v.Number.Order(), string(v.State),
		toCommitJSON(v.Commit), by, v.CreatedAt, sealed, v.TestCount, v.VersionCount, v.ParseRun)
	if err != nil {
		return fmt.Errorf("registry: write version %s: %w", v.Number, sql.Unavailable(err))
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	held, err := s.holder(ctx, v.Account, v.Module, v.Number)
	if err != nil {
		return err
	}
	return &version.InUseError{Held: held}
}

// holder reads the PENDING or ACTIVE version of acct's module that
// carries n; one that is gone by then is answered as n alone.
func (s *Store) holder(ctx context.Context, acct kernel.AccountID, module kernel.ULID, n version.Number) (version.Held, error) {
	v, err := scanVersion(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+versionColumns+`
		FROM module_versions v WHERE v.account_id = $1 AND v.module_id = $2 AND v.number = $3
			AND v.state IN ('PENDING', 'ACTIVE')`, acct, module, n.String()))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return version.Held{Number: n, State: version.StatePending}, nil
	case err != nil:
		return version.Held{}, fmt.Errorf("registry: read the holder of version %s: %w", n, sql.Unavailable(err))
	}
	return v.Held(), nil
}

// Version reads acct's module's version id.
func (s *Store) Version(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (version.Version, error) {
	v, err := scanVersion(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+versionColumns+`
		FROM module_versions v WHERE v.account_id = $1 AND v.module_id = $2 AND v.id = $3`,
		acct, module, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return version.Version{}, fmt.Errorf("%w: %s", version.ErrNotFound, id)
	case err != nil:
		return version.Version{}, fmt.Errorf("registry: read version %s: %w", id, sql.Unavailable(err))
	}
	return v, nil
}

// FindVersion reads acct's module's version id, or the one that carries
// number, preferring the one that holds it to failed ones and among
// failed ones the first created.
func (s *Store) FindVersion(ctx context.Context, acct kernel.AccountID, module kernel.ULID, id *kernel.ULID, number string) (version.Version, error) {
	v, err := scanVersion(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+versionColumns+`
		FROM module_versions v WHERE v.account_id = $1 AND v.module_id = $2
			AND (v.id = $3::uuid OR v.number = $4)
		ORDER BY (v.id = $3::uuid) IS TRUE DESC, v.state <> 'FAILED' DESC, v.created_at, v.id LIMIT 1`,
		acct, module, id, number))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return version.Version{}, fmt.Errorf("%w: %s", version.ErrNotFound, number)
	case err != nil:
		return version.Version{}, fmt.Errorf("registry: find version %s: %w", number, sql.Unavailable(err))
	}
	return v, nil
}

// CountVersions counts acct's module's versions in state st.
func (s *Store) CountVersions(ctx context.Context, acct kernel.AccountID, module kernel.ULID, st version.State) (int, error) {
	var n int
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT count(*) FROM module_versions
		WHERE account_id = $1 AND module_id = $2 AND state = $3`, acct, module, string(st)).Scan(&n); err != nil {
		return 0, fmt.Errorf("registry: count the versions of module %s: %w", module, sql.Unavailable(err))
	}
	return n, nil
}

// Versions reads a page of acct's module's versions, by number_order
// descending, then the newest first, after the row of p.After when it is
// set; a p.After the module no longer has answers an empty page.
func (s *Store) Versions(ctx context.Context, acct kernel.AccountID, module kernel.ULID, p version.Page) ([]version.Version, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+versionColumns+` FROM module_versions v
		WHERE v.account_id = $1 AND v.module_id = $2 AND ($3 OR v.state <> 'FAILED')
			AND ($5::uuid IS NULL OR (v.number_order, v.created_at, v.id) < (
				SELECT a.number_order, a.created_at, a.id FROM module_versions a
				WHERE a.account_id = $1 AND a.module_id = $2 AND a.id = $5))
		ORDER BY v.number_order DESC, v.created_at DESC, v.id DESC LIMIT $4`,
		acct, module, p.IncludeFailed, p.Limit, p.After)
	if err != nil {
		return nil, fmt.Errorf("registry: read the versions of module %s: %w", module, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (version.Version, error) {
		return scanVersion(row)
	})
	if err != nil {
		return nil, fmt.Errorf("registry: read the versions of module %s: %w", module, sql.Unavailable(err))
	}
	return out, nil
}

// HeldVersions reads the PENDING and ACTIVE versions of acct's module.
func (s *Store) HeldVersions(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]version.Held, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+versionColumns+` FROM module_versions v
		WHERE v.account_id = $1 AND v.module_id = $2 AND (v.state IN ('PENDING', 'ACTIVE') OR v.parse_failed)`,
		acct, module)
	if err != nil {
		return nil, fmt.Errorf("registry: read the held versions of module %s: %w", module, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (version.Held, error) {
		v, err := scanVersion(row)
		return v.Held(), err
	})
	if err != nil {
		return nil, fmt.Errorf("registry: read the held versions of module %s: %w", module, sql.Unavailable(err))
	}
	return out, nil
}

// SetParseFailed marks acct's module's version id as one whose PARSE run
// did not finish.
func (s *Store) SetParseFailed(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE module_versions SET parse_failed = true
		WHERE account_id = $1 AND module_id = $2 AND id = $3`, acct, module, id); err != nil {
		return fmt.Errorf("registry: mark the parse of version %s failed: %w", id, sql.Unavailable(err))
	}
	return nil
}

// SetVersionState moves acct's module's version id from PENDING to st, and
// reports whether it was PENDING. An ACTIVE one keeps when it became so by
// the clock and not by the transaction's start, which a version that was
// ACTIVE before this one may be later than.
func (s *Store) SetVersionState(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, st version.State) (bool, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE module_versions
		SET state = $4, activated_at = CASE WHEN $4 = 'ACTIVE' THEN clock_timestamp() END
		WHERE account_id = $1 AND module_id = $2 AND id = $3 AND state = 'PENDING'`, acct, module, id, string(st))
	if err != nil {
		return false, fmt.Errorf("registry: set the state of version %s: %w", id, sql.Unavailable(err))
	}
	return tag.RowsAffected() > 0, nil
}

// SetArchive records the key, SHA-256 and size of acct's module's version
// id's archive.
func (s *Store) SetArchive(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, key, sha string, size int64) error {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE module_versions
		SET archive_key = $4, archive_sha256 = $5, archive_size = $6
		WHERE account_id = $1 AND module_id = $2 AND id = $3 AND state = 'PENDING'`, acct, module, id, key, sha, size)
	if err != nil {
		return fmt.Errorf("registry: record the archive of version %s: %w", id, sql.Unavailable(err))
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: no PENDING version %s", version.ErrNotFound, id)
	}
	return nil
}

// AnnotateVersion sets the notes of acct's module's version id and
// answers the version.
func (s *Store) AnnotateVersion(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, notes *string) (version.Version, error) {
	return s.updateVersion(ctx, acct, module, id, "annotate", `notes = $4`, notes)
}

// YankVersion marks acct's module's version id as bad and answers the
// version. Every call sets all three columns, so a later mark replaces
// the note, and none sets yanked_at back to NULL.
func (s *Store) YankVersion(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, at time.Time, by string, note *string) (version.Version, error) {
	return s.updateVersion(ctx, acct, module, id, "yank", `yanked_at = $4, yanked_by = $5, yank_note = $6`, at, by, note)
}

// DeleteVersion deletes acct's module's version id and answers it as it
// was.
func (s *Store) DeleteVersion(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (version.Version, error) {
	v, err := scanVersion(tx.Q(ctx, s.db).QueryRow(ctx, `DELETE FROM module_versions v
		WHERE v.account_id = $1 AND v.module_id = $2 AND v.id = $3 RETURNING `+versionColumns,
		acct, module, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return version.Version{}, fmt.Errorf("%w: %s", version.ErrNotFound, id)
	case err != nil:
		return version.Version{}, fmt.Errorf("registry: delete version %s: %w", id, sql.Unavailable(err))
	}
	return v, nil
}

// NewestVersion reads acct's module's most recently created version.
func (s *Store) NewestVersion(ctx context.Context, acct kernel.AccountID, module kernel.ULID) (version.Version, error) {
	return s.firstVersion(ctx, acct, module, "newest", `TRUE`, `v.created_at DESC, v.id DESC`)
}

// HighestActiveVersion reads acct's module's ACTIVE version of the
// highest number.
func (s *Store) HighestActiveVersion(ctx context.Context, acct kernel.AccountID, module kernel.ULID) (version.Version, error) {
	return s.firstVersion(ctx, acct, module, "latest", `v.state = 'ACTIVE'`, `v.number_order DESC`)
}

// HighestActiveBefore reads the version that was acct's module's ACTIVE
// one of the highest number when id became ACTIVE.
func (s *Store) HighestActiveBefore(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (version.Version, error) {
	return s.firstVersion(ctx, acct, module, "latest before "+id.String(), `v.state = 'ACTIVE' AND v.activated_at <
		(SELECT r.activated_at FROM module_versions r WHERE r.account_id = $1 AND r.module_id = $2 AND r.id = $3)`,
		`v.number_order DESC`, id)
}

// firstVersion reads the first of acct's module's versions where where
// holds, in order, args its parameters from $3; what names the read in its
// error.
func (s *Store) firstVersion(ctx context.Context, acct kernel.AccountID, module kernel.ULID, what, where, order string, args ...any) (version.Version, error) {
	v, err := scanVersion(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+versionColumns+` FROM module_versions v
		WHERE v.account_id = $1 AND v.module_id = $2 AND `+where+` ORDER BY `+order+` LIMIT 1`,
		append([]any{acct, module}, args...)...))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return version.Version{}, fmt.Errorf("%w: the %s of module %s", version.ErrNotFound, what, module)
	case err != nil:
		return version.Version{}, fmt.Errorf("registry: read the %s version of module %s: %w", what, module, sql.Unavailable(err))
	}
	return v, nil
}

// ArchiveKeys lists the archive keys of acct's module's versions, those
// whose archive was built.
func (s *Store) ArchiveKeys(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]string, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT archive_key FROM module_versions
		WHERE account_id = $1 AND module_id = $2 AND archive_key IS NOT NULL ORDER BY archive_key`, acct, module)
	if err != nil {
		return nil, fmt.Errorf("registry: read the archives of module %s: %w", module, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("registry: read the archives of module %s: %w", module, sql.Unavailable(err))
	}
	return out, nil
}

// updateVersion sets set, over parameters $4 on, on acct's module's
// version id and answers the version; ErrNotFound when the module lacks
// it. what names the write in its error.
func (s *Store) updateVersion(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, what, set string, args ...any) (version.Version, error) {
	v, err := scanVersion(tx.Q(ctx, s.db).QueryRow(ctx, `UPDATE module_versions v SET `+set+`
		WHERE v.account_id = $1 AND v.module_id = $2 AND v.id = $3 RETURNING `+versionColumns,
		append([]any{acct, module, id}, args...)...))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return version.Version{}, fmt.Errorf("%w: %s", version.ErrNotFound, id)
	case err != nil:
		return version.Version{}, fmt.Errorf("registry: %s version %s: %w", what, id, sql.Unavailable(err))
	}
	return v, nil
}

// SetMetadata records what was read from acct's module's version id's
// source.
func (s *Store) SetMetadata(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, md modulemetadata.Metadata) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE module_versions SET metadata = $4
		WHERE account_id = $1 AND module_id = $2 AND id = $3`, acct, module, id, md); err != nil {
		return fmt.Errorf("registry: record the metadata of version %s: %w", id, sql.Unavailable(err))
	}
	return nil
}
