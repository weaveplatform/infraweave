package app

import (
	"context"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// TestAccRegistryHoldRace checks the registry's space hold and guard as
// the server wires them: a space delete that starts while a module's
// create holds the space waits for it, and once the create commits, the
// delete is refused, so a module never lives in a deleted space. A module
// create and a stack create for one ID, started together, never both
// succeed, whichever commits first.
func TestAccRegistryHoldRace(t *testing.T) {
	ctx := t.Context()
	w, urls := newGitRepositoriesWorld(t, "terraform-aws-vpc", "infra")
	d, q, acct := w.d, w.q, w.acct
	create := func(ctx context.Context) error {
		_, err := d.Registry.API().ModuleCreate(ctx, api.ModuleCreateRequestObject{
			Body: &api.ModuleCreateInput{
				Provider: new(api.VCSProviderGIT), Repository: "terraform-aws-vpc", RepositoryURL: new(urls["terraform-aws-vpc"]),
				UpdateInput: api.ModuleUpdateInput{Branch: "main", Space: new("gone")},
			},
		})
		return err
	}
	holding, release := make(chan struct{}), make(chan struct{})
	var (
		wg               sync.WaitGroup
		created, deleted error
	)
	wg.Go(func() {
		created = tx.Do(w.admin, q, tx.Options{}, func(ctx context.Context) error {
			err := create(ctx)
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
		_, deleted = d.Access.API().SpaceDelete(w.admin, api.SpaceDeleteRequestObject{SpaceId: "gone"})
	})
	awaitLockWait(ctx, t, q)
	close(release)
	wg.Wait()
	var orphans int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM modules m WHERE m.account_id = $1
		AND NOT EXISTS (SELECT FROM spaces s WHERE s.account_id = m.account_id AND s.id = m.space_id)`,
		acct).Scan(&orphans); err != nil {
		t.Fatal(err)
	}
	if orphans != 0 {
		t.Errorf("%d modules live in a deleted space: create = %v, delete = %v", orphans, created, deleted)
	}
	if created == nil && deleted == nil {
		t.Errorf("both the create and the space's delete succeeded")
	}

	module := func(ctx context.Context) error {
		_, err := d.Registry.API().ModuleCreate(ctx, api.ModuleCreateRequestObject{
			Body: &api.ModuleCreateInput{
				Provider: new(api.VCSProviderGIT), Repository: "infra", Name: new("edge"),
				RepositoryURL: new(urls["infra"]),
				UpdateInput:   api.ModuleUpdateInput{Branch: "main", Space: new("kept")},
			},
		})
		return err
	}
	stack := func(ctx context.Context) error {
		_, err := d.Stacks.API().StackCreate(ctx, api.StackCreateRequestObject{
			Body: &api.StackCreateRequest{Input: api.StackInput{
				Name: "terraform-default-edge", Repository: "infra", Branch: "main",
				Space: new("kept"), Provider: new(api.VCSProviderGIT),
			}},
		})
		return err
	}
	if m, s := idRace(t, w, module, stack); m != nil || s == nil {
		t.Errorf("a module committed first: module = %v, stack = %v", m, s)
	}
	for _, stmt := range []string{
		`DELETE FROM modules WHERE account_id = $1`, `DELETE FROM stacks WHERE account_id = $1`,
	} {
		if _, err := q.Exec(ctx, stmt, acct); err != nil {
			t.Fatal(err)
		}
	}
	if s, m := idRace(t, w, stack, module); s != nil || m == nil {
		t.Errorf("a stack committed first: stack = %v, module = %v", s, m)
	}
}

// idRace runs first in a transaction that, once first has written, waits
// until second, started then, waits on a lock, and answers both errors.
func idRace(t *testing.T, w holdWorld, first, second func(context.Context) error) (a, b error) {
	t.Helper()
	holding, release := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		a = tx.Do(w.admin, w.q, tx.Options{}, func(ctx context.Context) error {
			err := first(ctx)
			close(holding)
			if err != nil {
				return err
			}
			<-release
			return nil
		})
	})
	<-holding
	wg.Go(func() { b = second(w.admin) })
	awaitLockWait(t.Context(), t, w.q)
	close(release)
	wg.Wait()
	return a, b
}
