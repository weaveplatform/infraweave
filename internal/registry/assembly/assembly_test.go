package assembly

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql/schema"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// TestMain migrates the platform and registry streams: the archive job
// writes the jobs and objects tables.
func TestMain(m *testing.M) { os.Exit(sqltest.Main(m, schema.Stream(), pg.Stream())) }

// oneSpace is an account of one space, team, which every principal may
// act in.
type oneSpace struct {
	accessapi.Spaces
	accessapi.Authorizer
	team kernel.ULID
}

func (o oneSpace) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	if slug != "team" {
		return kernel.ULID{}, accessapi.ErrNoSpace
	}
	return o.team, nil
}

func (oneSpace) Hold(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

func (oneSpace) Authorize(context.Context, kernel.Principal, accessapi.Action, kernel.ULID) (bool, error) {
	return true, nil
}

// anyPool holds every pool in every space.
type anyPool struct{}

func (anyPool) Hold(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) error { return nil }

var _ workersapi.Pools = anyPool{}

// TestAccRegistryModulesPort reads a module created through the domain's
// service by ID and by slug through registryapi.Modules, and finds no
// module by an unknown ID or in another account.
func TestAccRegistryModulesPort(t *testing.T) {
	db, err := pgxpool.New(t.Context(), sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	access := oneSpace{team: kernel.NewULID()}
	d := New(Deps{DB: db, Spaces: access, Authz: access, Pools: anyPool{}})
	acct := kernel.AccountID{ULID: kernel.NewULID()}
	p := kernel.Principal{AccountID: acct, Source: "api", Identity: "admin"}
	pool := kernel.NewULID().String()
	created, err := d.svc.Create(t.Context(), p, module.CreateInput{
		Provider: "GIT", Repository: "terraform-aws-vpc",
		Settings: module.Settings{
			Branch: "main", Space: "team", Labels: []string{"b", "a"}, WorkerPool: &pool,
			Disabled: new(true),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	poolID, _ := kernel.ParseULID(pool)
	want := registryapi.Module{
		ID: created.ID, Slug: "terraform-aws-vpc", Name: "vpc", Provider: "aws", Space: access.team,
		Labels: []string{"a", "b"}, WorkerPool: &poolID, Disabled: true,
	}
	modules := d.Modules()
	got, err := modules.Get(t.Context(), acct, created.ID)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Get = %+v, %v; want %+v", got, err, want)
	}
	got, err = modules.BySlug(t.Context(), acct, "terraform-aws-vpc")
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("BySlug = %+v, %v; want %+v", got, err, want)
	}
	if _, err := modules.Get(t.Context(), acct, kernel.NewULID()); !errors.Is(err, registryapi.ErrNotFound) {
		t.Errorf("Get of an unknown ID = %v, want ErrNotFound", err)
	}
	other := kernel.AccountID{ULID: kernel.NewULID()}
	if _, err := modules.Get(t.Context(), other, created.ID); !errors.Is(err, registryapi.ErrNotFound) {
		t.Errorf("Get in another account = %v, want ErrNotFound", err)
	}
	if _, err := modules.BySlug(t.Context(), other, "terraform-aws-vpc"); !errors.Is(err, registryapi.ErrNotFound) {
		t.Errorf("BySlug in another account = %v, want ErrNotFound", err)
	}
	if held, err := d.ModuleIDs().Held(t.Context(), acct, "terraform-aws-vpc"); err != nil || !held {
		t.Errorf("Held of the module's ID = %t, %v; want true", held, err)
	}
	if held, err := d.ModuleIDs().Held(t.Context(), acct, "terraform-aws-subnet"); err != nil || held {
		t.Errorf("Held of another ID = %t, %v; want false", held, err)
	}
}
