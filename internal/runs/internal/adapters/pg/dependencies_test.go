package pg_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/iac/plan"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/dependencies"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/references"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/schedule"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// graph is a stack dependency graph of fixed edges.
type graph struct {
	stacksapi.StackDependencies
	edges []stacksapi.Dependency
}

func (g *graph) DependsOn(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID][]stacksapi.Dependency, error) {
	out := map[kernel.ULID][]stacksapi.Dependency{}
	for _, e := range g.edges {
		if slices.Contains(ids, e.Stack.ID) {
			out[e.Stack.ID] = append(out[e.Stack.ID], e)
		}
	}
	return out, nil
}

func (g *graph) Downstream(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) ([]stacksapi.Dependency, error) {
	reached := slices.Clone(ids)
	var out []stacksapi.Dependency
	for changed := true; changed; {
		changed = false
		for _, e := range g.edges {
			if slices.Contains(reached, e.DependsOn.ID) && !slices.ContainsFunc(out, func(d stacksapi.Dependency) bool { return d.ID == e.ID }) {
				out, reached, changed = append(out, e), append(reached, e.Stack.ID), true
			}
		}
	}
	return out, nil
}

// chained is w with stacks named by slugs beside its own, network, each
// tracking a commit of its own, its lifecycle following edges, and a
// scheduler gating on them.
type chained struct {
	*world
	graph  *graph
	chain  *dependencies.Chain
	sched  *schedule.Scheduler
	stacks map[string]kernel.ULID
}

func newChained(t *testing.T, slugs ...string) *chained {
	t.Helper()
	w := newWorld(t)
	c := &chained{world: w, graph: &graph{}, stacks: map[string]kernel.ULID{"network": w.stack}}
	space := w.stacks.settings[w.stack].Space
	for _, slug := range slugs {
		id := kernel.NewULID()
		c.stacks[slug] = id
		w.stacks.settings[id] = stacksapi.Settings{
			Stack:  stacksapi.Stack{ID: id, Account: w.acct, Slug: slug, Name: strings.ToUpper(slug), Space: space},
			Branch: "main", TrackedCommit: &stacksapi.Commit{Hash: slug + "-head", Timestamp: w.now},
		}
	}
	resolver := references.New(w.store)
	resolver.BindExpressions(referenceRegistry(t))
	c.chain = dependencies.New(dependencies.Deps{
		Store: w.store, Graph: c.graph, Stacks: w.stacks, Creator: w.lc, References: resolver,
	})
	w.lc.BindChain(c.chain)
	c.sched = schedule.New(schedule.Deps{
		DB: w.db, Store: w.store, Stacks: w.stacks, Lifecycle: w.lc, Queue: w.jobs, Upstreams: c.chain,
	})
	return c
}

// depend makes dependant depend on upstream through refs.
func (c *chained) depend(dependant, upstream string, refs ...stacksapi.Reference) {
	c.graph.edges = append(c.graph.edges, stacksapi.Dependency{
		ID: kernel.NewULID(), Stack: c.world.stacks.settings[c.stacks[dependant]].Stack,
		DependsOn: c.world.stacks.settings[c.stacks[upstream]].Stack, References: refs,
	})
}

