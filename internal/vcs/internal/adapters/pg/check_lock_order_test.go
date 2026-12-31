package pg_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/test/deps"
)

func TestAccCommitCheckParentLockPrecedesDependentRows(t *testing.T) {
	for _, operation := range []string{"selection", "reporting"} {
		t.Run(operation, func(t *testing.T) {
			w := newCheckWorld(t)
			ctx := t.Context()
			native := lifecycle.Repository{Repository: vcsapi.Repository{ID: "7", Namespace: "acme", Name: "infra"}, ObservedAt: w.now}
			if err := w.f.store.PutRepositoryIdentity(ctx, w.f.acct, w.b.Integration, native); err != nil {
				t.Fatal(err)
			}
			w.b.RepositoryID = native.ID
			if operation == "reporting" {
				w.enqueue(t, w.b, 1)
			}
			connection, err := w.f.db.Acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Release()
			owner, err := connection.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = owner.Rollback(ctx) }()
			if _, err := owner.Exec(ctx, `SELECT id FROM vcs_integrations WHERE account_id=$1 AND id=$2 FOR UPDATE`, w.b.Account, w.b.Integration); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			if operation == "selection" {
				go func() {
					done <- tx.Do(ctx, w.f.db, tx.Options{NoRetry: true}, func(ctx context.Context) error {
						b, err := w.f.store.ResolveCheckRepository(ctx, w.b)
						if err != nil {
							return err
						}
						_, err = w.f.store.BindCheck(ctx, b)
						return err
					})
				}()
			} else {
				job := w.claim(t)
				go func() { done <- w.service.Checked(ctx, job) }()
			}
			waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			blocked := deps.Eventually(waitCtx, "check waits for the integration before taking dependent holds", func(ctx context.Context) (bool, error) {
				var waits bool
				err := w.f.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`, connection.Conn().PgConn().PID()).Scan(&waits)
				return waits, err
			})
			_, err = owner.Exec(ctx, `SET LOCAL lock_timeout='500ms'`)
			if err == nil && blocked == nil {
				if operation == "selection" {
					_, err = owner.Exec(ctx, `UPDATE vcs_repository_map SET name='renamed' WHERE account_id=$1 AND integration_id=$2`, w.b.Account, w.b.Integration)
				} else {
					_, err = owner.Exec(ctx, `DELETE FROM vcs_integrations WHERE account_id=$1 AND id=$2`, w.b.Account, w.b.Integration)
				}
			}
			if err == nil && blocked == nil {
				err = owner.Commit(ctx)
			} else {
				_ = owner.Rollback(ctx)
			}
			workerErr := <-done
			if blocked != nil || err != nil || workerErr != nil {
				t.Fatal("integration-first update/delete was blocked by a dependent check hold", blocked, err, workerErr)
			}
			if operation == "selection" {
				got, err := w.f.store.CheckBinding(ctx, w.b.Account, w.b.Key)
				if err != nil || got.Repository != "renamed" {
					t.Fatal("selection retained pre-lock coordinates", fmt.Sprint(got), err)
				}
			} else if w.checks.calls != 0 {
				t.Fatal("deleted integration issued a native effect", w.checks.calls)
			}
		})
	}
}

func TestAccCommitCheckIntegrationHoldFencesDefaultChanges(t *testing.T) {
	w := newCheckWorld(t)
	ctx := t.Context()
	connection, err := w.f.db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Release()
	held, release, owner := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		owner <- tx.Do(ctx, connection, tx.Options{}, func(ctx context.Context) error {
			if found, err := w.f.store.HoldCheckIntegration(ctx, w.b.Account, w.b.Integration); err != nil || !found {
				return fmt.Errorf("integration hold: found=%v: %w", found, err)
			}
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	changed := make(chan error, 1)
	go func() {
		_, err := w.f.db.Exec(ctx, `UPDATE vcs_integrations SET is_default=NOT is_default WHERE account_id=$1 AND id=$2`, w.b.Account, w.b.Integration)
		changed <- err
	}()
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	blocked := deps.Eventually(waitCtx, "effective default cannot change during first binding/reporting", func(ctx context.Context) (bool, error) {
		var waits bool
		err := w.f.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`, connection.Conn().PgConn().PID()).Scan(&waits)
		return waits, err
	})
	close(release)
	if err := <-owner; err != nil {
		t.Fatal(err)
	}
	if err := <-changed; err != nil {
		t.Fatal(err)
	}
	if blocked != nil {
		t.Fatal(blocked)
	}
}

// waiting waits until n sessions of the database wait for another's lock.
func (w *checkWorld) waiting(t *testing.T, n int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := deps.Eventually(ctx, fmt.Sprintf("%d sessions wait for a lock", n), func(ctx context.Context) (bool, error) {
		var got int
		err := w.f.db.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname=current_database() AND cardinality(pg_blocking_pids(pid))>0`).Scan(&got)
		return got == n, err
	}); err != nil {
		t.Fatal(err)
	}
}

// The update of a check waits for the check's resource before its report
// starts. When the resource is released, the update goes on first, while the
// report holds or waits for the job that the update coalesces onto.
func TestAccACheckReportAndItsUpdateDoNotDeadlock(t *testing.T) {
	w := newCheckWorld(t)
	ctx := t.Context()
	w.enqueue(t, w.b, 1)
	job := w.claim(t)
	w.state(w.b.Run, kernel.RunStatePlanning, 3)
	target := w.target(t, w.b, "infraweave/"+w.b.Slug, false, 3)

	gate, err := w.f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gate.Rollback(ctx) }()
	if _, err := gate.Exec(ctx, `SELECT 1 FROM vcs_check_resources WHERE account_id=$1 FOR UPDATE`, w.b.Account); err != nil {
		t.Fatal(err)
	}
	updated, reported := make(chan error, 1), make(chan error, 1)
	go func() {
		updated <- tx.Do(ctx, w.f.db, tx.Options{NoRetry: true}, func(ctx context.Context) error { return w.service.Enqueue(ctx, target) })
	}()
	w.waiting(t, 1)
	go func() { reported <- w.service.Checked(ctx, job) }()
	w.waiting(t, 2)
	if err := gate.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if update, report := <-updated, <-reported; update != nil || report != nil {
		t.Fatalf("the update answered %v and the report %v", update, report)
	}
	// The update that arrived while the report ran is reported after it.
	w.report(t)
	var sequence int64
	if err := w.f.db.QueryRow(ctx, `SELECT sequence FROM vcs_check_resources WHERE account_id=$1`, w.b.Account).Scan(&sequence); err != nil || sequence != 3 {
		t.Fatalf("the check stands at sequence %d (%v), want 3", sequence, err)
	}
}
