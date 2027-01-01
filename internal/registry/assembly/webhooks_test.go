package assembly

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// hooks are the webhooks of modules. deleting is the module whose delete it
// heard of in a transaction.
type hooks struct {
	deleting kernel.ULID
	err      error
}

func (h *hooks) Webhooks(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]stacksapi.Webhook, error) {
	return nil, h.err
}

func (h *hooks) ChatChannels(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.ChatChannels, error) {
	return nil, h.err
}

func (h *hooks) DeletingModule(ctx context.Context, _ kernel.AccountID, id kernel.ULID) error {
	if tx.In(ctx) {
		h.deleting = id
	}
	return h.err
}

func TestAccAModuleGoesWithItsWebhooks(t *testing.T) {
	db, err := pgxpool.New(t.Context(), sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	access := oneSpace{team: kernel.NewULID()}
	d := New(Deps{DB: db, Spaces: access, Authz: access, Pools: anyPool{}})
	p := kernel.Principal{AccountID: kernel.NewAccountID(), Source: "api", Identity: "admin"}
	m, err := d.svc.Create(t.Context(), p, module.CreateInput{Provider: "GIT", Repository: "terraform-aws-vpc", Settings: module.Settings{Branch: "main", Space: "team"}})
	if err != nil {
		t.Fatal(err)
	}
	hold := func(id kernel.ULID) error {
		return tx.Do(t.Context(), db, tx.Options{}, func(ctx context.Context) error { return d.Modules().Hold(ctx, p.AccountID, id) })
	}
	if err := hold(m.ID); err != nil {
		t.Errorf("hold: %v", err)
	}
	if err := hold(kernel.NewULID()); !errors.Is(err, registryapi.ErrNotFound) {
		t.Errorf("hold of no module: %v", err)
	}
	h := &hooks{err: errors.New("the webhooks are away")}
	d.BindEventIntegrations(h, h)
	if _, err := d.svc.Delete(t.Context(), p, m.Slug, kernel.ExpectAny()); !errors.Is(err, h.err) {
		t.Errorf("a delete that can't delete the webhooks: %v", err)
	}
	h.err = nil
	if _, err := d.svc.Delete(t.Context(), p, m.Slug, kernel.ExpectAny()); err != nil || h.deleting != m.ID {
		t.Errorf("deleted %v, %v; want the webhooks of %v", h.deleting, err, m.ID)
	}
	db.Close()
	if err := d.Modules().Hold(t.Context(), p.AccountID, m.ID); err == nil || errors.Is(err, registryapi.ErrNotFound) {
		t.Errorf("hold with no database: %v", err)
	}
}