// runsOn reads the runs of slug's stack, oldest first.
func (c *chained) runsOn(t *testing.T, slug string) []lifecycle.Run {
	t.Helper()
	var ids []kernel.ULID
	rows, err := c.db.Query(t.Context(), `SELECT id FROM runs WHERE account_id = $1 AND stack_id = $2 ORDER BY id`,
		c.acct, c.stacks[slug])
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id kernel.ULID
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := make([]lifecycle.Run, len(ids))
	for i, id := range ids {
		if err := c.in(t, func(ctx context.Context) error {
			var err error
			out[i], err = c.store.Lock(ctx, c.acct, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// walk runs the scheduler over slug's stack.
func (c *chained) walk(t *testing.T, slug string) {
	t.Helper()
	if err := c.walked(t.Context(), slug); err != nil {
		t.Fatal(err)
	}
}

// walked runs the scheduler over slug's stack in a transaction of its own.
func (c *chained) walked(ctx context.Context, slug string) error {
	return tx.Do(ctx, c.db, tx.Options{Serializable: true}, func(ctx context.Context) error {
		return c.sched.Schedule(ctx, c.acct, c.stacks[slug])
	})
}

// end sets run's state to state as a worker's reports would leave it.
func (c *chained) end(t *testing.T, run lifecycle.Run, state kernel.RunState) {
	t.Helper()
	if _, err := c.db.Exec(t.Context(), `UPDATE runs SET state = $3 WHERE account_id = $1 AND id = $2`,
		c.acct, run.ID, string(state)); err != nil {
		t.Fatal(err)
	}
}

// TestAccDependantRunsCreatedWithTheirUpstream creates a chain's runs in
// the upstream run's transaction, each on its stack's tracked commit,
// waiting for its upstream, in the first run's workflow; a rolled back
// creation leaves none, and a run created unchained follows no edge. The
// views and the policy trigger chain answer the chain.
func TestAccDependantRunsCreatedWithTheirUpstream(t *testing.T) {
	c := newChained(t, "app", "edge")
	c.depend("app", "network", stacksapi.Reference{OutputName: "vpc", InputName: "TF_VAR_vpc"})
	c.depend("edge", "app")
	root, _, err := c.create(t, kernel.RunTypeTracked, "a")
	if err != nil {
		t.Fatal(err)
	}
	apps, edges := c.runsOn(t, "app"), c.runsOn(t, "edge")
	if len(apps) != 1 || len(edges) != 1 {
		t.Fatalf("%d app runs and %d edge runs, want one each", len(apps), len(edges))
	}
	app, edge := apps[0], edges[0]
	if app.TriggeredBy != "dependencies/network" || app.Commit.Hash != "app-head" || app.Commit.Branch != "main" ||
		app.WorkflowID() != root.ID || edge.TriggeredBy != "dependencies/app" || edge.WorkflowID() != root.ID ||
		root.WorkflowID() != root.ID || app.State != kernel.RunStateQueued {
		t.Errorf("the chain's runs: app %+v, edge %+v", app, edge)
	}
	if s := c.steps(t, app.ID); len(s) != 1 || s[0].Note == nil ||
		*s[0].Note != "waits for run "+root.ID.String()+" of stack network, QUEUED" {
		t.Errorf("app's history = %+v", s)
	}

	var chain []policyapi.TriggerFacts
	if err := c.in(t, func(ctx context.Context) error {
		chain, err = c.store.TriggerChain(ctx, edge)
		return err
	}); err != nil || !slices.Equal(chain, []policyapi.TriggerFacts{{Run: app.ID, Stack: "app"}, {Run: root.ID, Stack: "network"}}) {
		t.Errorf("edge's trigger chain = %+v, %v", chain, err)
	}

	a := c.access()
	reader := read.New(read.Deps{DB: c.db, Store: c.store, Stacks: c.world.stacks, Spaces: a, Authz: a, Chains: c.store})
	p := kernel.Principal{AccountID: c.acct, Login: "alice"}
	var views []read.View
	if err := c.in(t, func(ctx context.Context) error {
		views, err = reader.Views(ctx, p, root, app)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if ch := views[0].Chain; len(ch.DependsOn) != 0 || len(ch.DependedOnBy) != 1 || ch.DependedOnBy[0].Run != app.ID ||
		ch.DependedOnBy[0].Stack.Slug != "app" || len(ch.Triggered) != 1 {
		t.Errorf("root's chain = %+v", ch)
	}
	if ch := views[1].Chain; len(ch.DependsOn) != 1 || ch.DependsOn[0].Run != root.ID || len(ch.DependedOnBy) != 1 {
		t.Errorf("app's chain = %+v", ch)
	}
	a.withheld = map[kernel.ULID][]accessapi.Action{c.world.stacks.settings[c.stack].Space: {accessapi.ActionSpaceRead}}
	if err := c.in(t, func(ctx context.Context) error {
		views, err = reader.Views(ctx, p, app)
		return err
	}); err != nil || len(views[0].Chain.DependsOn) != 0 {
		t.Errorf("an unreadable upstream shows as %+v, %v", views[0].Chain, err)
	}

	before := len(c.runsOn(t, "app"))
	err = c.in(t, func(ctx context.Context) error {
		if _, _, err := c.lc.Create(ctx, lifecycle.NewRun{
			Account: c.acct, Stack: c.stack, Type: kernel.RunTypeTracked, Commit: stacksapi.Commit{Hash: "b"},
			Actor: lifecycle.Actor{Login: "alice"},
		}); err != nil {
			return err
		}
		return errInjected
	})
	if err == nil || len(c.runsOn(t, "app")) != before {
		t.Errorf("a rolled back creation left %d app runs, want %d", len(c.runsOn(t, "app")), before)
	}
	if err := c.in(t, func(ctx context.Context) error {
		_, _, err := c.lc.Create(ctx, lifecycle.NewRun{
			Account: c.acct, Stack: c.stack, Type: kernel.RunTypeTracked, Commit: stacksapi.Commit{Hash: "c"},
			Actor: lifecycle.Actor{Login: "alice"}, Unchained: true,
		})
		return err
	}); err != nil || len(c.runsOn(t, "app")) != before {
		t.Errorf("an unchained run created app runs: %d, %v", len(c.runsOn(t, "app")), err)
	}
}

// TestAccDependantSkippedAfterItsUpstreamEnds keeps a dependant QUEUED
// while its upstream runs and, once the upstream is canceled, skips it
// and then its own dependant, each with a note naming its upstream.
func TestAccDependantSkippedAfterItsUpstreamEnds(t *testing.T) {
	c := newChained(t, "app", "edge")
	c.depend("app", "network")
	c.depend("edge", "app")
	root, _, err := c.create(t, kernel.RunTypeTracked, "a")
	if err != nil {
		t.Fatal(err)
	}
	c.walk(t, "app")
	app := c.runsOn(t, "app")[0]
	if app.State != kernel.RunStateQueued {
		t.Fatalf("app's run is %s while its upstream waits, want QUEUED", app.State)
	}
	if _, err := c.db.Exec(t.Context(), `DELETE FROM jobs WHERE account_id = $1`, c.acct); err != nil {
		t.Fatal(err)
	}
	c.mustMove(t, root, kernel.RunStateCanceled, machine.DriverAPI)
	if n := c.scheduled(t, "app"); n != 1 {
		t.Errorf("the upstream's end enqueued %d walks of app, want 1", n)
	}
	c.walk(t, "app")
	c.walk(t, "edge")
	app, edge := c.runsOn(t, "app")[0], c.runsOn(t, "edge")[0]
	if app.State != kernel.RunStateSkipped || edge.State != kernel.RunStateSkipped {
		t.Fatalf("app is %s and edge %s, want both SKIPPED", app.State, edge.State)
	}
	if s := c.steps(t, app.ID); *s[len(s)-1].Note != "upstream run "+root.ID.String()+" of stack network ended CANCELED" {
		t.Errorf("app's skip note = %q", *s[len(s)-1].Note)
	}
}

// scheduled counts slug's pending run.schedule jobs.
func (c *chained) scheduled(t *testing.T, slug string) int {
	t.Helper()
	var n int
	if err := c.db.QueryRow(t.Context(), `SELECT count(*) FROM jobs WHERE kind = $1 AND unique_key = $2
		AND state = 'pending'`, lifecycle.ScheduleKind.Name, "stack:"+c.stacks[slug].String()).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestAccDependantReleasedOnChangedOutputs moves a dependant on when its
// upstream's apply changed a referenced output, and skips the next one,
// whose upstream wrote the same value.
func TestAccDependantReleasedOnChangedOutputs(t *testing.T) {
	c := newChained(t, "app")
	c.depend("app", "network", stacksapi.Reference{OutputName: "vpc", InputName: "TF_VAR_vpc", AddedAt: c.now.Add(-48 * time.Hour)})
	outputs := map[string]plan.Output{"vpc": {Value: json.RawMessage(`"vpc-1"`)}}
	for i, want := range []kernel.RunState{kernel.RunStateReady, kernel.RunStateSkipped} {
		c.now = c.now.Add(time.Minute)
		root, _, err := c.create(t, kernel.RunTypeTracked, string(rune('a'+i)))
		if err != nil {
			t.Fatal(err)
		}
		if err := c.in(t, func(ctx context.Context) error { return c.store.ReplaceOutputs(ctx, root, outputs) }); err != nil {
			t.Fatal(err)
		}
		c.end(t, root, kernel.RunStateFinished)
		c.walk(t, "app")
		apps := c.runsOn(t, "app")
		app := apps[len(apps)-1]
		if app.State != want {
			t.Errorf("app's run %d is %s, want %s", i, app.State, want)
		}
		c.end(t, app, kernel.RunStateFinished)
	}
}

// TestAccDependantReleasedOnceByConcurrentWalks finishes both upstreams
// of a shared dependant and walks its stack twice at once: it moves to
// READY once.
func TestAccDependantReleasedOnceByConcurrentWalks(t *testing.T) {
	c := newChained(t, "left", "right", "shared")
	c.depend("left", "network")
	c.depend("right", "network")
	c.depend("shared", "left")
	c.depend("shared", "right")
	if _, _, err := c.create(t, kernel.RunTypeTracked, "a"); err != nil {
		t.Fatal(err)
	}
	shared := c.runsOn(t, "shared")
	if len(shared) != 1 {
		t.Fatalf("%d runs of the shared dependant, want 1", len(shared))
	}
	c.end(t, c.runsOn(t, "left")[0], kernel.RunStateFinished)
	c.walk(t, "shared")
	if got := c.runsOn(t, "shared")[0].State; got != kernel.RunStateQueued {
		t.Fatalf("the shared run is %s with one upstream running, want QUEUED", got)
	}
	c.end(t, c.runsOn(t, "right")[0], kernel.RunStateFinished)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Go(func() { errs <- c.walked(t.Context(), "shared") })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if s := c.steps(t, shared[0].ID); len(s) != 2 || s[1].State != string(kernel.RunStateReady) {
		t.Errorf("the shared run's history = %+v, want QUEUED then READY", s)
	}
}
