package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/dependency"
)

// Dependencies keeps the stack dependency graph in PostgreSQL. Every
// method joins the transaction ctx carries.
type Dependencies struct{ db DB }

// NewDependencies returns the graph's store on db.
func NewDependencies(db DB) *Dependencies { return &Dependencies{db: db} }

var _ dependency.Store = (*Dependencies)(nil)

// dependencyColumns are a dependency's columns with its ends, over
// stack_dependencies d, its stack s and its upstream u.
const dependencyColumns = `d.account_id, d.id, d.trigger_always, d.version,
	s.id, s.account_id, s.slug, s.name, s.space_id,
	u.id, u.account_id, u.slug, u.name, u.space_id`

const dependencyFrom = `FROM stack_dependencies d
	JOIN stacks s ON s.account_id = d.account_id AND s.id = d.stack_id
	JOIN stacks u ON u.account_id = d.account_id AND u.id = d.depends_on_stack_id`

// Lock holds acct's graph until the context's transaction ends.
func (s *Dependencies) Lock(ctx context.Context, acct kernel.AccountID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtext('stack_dependencies'), hashtext($1::text))`, acct); err != nil {
		return fmt.Errorf("stacks: lock the dependency graph: %w", sql.Unavailable(err))
	}
	return nil
}

// Edges lists acct's dependencies in creation order, which their ULIDs
// keep.
func (s *Dependencies) Edges(ctx context.Context, acct kernel.AccountID) ([]dependency.Edge, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT stack_id, depends_on_stack_id
		FROM stack_dependencies WHERE account_id = $1 ORDER BY id`, acct)
	if err != nil {
		return nil, fmt.Errorf("stacks: read the dependency graph: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (dependency.Edge, error) {
		var e dependency.Edge
		err := row.Scan(&e.Stack, &e.DependsOn)
		return e, err //nolint:wrapcheck // named below
	})
	if err != nil {
		return nil, fmt.Errorf("stacks: read the dependency graph: %w", sql.Unavailable(err))
	}
	return out, nil
}

// Create writes d without its references.
func (s *Dependencies) Create(ctx context.Context, d dependency.Dependency) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO stack_dependencies
		(account_id, id, stack_id, depends_on_stack_id, trigger_always, version)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		d.Account, d.ID, d.Stack.ID, d.DependsOn.ID, d.TriggerAlways, d.Version)
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok {
		switch pe.Code {
		case "23505":
			return &dependency.Exists{}
		case "23503":
			return fmt.Errorf("stacks: create dependency %s: %w", d.ID, stacksapi.ErrNotFound)
		}
	}
	if err != nil {
		return fmt.Errorf("stacks: create dependency %s: %w", d.ID, sql.Unavailable(err))
	}
	return nil
}

// Get reads acct's dependency id, locked FOR UPDATE when lock is set.
func (s *Dependencies) Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID, lock bool) (dependency.Dependency, error) {
	q := `SELECT ` + dependencyColumns + ` ` + dependencyFrom + `
		WHERE d.account_id = $1 AND d.id = $2`
	if lock {
		q += ` FOR UPDATE OF d`
	}
	return s.one(ctx, acct, q, acct, id)
}

// Find reads acct's dependency of stack on dependsOn.
func (s *Dependencies) Find(ctx context.Context, acct kernel.AccountID, stack, dependsOn kernel.ULID) (dependency.Dependency, error) {
	return s.one(ctx, acct, `SELECT `+dependencyColumns+` `+dependencyFrom+`
		WHERE d.account_id = $1 AND d.stack_id = $2 AND d.depends_on_stack_id = $3`,
		acct, stack, dependsOn)
}

func (s *Dependencies) one(ctx context.Context, acct kernel.AccountID, q string, args ...any) (dependency.Dependency, error) {
	ds, err := s.list(ctx, acct, q, args...)
	switch {
	case err != nil:
		return dependency.Dependency{}, err
	case len(ds) == 0:
		return dependency.Dependency{}, dependency.ErrNoDependency
	}
	return ds[0], nil
}

// list reads the dependencies q selects with dependencyColumns, each
// with its references.
func (s *Dependencies) list(ctx context.Context, acct kernel.AccountID, q string, args ...any) ([]dependency.Dependency, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("stacks: read dependencies: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (dependency.Dependency, error) {
		var d dependency.Dependency
		err := row.Scan(&d.Account, &d.ID, &d.TriggerAlways, &d.Version,
			&d.Stack.ID, &d.Stack.Account, &d.Stack.Slug, &d.Stack.Name, &d.Stack.Space,
			&d.DependsOn.ID, &d.DependsOn.Account, &d.DependsOn.Slug, &d.DependsOn.Name, &d.DependsOn.Space)
		return d, err //nolint:wrapcheck // named below
	})
	if err != nil {
		return nil, fmt.Errorf("stacks: read dependencies: %w", sql.Unavailable(err))
	}
	if len(out) == 0 {
		return out, nil
	}
	ids := make([]kernel.ULID, len(out))
	for i, d := range out {
		ids[i] = d.ID
	}
	refs, err := s.referencesOf(ctx, acct, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].References = refs[out[i].ID]
		if out[i].References == nil {
			out[i].References = []stacksapi.Reference{}
		}
	}
	return out, nil
}

