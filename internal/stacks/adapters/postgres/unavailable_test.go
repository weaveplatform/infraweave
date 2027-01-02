package postgres_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/stacks/adapters/postgres"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/dependency"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
)

// unreachable is a pool of a PostgreSQL no one listens for: every query
// fails to connect, as one does while the database is down.
func unreachable(t *testing.T) *pgxpool.Pool {
	t.Helper()
	db, err := pgxpool.New(t.Context(), "postgres://infraweave@127.0.0.1:1/infraweave?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// TestUnitStoresUnavailable calls every read and write of the stores
// while PostgreSQL cannot be reached: each answers kernel.ErrUnavailable,
// which the API answers 503 with a Retry-After, rather than a missing
// entity or a refusal the caller would act on.
func TestUnitStoresUnavailable(t *testing.T) {
	t.Parallel()
	db := unreachable(t)
	deps, stacks := postgres.NewDependencies(db), postgres.New(db)
	acct := kernel.AccountID{ULID: kernel.NewULID()}
	id := kernel.NewULID()
	ids := []kernel.ULID{id}
	d := dependency.Dependency{Account: acct, Version: 1}
	d.ID = id
	ref := stacksapi.Reference{ID: id, OutputName: "o", InputName: "I", Type: stacksapi.ReferenceEnvironmentVariable}
	result := func(_ any, err error) error { return err }
	for name, call := range map[string]func(ctx context.Context) error{
		"Lock":          func(ctx context.Context) error { return deps.Lock(ctx, acct) },
		"Edges":         func(ctx context.Context) error { return result(deps.Edges(ctx, acct)) },
		"Create":        func(ctx context.Context) error { return deps.Create(ctx, d) },
		"Get":           func(ctx context.Context) error { return result(deps.Get(ctx, acct, id, true)) },
		"Find":          func(ctx context.Context) error { return result(deps.Find(ctx, acct, id, id)) },
		"Write":         func(ctx context.Context) error { return deps.Write(ctx, d) },
		"Delete":        func(ctx context.Context) error { return deps.Delete(ctx, acct, id) },
		"AddReferences": func(ctx context.Context) error { return deps.AddReferences(ctx, acct, id, []stacksapi.Reference{ref}) },
		"References":    func(ctx context.Context) error { return result(deps.References(ctx, acct, ids)) },
		"WriteReference": func(ctx context.Context) error {
			return deps.WriteReference(ctx, acct, dependency.Owned{Reference: ref})
		},
		"DeleteReferences": func(ctx context.Context) error { return deps.DeleteReferences(ctx, acct, ids) },
		"Dependants":       func(ctx context.Context) error { return result(deps.Dependants(ctx, acct, id)) },
		"DependsOn":        func(ctx context.Context) error { return result(deps.DependsOn(ctx, acct, ids)) },
		"DependedOnBy":     func(ctx context.Context) error { return result(deps.DependedOnBy(ctx, acct, ids)) },
		"Downstream":       func(ctx context.Context) error { return result(deps.Downstream(ctx, acct, ids)) },
		"Upstream":         func(ctx context.Context) error { return result(deps.Upstream(ctx, acct, ids)) },
		"stacks ByIDs":     func(ctx context.Context) error { return result(stacks.ByIDs(ctx, acct, ids)) },
		"stacks ReadAll":   func(ctx context.Context) error { return result(stacks.ReadAll(ctx, acct, ids)) },
		"stacks TryReadForRun": func(ctx context.Context) error {
			_, _, err := stacks.TryReadForRun(ctx, acct, id)
			return err
		},
		"stacks SetTracked": func(ctx context.Context) error {
			return stacks.SetTracked(ctx, acct, id, nil, nil, "")
		},
		"stacks DetachVCS": func(ctx context.Context) error { return stacks.DetachVCS(ctx, acct, id) },
		"stacks ByRepository": func(ctx context.Context) error {
			return result(stacks.ByRepository(ctx, acct, &id, "infra", "main"))
		},
		"stacks Find": func(ctx context.Context) error {
			return result(stacks.Find(ctx, acct, ids, []string{"a"}))
		},
		"stacks InSpaces": func(ctx context.Context) error { return result(stacks.InSpaces(ctx, acct, ids)) },
		"stacks Labels":   func(ctx context.Context) error { return result(stacks.Labels(ctx, acct, ids)) },
		"stacks Starred": func(ctx context.Context) error {
			return result(stacks.Starred(ctx, acct, ids, stack.Actor{Kind: kernel.PrincipalAPIKey, ID: id}))
		},
		"stacks PoolInUse": func(ctx context.Context) error { return result(stacks.PoolInUse(ctx, acct, id)) },
	} {
		if err := call(t.Context()); !errors.Is(err, kernel.ErrUnavailable) {
			t.Errorf("%s = %v, want kernel.ErrUnavailable", name, err)
		}
	}
}
