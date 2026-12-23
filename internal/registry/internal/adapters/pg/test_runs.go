package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/testcase"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// testCasesValue is a version's test cases, sealed to the version's row:
// a case's environment holds values.
//
// ref: decision 0013
var testCasesValue = crypt.Column{
	Table: "module_versions",
	Name:  "test_cases_sealed",
	Key:   []string{"account_id", "module_id", "id"},
}

// workspaceCasesValue is a proposed local workspace's test cases, sealed
// to its row as a version's are.
//
// ref: decision 0013
var workspaceCasesValue = crypt.Column{
	Table: "module_workspaces",
	Name:  "test_cases_sealed",
	Key:   []string{"account_id", "module_id", "id"},
}

// caseJSON is a test case as test_cases_sealed keeps it.
type caseJSON struct {
	Name      string         `json:"name"`
	ID        string         `json:"id,omitempty"`
	Negative  bool           `json:"negative,omitempty"`
	DependsOn []string       `json:"dependsOn,omitempty"`
	Settings  map[string]any `json:"settings"`
}

// sealTestCases seals v's test cases to its row; nil when it has none.
func (s *Store) sealTestCases(ctx context.Context, v version.Version) ([]byte, error) {
	return s.sealCases(ctx, testCasesValue, v.Account, v.Module, v.ID, v.Tests)
}

// sealCases seals cases to the row of column whose key is acct, module
// and id; nil when there are none.
func (s *Store) sealCases(ctx context.Context, column crypt.Column, acct kernel.AccountID, module, id kernel.ULID, cases []testcase.Case) ([]byte, error) {
	if len(cases) == 0 {
		return nil, nil
	}
	docs := make([]caseJSON, len(cases))
	for i, c := range cases {
		docs[i] = caseJSON{Name: c.Name, ID: c.ID, Negative: c.Negative, DependsOn: c.DependsOn, Settings: c.Settings}
	}
	doc, err := json.Marshal(docs)
	if err != nil {
		return nil, fmt.Errorf("registry: encode the test cases of %s: %w", id, err)
	}
	sealed, err := s.seal.SealColumn(ctx, column, []string{acct.UUID(), module.UUID(), id.UUID()}, doc)
	if err != nil {
		return nil, fmt.Errorf("registry: seal the test cases of %s: %w", id, err)
	}
	return sealed, nil
}

// openCases opens the test cases sealed to the row of column whose key
// is acct, module and id.
func (s *Store) openCases(ctx context.Context, column crypt.Column, acct kernel.AccountID, module, id kernel.ULID, sealed []byte) ([]testcase.Case, error) {
	if sealed == nil {
		return nil, nil
	}
	v, err := s.seal.OpenColumn(ctx, column, []string{acct.UUID(), module.UUID(), id.UUID()}, sealed)
	if err != nil {
		return nil, fmt.Errorf("registry: open the test cases of %s: %w", id, err)
	}
	var docs []caseJSON
	if err := json.Unmarshal(v.Reveal(), &docs); err != nil {
		return nil, fmt.Errorf("registry: decode the test cases of %s: %w", id, err)
	}
	out := make([]testcase.Case, len(docs))
	for i, d := range docs {
		out[i] = testcase.Case{Name: d.Name, ID: d.ID, Negative: d.Negative, DependsOn: d.DependsOn, Settings: d.Settings}
	}
	return out, nil
}