const referenceColumns = `r.id, r.dependency_id, r.output_name, r.input_name, r.type,
	r.trigger_always, r.expression, r.created_at`

func scanReference(row pgx.CollectableRow) (dependency.Owned, error) {
	var r dependency.Owned
	err := row.Scan(&r.ID, &r.Dependency, &r.OutputName, &r.InputName, &r.Type,
		&r.TriggerAlways, &r.Expression, &r.AddedAt)
	return r, err //nolint:wrapcheck // callers name the read
}

// referencesOf reads the references of acct's dependencies ids, each
// dependency's by input name.
func (s *Dependencies) referencesOf(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID][]stacksapi.Reference, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+referenceColumns+`
		FROM stack_dependency_references r
		WHERE r.account_id = $1 AND r.dependency_id = ANY($2) ORDER BY r.input_name`, acct, ids)
	if err != nil {
		return nil, fmt.Errorf("stacks: read dependency references: %w", sql.Unavailable(err))
	}
	refs, err := pgx.CollectRows(rows, scanReference)
	if err != nil {
		return nil, fmt.Errorf("stacks: read dependency references: %w", sql.Unavailable(err))
	}
	out := map[kernel.ULID][]stacksapi.Reference{}
	for _, r := range refs {
		out[r.Dependency] = append(out[r.Dependency], r.Reference)
	}
	return out, nil
}

// Write sets d's triggerAlways and version.
func (s *Dependencies) Write(ctx context.Context, d dependency.Dependency) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE stack_dependencies
		SET trigger_always = $3, version = $4, updated_at = now()
		WHERE account_id = $1 AND id = $2`, d.Account, d.ID, d.TriggerAlways, d.Version); err != nil {
		return fmt.Errorf("stacks: write dependency %s: %w", d.ID, sql.Unavailable(err))
	}
	return nil
}

// Delete deletes acct's dependency id; its references go with it.
func (s *Dependencies) Delete(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx,
		`DELETE FROM stack_dependencies WHERE account_id = $1 AND id = $2`, acct, id); err != nil {
		return fmt.Errorf("stacks: delete dependency %s: %w", id, sql.Unavailable(err))
	}
	return nil
}

// AddReferences adds refs to acct's dependency dep.
func (s *Dependencies) AddReferences(ctx context.Context, acct kernel.AccountID, dep kernel.ULID, refs []stacksapi.Reference) error {
	for _, r := range refs {
		_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO stack_dependency_references
			(account_id, id, dependency_id, output_name, input_name, type, trigger_always, expression)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			acct, r.ID, dep, r.OutputName, r.InputName, r.Type, r.TriggerAlways, r.Expression)
		if err := referenceError(err, r); err != nil {
			return err
		}
	}
	return nil
}

// referenceError names err of writing r: an *Exists naming its input
// when another reference of its dependency maps it.
func referenceError(err error, r stacksapi.Reference) error {
	if err == nil {
		return nil
	}
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == "23505" {
		return &dependency.Exists{Detail: r.InputName}
	}
	return fmt.Errorf("stacks: write reference %s: %w", r.ID, sql.Unavailable(err))
}

// References reads those of acct's references ids that it has.
func (s *Dependencies) References(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) ([]dependency.Owned, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+referenceColumns+`
		FROM stack_dependency_references r WHERE r.account_id = $1 AND r.id = ANY($2)`, acct, ids)
	if err != nil {
		return nil, fmt.Errorf("stacks: read references: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, scanReference)
	if err != nil {
		return nil, fmt.Errorf("stacks: read references: %w", sql.Unavailable(err))
	}
	return out, nil
}

// WriteReference replaces r's fields.
func (s *Dependencies) WriteReference(ctx context.Context, acct kernel.AccountID, r dependency.Owned) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE stack_dependency_references
		SET output_name = $3, input_name = $4, type = $5, trigger_always = $6, expression = $7,
			updated_at = now()
		WHERE account_id = $1 AND id = $2`,
		acct, r.ID, r.OutputName, r.InputName, r.Type, r.TriggerAlways, r.Expression)
	return referenceError(err, r.Reference)
}

