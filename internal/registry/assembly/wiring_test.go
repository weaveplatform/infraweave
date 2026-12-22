package assembly

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
)

// heard counts the module writes a domain hears of.
type heard struct{ n *int }

func (h heard) ModuleChanged(context.Context, kernel.AccountID, kernel.ULID) error {
	*h.n++
	return nil
}

// TestAccRegistryDomainWiring checks what internal/app reads of the
// domain: every module write reaches each domain that hears of it, a
// module's space and source are read by its ID, the space it lives in is
// in use, deleting an integration detaches the module, and a purge
// deletes it.
func TestAccRegistryDomainWiring(t *testing.T) {
	db, err := pgxpool.New(t.Context(), sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	ctx := t.Context()
	var writes int
	access := oneSpace{team: kernel.NewULID()}
	d := New(Deps{
		DB: db, Spaces: access, Authz: access, Pools: anyPool{},
		ContextChanges: heard{&writes}, PolicyChanges: heard{&writes}, PublicURL: "https://infraweave.example",
	})
	d.GuardModules(nil, nil, nil)
	d.BindIntegrations(nil)
	acct := kernel.AccountID{ULID: kernel.NewULID()}
	url := "https://git.example/terraform-aws-vpc.git"
	m, err := d.svc.Create(ctx, kernel.Principal{AccountID: acct}, module.CreateInput{
		Provider: "GIT", Repository: "terraform-aws-vpc", RepositoryURL: &url,
		Settings: module.Settings{Branch: "main", Space: "team"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if writes != 2 {
		t.Errorf("the create reached %d domains, want 2", writes)
	}
	if space, err := d.SpaceOf()(ctx, acct, "terraform-aws-vpc"); err != nil || space != access.team {
		t.Errorf("SpaceOf = %s, %v", space, err)
	}
	if _, err := d.ProviderSpaceOf()(ctx, acct, "absent"); err == nil {
		t.Error("ProviderSpaceOf found a provider that does not exist")
	}
	if inUse, err := d.SpaceGuard().SpaceInUse(ctx, acct, access.team); err != nil || !inUse {
		t.Errorf("SpaceInUse(team) = %t, %v", inUse, err)
	}
	src, err := d.Modules().Source(ctx, acct, m.ID)
	want := registryapi.ModuleSource{Provider: "GIT", Repository: "terraform-aws-vpc", URL: url, Branch: "main", Space: access.team}
	if err != nil || src != want {
		t.Errorf("Source = %+v, %v; want %+v", src, err, want)
	}
	if _, err := d.Modules().Source(ctx, acct, kernel.NewULID()); !errors.Is(err, registryapi.ErrNotFound) {
		t.Errorf("Source of no module = %v", err)
	}
	if users, err := d.Modules().UsersOfIntegration(ctx, acct, kernel.NewULID(), nil); err != nil || len(users) != 0 {
		t.Errorf("UsersOfIntegration of another integration = %+v, %v", users, err)
	}
	users, err := d.Modules().UsersOfIntegration(ctx, acct, kernel.NewULID(), []string{"GIT"})
	if err != nil || len(users) != 1 || users[0].Slug != "terraform-aws-vpc" || users[0].Space != access.team ||
		users[0].Repository != "terraform-aws-vpc" || users[0].Branch != "main" || users[0].Provider != "GIT" {
		t.Errorf("UsersOfIntegration of GIT's default = %+v, %v", users, err)
	}
	if err := d.Modules().DetachVCS(ctx, acct, kernel.NewULID()); err != nil {
		t.Errorf("DetachVCS = %v", err)
	}
	if err := d.Purge(ctx, acct); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Modules().Get(ctx, acct, m.ID); !errors.Is(err, registryapi.ErrNotFound) {
		t.Errorf("Get after the purge = %v", err)
	}
	if len(Held()) == 0 || len(Keys()) == 0 || len(SealedColumns()) == 0 || Stream().Name == "" {
		t.Error("the domain declares no held column, key, sealed column or migration stream")
	}
	if d.PoolGuard() == nil || d.PolicyAttachments() == nil {
		t.Error("the domain answers no pool guard or policy attachments")
	}
	if host("://") != "" || host("https://infraweave.example") != "infraweave.example" {
		t.Error("the public URL's host is misread")
	}
	var none *Domain
	_ = none.API()
	_ = d.API()
}
