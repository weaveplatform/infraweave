package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/app/config"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	opapi "github.com/weaveplatform/infraweave/internal/platform/gen/operator"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// shareWorld is holdWorld with a module of its account in the top space.
func shareWorld(t *testing.T) holdWorld {
	t.Helper()
	return shareWorldConfig(t, config.Defaults())
}

// shareWorldConfig is shareWorld of a server configured as c.
func shareWorldConfig(t *testing.T, c config.Config) holdWorld {
	t.Helper()
	w := newHoldWorldConfig(t, c)
	if _, err := w.q.Exec(t.Context(), `INSERT INTO modules (account_id, id, slug, name,
			terraform_provider, space_id, provider, repository, branch, workflow_tool)
		VALUES ($1, $2, 'terraform-aws-vpc', 'vpc', 'aws', $1, 'GIT', 'terraform-aws-vpc', 'main',
			'TERRAFORM_FOSS')`, w.acct, kernel.NewULID()); err != nil {
		t.Fatal(err)
	}
	return w
}

// TestAccModuleShareHoldRace checks the share's hold of its target space
// and the registry's space guard as the server wires access and the
// registry: a space delete that starts while a moduleShare transaction
// holds the space waits for it, and answers 422 once the share commits;
// when the transaction rolls back, the delete goes ahead.
func TestAccModuleShareHoldRace(t *testing.T) {
	ctx := t.Context()
	w := shareWorld(t)
	d, q := w.d, w.q
	// race shares the module to slug in a transaction, starts deleting
	// slug, and once the delete waits, commits or rolls back; it answers
	// the share's transaction's error and the delete's.
	race := func(slug string, commit bool) (shared, deleted error) {
		holding, release := make(chan struct{}), make(chan struct{})
		var (
			wg      sync.WaitGroup
			refused bool
		)
		wg.Go(func() {
			shared = tx.Do(w.admin, q, tx.Options{NoRetry: true}, func(ctx context.Context) error {
				_, err := d.Registry.API().ModuleShare(ctx, api.ModuleShareRequestObject{
					ModuleId: "terraform-aws-vpc",
					Body:     &api.ModuleShareInput{Spaces: []string{slug}, Accounts: []string{}},
				})
				refused = err != nil
				close(holding)
				if err != nil {
					return err //nolint:wrapcheck // the test reads it as it is
				}
				<-release
				if !commit {
					return errRollback
				}
				return nil
			})
		})
		<-holding
		if refused {
			wg.Wait()
			return shared, nil
		}
		wg.Go(func() {
			_, deleted = d.Access.API().SpaceDelete(w.admin, api.SpaceDeleteRequestObject{SpaceId: slug})
		})
		awaitLockWait(ctx, t, q)
		close(release)
		wg.Wait()
		return shared, deleted
	}

	shared, deleted := race("kept", true)
	if shared != nil {
		t.Fatalf("the share's transaction = %v", shared)
	}
	if p, ok := errors.AsType[*problem.Error](deleted); !ok || p.Problem.Status != http.StatusUnprocessableEntity {
		t.Errorf("deleting a space a committed share names = %v, want 422", deleted)
	}
	shared, deleted = race("gone", false)
	if !errors.Is(shared, errRollback) || deleted != nil {
		t.Errorf("after a rolled-back share: share = %v, delete = %v", shared, deleted)
	}
}