// DeleteReferences deletes acct's references ids.
func (s *Dependencies) DeleteReferences(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM stack_dependency_references
		WHERE account_id = $1 AND id = ANY($2)`, acct, ids); err != nil {
		return fmt.Errorf("stacks: delete references: %w", sql.Unavailable(err))
	}
	return nil
}

// Audit records e on its account's trail, in the context's transaction.
func (s *Dependencies) Audit(ctx context.Context, e kernel.AuditEntry) error {
	_, err := audit.Record(ctx, e)
	return err //nolint:wrapcheck // the trail names the write
}

// Dependants lists acct's stacks that depend on stack id, by slug.
func (s *Dependencies) Dependants(ctx context.Context, acct kernel.AccountID, id kernel.ULID) ([]stacksapi.Stack, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT s.id, s.account_id, s.slug, s.name, s.space_id
		FROM stack_dependencies d
		JOIN stacks s ON s.account_id = d.account_id AND s.id = d.stack_id
		WHERE d.account_id = $1 AND d.depends_on_stack_id = $2 ORDER BY s.slug`, acct, id)
	if err != nil {
		return nil, fmt.Errorf("stacks: read the dependants of %s: %w", id, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (stacksapi.Stack, error) {
		var st stacksapi.Stack
		err := row.Scan(&st.ID, &st.Account, &st.Slug, &st.Name, &st.Space)
		return st, err //nolint:wrapcheck // named below
	})
	if err != nil {
		return nil, fmt.Errorf("stacks: read the dependants of %s: %w", id, sql.Unavailable(err))
	}
	return out, nil
}

// DependsOn lists the dependencies of each of acct's stacks ids, by
// upstream slug.
func (s *Dependencies) DependsOn(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID][]stacksapi.Dependency, error) {
	ds, err := s.list(ctx, acct, `SELECT `+dependencyColumns+` `+dependencyFrom+`
		WHERE d.account_id = $1 AND d.stack_id = ANY($2) ORDER BY u.slug`, acct, ids)
	if err != nil {
		return nil, err
	}
	out := map[kernel.ULID][]stacksapi.Dependency{}
	for _, d := range ds {
		out[d.Stack.ID] = append(out[d.Stack.ID], d.Dependency)
	}
	return out, nil
}

// DependedOnBy lists the dependencies on each of acct's stacks ids, by
// dependant slug.
func (s *Dependencies) DependedOnBy(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID][]stacksapi.Dependency, error) {
	ds, err := s.list(ctx, acct, `SELECT `+dependencyColumns+` `+dependencyFrom+`
		WHERE d.account_id = $1 AND d.depends_on_stack_id = ANY($2) ORDER BY s.slug`, acct, ids)
	if err != nil {
		return nil, err
	}
	out := map[kernel.ULID][]stacksapi.Dependency{}
	for _, d := range ds {
		out[d.DependsOn.ID] = append(out[d.DependsOn.ID], d.Dependency)
	}
	return out, nil
}

// Downstream lists every dependency reachable from acct's stacks ids
// through their dependants, by dependant slug then upstream slug.
func (s *Dependencies) Downstream(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) ([]stacksapi.Dependency, error) {
	return s.closure(ctx, acct, ids, `WITH RECURSIVE reached(id, stack_id) AS (
			SELECT id, stack_id FROM stack_dependencies
			WHERE account_id = $1 AND depends_on_stack_id = ANY($2)
			UNION
			SELECT d.id, d.stack_id FROM stack_dependencies d
			JOIN reached r ON d.depends_on_stack_id = r.stack_id
			WHERE d.account_id = $1)`)
}

// Upstream lists every dependency reachable from acct's stacks ids
// through their upstreams, as Downstream orders them.
func (s *Dependencies) Upstream(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) ([]stacksapi.Dependency, error) {
	return s.closure(ctx, acct, ids, `WITH RECURSIVE reached(id, stack_id) AS (
			SELECT id, depends_on_stack_id FROM stack_dependencies
			WHERE account_id = $1 AND stack_id = ANY($2)
			UNION
			SELECT d.id, d.depends_on_stack_id FROM stack_dependencies d
			JOIN reached r ON d.stack_id = r.stack_id
			WHERE d.account_id = $1)`)
}

// closure reads the dependencies the recursive query with names in
// reached. The graph is acyclic, so the recursion ends; UNION keeps each
// edge once however many paths reach it.
func (s *Dependencies) closure(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID, with string) ([]stacksapi.Dependency, error) {
	ds, err := s.list(ctx, acct, with+` SELECT `+dependencyColumns+` `+dependencyFrom+`
		WHERE d.account_id = $1 AND d.id IN (SELECT id FROM reached) ORDER BY s.slug, u.slug`, acct, ids)
	if err != nil {
		return nil, err
	}
	out := make([]stacksapi.Dependency, len(ds))
	for i, d := range ds {
		out[i] = d.Dependency
	}
	return out, nil
}
