package app

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/app/config"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// TestAccModuleConsumersHoldRace checks the consumer record's hold of its
// stack and the registry's stack guard as the server wires them: a stack
// delete that starts while a report records what the stack uses waits for
// it, and once the record commits, the delete removes it with the stack.
// A record for a deleted stack is refused.
func TestAccModuleConsumersHoldRace(t *testing.T) {
	ctx := t.Context()
	c := config.Defaults()
	c.Server.PublicURL = "https://registry.example"
	w := shareWorldConfig(t, c)
	d, q, acct := w.d, w.q, w.acct
	space := "gone"
	if _, err := d.Stacks.API().StackCreate(w.admin, api.StackCreateRequestObject{
		Body: &api.StackCreateRequest{Input: api.StackInput{
			Name: "infra", Repository: "infra", Branch: "main", Space: &space, Provider: new(api.VCSProviderGIT),
		}},
	}); err != nil {
		t.Fatal(err)
	}
	st, err := d.Stacks.Stacks().BySlug(ctx, acct, "infra")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO module_versions (account_id, module_id, id, number, number_order, state, commit)
		SELECT account_id, id, $2, '1.0.0', '\x00', 'ACTIVE', '{}' FROM modules WHERE account_id = $1`,
		acct, kernel.NewULID()); err != nil {
		t.Fatal(err)
	}
	record := func(ctx context.Context) error {
		return d.Registry.RunModules().Resolved(ctx, acct, st.ID, kernel.NewULID(), []runsapi.ResolvedModule{
			{Source: "registry.example/hold/vpc/aws", Version: "1.0.0"},
		})
	}
	records := func(ctx context.Context) (n int) {
		if err := tx.Q(ctx, q).QueryRow(ctx, `SELECT count(*) FROM module_version_consumers`).Scan(&n); err != nil {
			t.Error(err)
		}
		return n
	}

	holding, release := make(chan struct{}), make(chan struct{})
	var (
		wg                sync.WaitGroup
		recorded, deleted error
	)
	wg.Go(func() {
		recorded = tx.Do(w.admin, q, tx.Options{}, func(ctx context.Context) error {
			err := record(ctx)
			if n := records(ctx); n != 1 {
				t.Errorf("%d records of the version the stack uses, want 1", n)
			}
			close(holding)
			if err != nil {
				return err
			}
			<-release
			return nil
		})
	})
	<-holding
	wg.Go(func() {
		_, deleted = d.Stacks.API().StackDelete(w.admin, api.StackDeleteRequestObject{StackId: "infra"})
	})
	awaitLockWait(ctx, t, q)
	close(release)
	wg.Wait()
	if recorded != nil || deleted != nil {
		t.Fatalf("record = %v, delete = %v", recorded, deleted)
	}
	if n := records(ctx); n != 0 {
		t.Errorf("%d records outlive their deleted stack", n)
	}
	if err := tx.Do(ctx, q, tx.Options{}, record); !errors.Is(err, stacksapi.ErrNotFound) {
		t.Errorf("a record for a deleted stack = %v, want ErrNotFound", err)
	}
}