// TestAccModuleSharesPurgedWithTheirTargetAccount checks the registry's
// purge as the server wires it: once account.deleted is delivered for an
// account a module is shared to, the module has no share to it and its
// versions no consumer of it, and the module's other shares and consumers
// are unchanged.
func TestAccModuleSharesPurgedWithTheirTargetAccount(t *testing.T) {
	ctx := t.Context()
	db := sqltest.Open(t)
	q := db.Primary()
	events := testEvents(t, q)
	d, err := newDomains(unmetered, config.Defaults(), db, testKeyring(t, q), nil, nil, events, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Features.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	op := kernel.WithPrincipal(ctx, kernel.Principal{Kind: kernel.PrincipalOperator, Source: "api", Identity: "key"})
	account := func(slug string) kernel.AccountID {
		if _, err := d.Access.OperatorAPI().OrganizationCreate(op, opapi.OrganizationCreateRequestObject{
			Body: &opapi.OrganizationCreateInput{Slug: slug, Name: slug, Account: opapi.AccountInput{Slug: slug, Name: slug}},
		}); err != nil {
			t.Fatal(err)
		}
		var acct kernel.AccountID
		if err := q.QueryRow(ctx, `SELECT id FROM accounts WHERE slug = $1`, slug).Scan(&acct); err != nil {
			t.Fatal(err)
		}
		return acct
	}
	owner, consumer, kept := account("owner"), account("consumer"), account("kept")
	module := kernel.NewULID()
	if _, err := q.Exec(ctx, `INSERT INTO modules (account_id, id, slug, name, terraform_provider, space_id,
			provider, repository, branch, workflow_tool)
		VALUES ($1, $2, 'terraform-aws-vpc', 'vpc', 'aws', $1, 'GIT', 'terraform-aws-vpc', 'main', 'TERRAFORM_FOSS')`,
		owner, module); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO module_shares (account_id, id, module_id, target_space_id, target_account_id)
		VALUES ($1, gen_random_uuid(), $2, NULL, $3), ($1, gen_random_uuid(), $2, NULL, $4),
			($1, gen_random_uuid(), $2, $1, NULL)`, owner, module, consumer, kept); err != nil {
		t.Fatal(err)
	}
	release := kernel.NewULID()
	if _, err := q.Exec(ctx, `INSERT INTO module_versions (account_id, module_id, id, number, number_order, state, commit)
		VALUES ($1, $2, $3, '1.0.0', '\x00', 'ACTIVE', '{}')`, owner, module, release); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO module_version_consumers (account_id, module_id, version_id,
			consumer_account_id, stack_id, run_id, recorded_at)
		VALUES ($1, $2, $3, $4, gen_random_uuid(), gen_random_uuid(), now()),
			($1, $2, $3, $5, gen_random_uuid(), gen_random_uuid(), now())`,
		owner, module, release, consumer, kept); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Access.OperatorAPI().OrganizationDelete(op,
		opapi.OrganizationDeleteRequestObject{Organization: "consumer"}); err != nil {
		t.Fatal(err)
	}
	shares := func() string {
		var out string
		if err := q.QueryRow(ctx, `SELECT coalesce(string_agg(l, ',' ORDER BY l), '') FROM (SELECT CASE
				WHEN target_account_id = $2 THEN 'consumer' WHEN target_account_id = $3 THEN 'kept'
				WHEN target_space_id = $1 THEN 'top' END AS l
			FROM module_shares WHERE account_id = $1) s`, owner, consumer, kept).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	consumers := func() (n int) {
		if err := q.QueryRow(ctx, `SELECT count(*) FROM module_version_consumers WHERE account_id = $1`,
			owner).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	reg := queue.NewRegistry()
	if err := events.Register(reg); err != nil {
		t.Fatal(err)
	}
	cfg := queue.Defaults()
	cfg.PollInterval = 20 * time.Millisecond
	w := queue.NewWorkers(queue.New(q), reg, cfg, queue.AllowAll{}, nil, discard(), "test")
	running, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { w.Run(running) })
	t.Cleanup(func() {
		stop()
		wg.Wait()
	})
	deadline := time.After(15 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for shares() != "kept,top" || consumers() != 1 {
		select {
		case <-deadline:
			t.Fatalf("after the consumer's deletion the module's shares are %q, want kept,top, and its version has %d consumers, want 1",
				shares(), consumers())
		case <-tick.C:
		}
	}
}
