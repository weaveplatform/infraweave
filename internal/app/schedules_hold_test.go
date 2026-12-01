package app

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// TestAccSchedulesHoldRace checks the schedules domain's stack hold and
// guard as the server wires them: a stack delete that starts while a
// schedule's create holds the stack waits for it, and once the create
// commits, the delete removes the schedule with the stack. A move keeps a
// stack's schedules, and a create on a deleted stack answers 404.
func TestAccSchedulesHoldRace(t *testing.T) {
	ctx := t.Context()
	w := newHoldWorld(t)
	d, q, acct := w.d, w.q, w.acct
	in := func(name, space string) api.StackInput {
		return api.StackInput{
			Name: name, Repository: "infra", Branch: "main", Space: &space,
			Provider: new(api.VCSProviderGIT),
		}
	}
	for _, name := range []string{"moved", "deleted"} {
		if _, err := d.Stacks.API().StackCreate(w.admin, api.StackCreateRequestObject{
			Body: &api.StackCreateRequest{Input: in(name, "gone")},
		}); err != nil {
			t.Fatal(err)
		}
	}
	schedule := func(ctx context.Context, slug string) error {
		_, err := d.Schedules.API().StackScheduledDeleteCreate(ctx,
			api.StackScheduledDeleteCreateRequestObject{
				StackId: slug, Body: &api.ScheduledDeleteInput{TimestampSchedule: new(int32(2_000_000_000))},
			})
		return err
	}
	rows := func(slug string) int {
		var n int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM scheduled_jobs j
			JOIN stacks s ON s.account_id = j.account_id AND s.id = j.stack_id
			WHERE j.account_id = $1 AND s.slug = $2`, acct, slug).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	all := func() int {
		var n int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM scheduled_jobs WHERE account_id = $1`,
			acct).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	holding, release := make(chan struct{}), make(chan struct{})
	var (
		wg               sync.WaitGroup
		created, deleted error
	)
	wg.Go(func() {
		created = tx.Do(w.admin, q, tx.Options{}, func(ctx context.Context) error {
			err := schedule(ctx, "deleted")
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
		_, deleted = d.Stacks.API().StackDelete(w.admin,
			api.StackDeleteRequestObject{StackId: "deleted"})
	})
	awaitLockWait(ctx, t, q)
	close(release)
	wg.Wait()
	if created != nil || deleted != nil {
		t.Fatalf("create = %v, delete = %v", created, deleted)
	}
	if n := all(); n != 0 {
		t.Errorf("%d schedules outlive their deleted stack", n)
	}

	err := schedule(w.admin, "deleted")
	if p, ok := errors.AsType[*problem.Error](err); !ok || p.Problem.Status != http.StatusNotFound {
		t.Errorf("a schedule on a deleted stack = %v, want 404", err)
	}

	if err := schedule(w.admin, "moved"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Stacks.API().StackUpdate(w.admin, api.StackUpdateRequestObject{
		StackId: "moved", Body: new(in("moved", "kept")),
	}); err != nil {
		t.Fatalf("moving a scheduled stack = %v", err)
	}
	if n := rows("moved"); n != 1 {
		t.Errorf("the moved stack keeps %d schedules, want 1", n)
	}
}
