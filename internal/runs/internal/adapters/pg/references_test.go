package pg_test

import (
	"context"
	"encoding/json"
	"maps"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/iac/plan"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/runs/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/references"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// referenceRegistry is an expression registry with the output-reference
// surface as the stacks domain declares it.
func referenceRegistry(t *testing.T) *expr.Registry {
	t.Helper()
	r, err := expr.NewRegistry(expr.Defaults(), expr.Surface{
		Name: stacksapi.ReferenceSurface,
		Variables: []expr.Variable{
			{Name: stacksapi.ReferenceValue},
			{Name: stacksapi.ReferenceOutputs, Schema: json.RawMessage(`{"type": "object"}`)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestAccReferencedOutputsHandedAndCompared hands a dependant's run its
// upstream's outputs, a sensitive one's value too, records the digest of
// each value that is not sensitive, and skips the next run whose
// reference expression gives the same result although the output
// changed, moving on the one after, whose result differs.
func TestAccReferencedOutputsHandedAndCompared(t *testing.T) {
	c := newChained(t, "app")
	prefix := `value.split("-")[0]`
	c.depend("app", "network",
		stacksapi.Reference{OutputName: "vpc", InputName: "TF_VAR_prefix", Expression: &prefix, AddedAt: c.now.Add(-48 * time.Hour)},
		stacksapi.Reference{OutputName: "key", InputName: "TF_VAR_key", AddedAt: c.now.Add(-48 * time.Hour)},
	)
	for i, round := range []struct {
		vpc  string
		want kernel.RunState
	}{
		{`"vpc-1"`, kernel.RunStateReady},
		{`"vpc-2"`, kernel.RunStateSkipped},
		{`"net-3"`, kernel.RunStateReady},
	} {
		c.now = c.now.Add(time.Minute)
		root, _, err := c.create(t, kernel.RunTypeTracked, string(rune('a'+i)))
		if err != nil {
			t.Fatal(err)
		}
		outputs := map[string]plan.Output{
			"vpc": {Value: json.RawMessage(round.vpc)},
			"key": {Value: json.RawMessage(`"s3cret"`), Sensitive: true},
		}
		if err := c.in(t, func(ctx context.Context) error { return c.store.ReplaceOutputs(ctx, root, outputs) }); err != nil {
			t.Fatal(err)
		}
		c.end(t, root, kernel.RunStateFinished)
		c.walk(t, "app")
		apps := c.runsOn(t, "app")
		app := apps[len(apps)-1]
		if app.State != round.want {
			t.Fatalf("app's run %d is %s, want %s", i, app.State, round.want)
		}
		if app.State != kernel.RunStateReady {
			continue
		}
		var values []references.Value
		if err := c.in(t, func(ctx context.Context) error {
			values, err = c.chain.Inputs(ctx, app)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, v := range values {
			got[v.Reference.InputName] = v.Text
		}
		want := map[string]string{"TF_VAR_key": "s3cret", "TF_VAR_prefix": round.vpc[1:4]}
		if !maps.Equal(got, want) {
			t.Errorf("run %d's inputs = %v, want %v", i, got, want)
		}
		var digests map[string]string
		if err := c.db.QueryRow(t.Context(), `SELECT input_digests FROM runs WHERE account_id = $1 AND id = $2`,
			c.acct, app.ID).Scan(&digests); err != nil {
			t.Fatal(err)
		}
		if _, ok := digests["TF_VAR_prefix"]; !ok || len(digests) != 1 {
			t.Errorf("run %d recorded %v", i, digests)
		}
		c.end(t, app, kernel.RunStateFinished)
		// A worker's report would release the stack's lock with the end.
		if _, err := c.db.Exec(t.Context(), `DELETE FROM stack_run_locks WHERE account_id = $1 AND run_id = $2`,
			c.acct, app.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// TestAccReferencedOutputsUnavailable fails the reference reads and
// writes while PostgreSQL is unreachable.
func TestAccReferencedOutputsUnavailable(t *testing.T) {
	db := pool(t)
	store := pg.New(db, nil)
	db.Close()
	ctx := context.Background()
	acct, id := kernel.NewAccountID(), kernel.NewULID()
	if _, err := store.ReferencedOutputs(ctx, acct, []kernel.ULID{id}); err == nil {
		t.Error("ReferencedOutputs succeeded on a closed pool")
	}
	if err := store.RecordInputs(ctx, acct, id, map[string]string{}); err == nil {
		t.Error("RecordInputs succeeded on a closed pool")
	}
}