// TestCases opens the test cases acct's module's version id was released
// with.
func (s *Store) TestCases(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) ([]testcase.Case, error) {
	var sealed []byte
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT test_cases_sealed FROM module_versions
		WHERE account_id = $1 AND module_id = $2 AND id = $3`, acct, module, id).Scan(&sealed)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("%w: %s", version.ErrNotFound, id)
	case err != nil:
		return nil, fmt.Errorf("registry: read the test cases of version %s: %w", id, sql.Unavailable(err))
	}
	return s.openCases(ctx, testCasesValue, acct, module, id, sealed)
}

// AddWorkspace records w, its test cases sealed to its row.
func (s *Store) AddWorkspace(ctx context.Context, w version.Workspace) error {
	sealed, err := s.sealCases(ctx, workspaceCasesValue, w.Account, w.Module, w.ID, w.Tests)
	if err != nil {
		return err
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO module_workspaces
		(account_id, module_id, id, commit, triggered_by, test_cases_sealed, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		w.Account, w.Module, w.ID, toCommitJSON(w.Commit), w.TriggeredBy, sealed, w.CreatedAt); err != nil {
		return fmt.Errorf("registry: record the local workspace %s: %w", w.ID, sql.Unavailable(err))
	}
	return nil
}

// Workspace reads acct's module's proposed local workspace id.
func (s *Store) Workspace(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (version.Workspace, error) {
	return s.workspace(ctx, acct, module, id, "")
}

// LockWorkspace reads acct's module's proposed local workspace id FOR
// UPDATE.
func (s *Store) LockWorkspace(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (version.Workspace, error) {
	return s.workspace(ctx, acct, module, id, " FOR UPDATE")
}

func (s *Store) workspace(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, lock string) (version.Workspace, error) {
	w := version.Workspace{Account: acct, Module: module, ID: id}
	var (
		commit commitJSON
		sealed []byte
	)
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT commit, triggered_by, test_cases_sealed, created_at
		FROM module_workspaces WHERE account_id = $1 AND module_id = $2 AND id = $3`+lock, acct, module, id).
		Scan(&commit, &w.TriggeredBy, &sealed, &w.CreatedAt)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return version.Workspace{}, fmt.Errorf("%w: local workspace %s", version.ErrNotFound, id)
	case err != nil:
		return version.Workspace{}, fmt.Errorf("registry: read the local workspace %s: %w", id, sql.Unavailable(err))
	}
	w.Commit = commit.commit()
	w.Tests, err = s.openCases(ctx, workspaceCasesValue, acct, module, id, sealed)
	return w, err
}

