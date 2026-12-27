package app

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/test/deps"
)

// TestAccARunReachesTheNotificationPoliciesOfItsSpaceAndThoseAbove runs a
// real run update through every domain, with a policy in the run's space,
// in its parent and in a sibling, each reading fields only the run and its
// stack have.
func TestAccARunReachesTheNotificationPoliciesOfItsSpaceAndThoseAbove(t *testing.T) {
	w := newEventWorld(t)
	if _, err := w.q.Exec(t.Context(), `UPDATE spaces SET inherit_entities = true WHERE account_id = $1 AND parent_id IS NOT NULL`, w.acct); err != nil {
		t.Fatal(err)
	}
	policy := func(name, space string) string {
		t.Helper()
		answer, err := w.d.Policies.API().PolicyCreatev2(w.admin, api.PolicyCreatev2RequestObject{Body: &api.PolicyCreateInput{
			Name: name, Type: api.PolicyTypeNOTIFICATION, Space: &space,
			Body: `package infraweave
inbox contains {"title": sprintf("%s is %s", [input.run_updated.stack.id, input.run_updated.state])} if input.account.name == "hold"
`,
		}})
		if err != nil {
			t.Fatal(err)
		}
		created, ok := answer.(api.PolicyCreatev2201JSONResponse)
		if !ok {
			t.Fatalf("create %s: %#v", name, answer)
		}
		return created.Body.Id
	}
	own, above := policy("Own", "kept"), policy("Above", "hold")
	sibling := policy("Sibling", "gone")
	event := w.cancel(t, false)
	w.workers(t)
	if err := deps.Eventually(t.Context(), "the run update is routed", func(ctx context.Context) (bool, error) {
		var routed bool
		err := w.q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM routed_events WHERE account_id = $1 AND event_id = $2)`, w.acct, event.ID).Scan(&routed)
		return routed, err
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := w.q.Query(t.Context(), `SELECT policy_id FROM event_deliveries WHERE account_id = $1 AND event_id = $2 AND sink = 'inbox'`, w.acct, event.ID)
	if err != nil {
		t.Fatal(err)
	}
	reached, err := pgx.CollectRows(rows, pgx.RowTo[kernel.ULID])
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(reached))
	for i, id := range reached {
		got[i] = id.String()
	}
	want := []string{own, above}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the run reached %v, want its space's %s and its parent's %s, never its sibling's %s", got, own, above, sibling)
	}
}