// WorkspaceTestRuns reads acct's module's workspace id's test runs,
// oldest first.
func (s *Store) WorkspaceTestRuns(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) ([]version.TestRun, error) {
	// A failed Query returns rows that carry its error to CollectRows.
	rows, _ := tx.Q(ctx, s.db).Query(ctx, `SELECT `+testRunColumns+` FROM module_version_test_runs
		WHERE account_id = $1 AND module_id = $2 AND workspace_id = $3 ORDER BY created_at, test_index`, acct, module, id)
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (version.TestRun, error) { return scanTestRun(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read the test runs of local workspace %s: %w", id, sql.Unavailable(err))
	}
	return out, nil
}

// testRunColumns are a test run's columns as scanTestRun reads them.
const testRunColumns = `account_id, module_id, version_id, workspace_id, run_id, test_index, test_id, name, negative, passed, created_at`

func scanTestRun(row pgx.Row) (version.TestRun, error) {
	var r version.TestRun
	err := row.Scan(&r.Account, &r.Module, &r.Version, &r.Workspace, &r.Run, &r.Index, &r.ID, &r.Name, &r.Negative, &r.Passed, &r.CreatedAt)
	return r, err //nolint:wrapcheck // callers name the read
}

// AddTestRun records r.
func (s *Store) AddTestRun(ctx context.Context, r version.TestRun) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO module_version_test_runs (`+testRunColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		r.Account, r.Module, r.Version, r.Workspace, r.Run, r.Index, r.ID, r.Name, r.Negative, r.Passed, r.CreatedAt); err != nil {
		return fmt.Errorf("registry: record the test run %s of module %s: %w", r.Run, r.Module, sql.Unavailable(err))
	}
	return nil
}

// TestRuns reads acct's module's version id's test runs, oldest first.
func (s *Store) TestRuns(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) ([]version.TestRun, error) {
	// A failed Query returns rows that carry its error to CollectRows.
	rows, _ := tx.Q(ctx, s.db).Query(ctx, `SELECT `+testRunColumns+` FROM module_version_test_runs
		WHERE account_id = $1 AND module_id = $2 AND version_id = $3 ORDER BY created_at, test_index`, acct, module, id)
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (version.TestRun, error) { return scanTestRun(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read the test runs of version %s: %w", id, sql.Unavailable(err))
	}
	return out, nil
}

// TestRunOf reads acct's test run of run.
func (s *Store) TestRunOf(ctx context.Context, acct kernel.AccountID, run kernel.ULID) (version.TestRun, error) {
	r, err := scanTestRun(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+testRunColumns+` FROM module_version_test_runs
		WHERE account_id = $1 AND run_id = $2`, acct, run))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return version.TestRun{}, fmt.Errorf("%w: no version names run %s", version.ErrNotFound, run)
	case err != nil:
		return version.TestRun{}, fmt.Errorf("registry: read the test run %s: %w", run, sql.Unavailable(err))
	}
	return r, nil
}

// VersionsOf maps each of acct's runs that tests a version to the
// version; a local workspace's run is in no version and not in the map.
func (s *Store) VersionsOf(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID]kernel.ULID, error) {
	// A failed Query returns rows that carry its error to ForEachRow.
	rows, _ := tx.Q(ctx, s.db).Query(ctx, `SELECT run_id, version_id FROM module_version_test_runs
		WHERE account_id = $1 AND run_id = ANY($2) AND version_id IS NOT NULL`, acct, runs)
	out := make(map[kernel.ULID]kernel.ULID, len(runs))
	var run, v kernel.ULID
	if _, err := pgx.ForEachRow(rows, []any{&run, &v}, func() error {
		out[run] = v
		return nil
	}); err != nil {
		return nil, fmt.Errorf("registry: read the versions of test runs: %w", sql.Unavailable(err))
	}
	return out, nil
}

// LockVersion reads acct's module's version id FOR UPDATE.
func (s *Store) LockVersion(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (version.Version, error) {
	v, err := scanVersion(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+versionColumns+`
		FROM module_versions v WHERE v.account_id = $1 AND v.module_id = $2 AND v.id = $3 FOR UPDATE`,
		acct, module, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return version.Version{}, fmt.Errorf("%w: %s", version.ErrNotFound, id)
	case err != nil:
		return version.Version{}, fmt.Errorf("registry: lock version %s: %w", id, sql.Unavailable(err))
	}
	return v, nil
}

// LockParsedVersion reads acct's module's version whose PARSE run is
// run, holding its row until the transaction ends; ErrNotFound when no
// version of the module names it.
func (s *Store) LockParsedVersion(ctx context.Context, acct kernel.AccountID, module, run kernel.ULID) (version.Version, error) {
	v, err := scanVersion(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+versionColumns+`
		FROM module_versions v WHERE v.account_id = $1 AND v.module_id = $2 AND v.parse_run_id = $3 FOR UPDATE`,
		acct, module, run))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return version.Version{}, fmt.Errorf("%w: parsed by %s", version.ErrNotFound, run)
	case err != nil:
		return version.Version{}, fmt.Errorf("registry: lock the version parsed by %s: %w", run, sql.Unavailable(err))
	}
	return v, nil
}

// SetTestPassed records whether acct's test run of run passed, once.
func (s *Store) SetTestPassed(ctx context.Context, acct kernel.AccountID, run kernel.ULID, passed bool) (bool, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE module_version_test_runs SET passed = $3
		WHERE account_id = $1 AND run_id = $2 AND passed IS NULL`, acct, run, passed)
	if err != nil {
		return false, fmt.Errorf("registry: record the outcome of test run %s: %w", run, sql.Unavailable(err))
	}
	return tag.RowsAffected() == 1, nil
}

// CommitTestRuns reads the test runs of the newest version of each of
// acct's modules whose commit is sha, by module and case order.
func (s *Store) CommitTestRuns(ctx context.Context, acct kernel.AccountID, modules []kernel.ULID, sha string) ([]version.TestRun, error) {
	// A failed Query returns rows that carry its error to CollectRows.
	rows, _ := tx.Q(ctx, s.db).Query(ctx, `SELECT `+prefixed("t.", testRunColumns)+` FROM module_version_test_runs t
		JOIN (SELECT DISTINCT ON (module_id) account_id, module_id, id FROM module_versions
			WHERE account_id = $1 AND module_id = ANY($2) AND commit->>'hash' = $3
			ORDER BY module_id, created_at DESC, id DESC) v
		ON v.account_id = t.account_id AND v.module_id = t.module_id AND v.id = t.version_id
		ORDER BY t.module_id, t.test_index`, acct, modules, sha)
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (version.TestRun, error) { return scanTestRun(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read the test runs of commit %s: %w", sha, sql.Unavailable(err))
	}
	return out, nil
}

// prefixed qualifies each of the comma-separated columns with prefix.
func prefixed(prefix, columns string) string {
	parts := strings.Split(columns, ", ")
	for i, c := range parts {
		parts[i] = prefix + c
	}
	return strings.Join(parts, ", ")
}
