package dependencies

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// TriggerPrefix starts the triggered_by of a run its upstream run's
// creation created, which names the upstream's stack after it.
//
// ref: decision 0009 § "Evaluation points"
const TriggerPrefix = "dependencies/"

// Link is one edge between two runs of a dependency chain, seen from one
// end: ID is the edge's, and Run, Stack, State and UpdatedAt are the run
// at the other end. Changed names the outputs the other run's apply
// created, changed or removed, nil when it wrote none.
type Link struct {
	ID        kernel.ULID
	Run       kernel.ULID
	Stack     kernel.ULID
	State     kernel.RunState
	UpdatedAt time.Time
	Changed   []string
}

// Store is the chain's storage port. Each method joins the transaction
// its context carries.
type Store interface {
	// Link records that acct's run waits for each of upstreams, in the
	// chain whose first run is workflow.
	Link(ctx context.Context, acct kernel.AccountID, run, workflow kernel.ULID, upstreams []kernel.ULID) error
	// Upstreams reads the runs each of acct's runs waits for, by run ID.
	Upstreams(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]Link, error)
	// Downstreams reads the runs that wait for each of acct's runs, by
	// run ID.
	Downstreams(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]Link, error)
	// LastFinished reads when acct's stack's latest FINISHED TRACKED run
	// created before before was created, and whether it has one.
	LastFinished(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, before time.Time) (time.Time, bool, error)
}

// Creator creates a run; *lifecycle.Lifecycle is one.
type Creator interface {
	Create(ctx context.Context, n lifecycle.NewRun) (lifecycle.Run, bool, error)
}

// Deps are what the chain reads and writes through. Spaces, when set,
// holds each dependant's space as a creation of its run does.
type Deps struct {
	Store   Store
	Graph   stacksapi.StackDependencies
	Stacks  stacksapi.Stacks
	Spaces  accessapi.Spaces
	Creator Creator
}

// Chain creates dependants' runs with their upstream's and decides when
// each moves on.
//
// ref: report 18 § "4.4 Run ordering and states"
type Chain struct{ d Deps }

var _ lifecycle.Chain = (*Chain)(nil)

// New returns the chain over d.
func New(d Deps) *Chain { return &Chain{d: d} }

// Follow creates, in the transaction ctx carries, the TRACKED run of each
// stack that depends on a stack of roots, directly or through others, on
// the stack's tracked commit, waiting in QUEUED for the runs of its
// upstreams in the chain: a stack reached through several upstreams gets
// one run that waits for them all. A root that is itself a dependant of
// another root waits for it in place of a new run. A stack with no
// commit, or one that is disabled, being deleted or locked, gets no run,
// and nor does a stack reached only through it. Each run's triggered_by
// names its first upstream's stack, its first transition's note each
// upstream run and its state, its priority the one its upstream runs
// share, normal when they differ or on the public pool, and its force
// apply CASCADE when an upstream run's is.
func (c *Chain) Follow(ctx context.Context, roots []lifecycle.Run) error {
	roots = slices.DeleteFunc(slices.Clone(roots), func(r lifecycle.Run) bool {
		return r.Type != kernel.RunTypeTracked
	})
	if len(roots) == 0 {
		return nil
	}
	acct := roots[0].Account
	runOf := make(map[kernel.ULID]lifecycle.Run, len(roots))
	ids := make([]kernel.ULID, 0, len(roots))
	for _, r := range roots {
		runOf[r.Stack] = r
		ids = append(ids, r.Stack)
	}
	edges, err := c.d.Graph.Downstream(ctx, acct, ids)
	if err != nil {
		return fmt.Errorf("runs: read the dependants of the run's stack: %w", err)
	}
	if len(edges) == 0 {
		return nil
	}
	ups := map[kernel.ULID][]stacksapi.Stack{}
	stacks := map[kernel.ULID]stacksapi.Stack{}
	for _, e := range edges {
		ups[e.Stack.ID] = append(ups[e.Stack.ID], e.DependsOn)
		stacks[e.Stack.ID], stacks[e.DependsOn.ID] = e.Stack, e.DependsOn
	}
	order := topological(ups, stacks)
	settings, err := c.lock(ctx, acct, order, runOf)
	if err != nil {
		return err
	}
	for _, stack := range order {
		var awaited []lifecycle.Run
		for _, up := range ups[stack] {
			if r, ok := runOf[up.ID]; ok {
				awaited = append(awaited, r)
			}
		}
		if len(awaited) == 0 {
			continue
		}
		// The first awaited run is the direct upstream a trigger chain
		// names, the one with the lowest ID, as the store reads it back.
		slices.SortFunc(awaited, func(a, b lifecycle.Run) int { return cmp.Compare(a.ID.String(), b.ID.String()) })
		workflow := awaited[0].WorkflowID()
		if root, ok := runOf[stack]; ok {
			if err := c.link(ctx, root, workflow, awaited); err != nil {
				return err
			}
			continue
		}
		run, ok, err := c.create(ctx, settings[stack], stacks, workflow, awaited)
		if err != nil {
			return err
		}
		if ok {
			runOf[stack] = run
		}
	}
	return nil
}

// lock locks the rows of the stacks of order that no root runs on, in ID
// order, so two chains reaching the same stacks wait on each other rather
// than deadlock, holding each one's space first, and answers their
// settings.
func (c *Chain) lock(ctx context.Context, acct kernel.AccountID, order []kernel.ULID, runOf map[kernel.ULID]lifecycle.Run) (map[kernel.ULID]stacksapi.Settings, error) {
	sorted := slices.DeleteFunc(slices.Clone(order), func(id kernel.ULID) bool {
		_, root := runOf[id]
		return root
	})
	slices.SortFunc(sorted, func(a, b kernel.ULID) int { return cmp.Compare(a.String(), b.String()) })
	out := make(map[kernel.ULID]stacksapi.Settings, len(sorted))
	for _, id := range sorted {
		if c.d.Spaces != nil {
			st, err := c.d.Stacks.Get(ctx, acct, id)
			if err != nil {
				return nil, fmt.Errorf("runs: read dependant stack %s: %w", id, err)
			}
			if err := c.d.Spaces.Hold(ctx, acct, st.Space); err != nil {
				return nil, fmt.Errorf("runs: hold the space of dependant stack %s: %w", id, err)
			}
		}
		st, err := c.d.Stacks.LockForRun(ctx, acct, id)
		if err != nil {
			return nil, fmt.Errorf("runs: lock dependant stack %s: %w", id, err)
		}
		out[id] = st
	}
	return out, nil
}

// create creates st's run waiting for awaited, in the chain workflow,
// and reports whether st takes one.
func (c *Chain) create(
	ctx context.Context,
	st stacksapi.Settings,
	stacks map[kernel.ULID]stacksapi.Stack,
	workflow kernel.ULID,
	awaited []lifecycle.Run,
) (lifecycle.Run, bool, error) {
	commit := st.TrackedCommit
	if commit == nil {
		commit = st.TrackedBranchHead
	}
	if commit == nil || st.Disabled || st.Deleting || st.Lock != nil {
		return lifecycle.Run{}, false, nil
	}
	at := *commit
	at.Branch = st.Branch
	priority, force := kernel.RunPriorityNormal, ""
	notes := make([]string, len(awaited))
	for i, r := range awaited {
		if i == 0 {
			priority = r.Priority
		} else if r.Priority != priority {
			priority = kernel.RunPriorityNormal
		}
		if r.ForceApply == ForceCascade {
			force = ForceCascade
		}
		notes[i] = fmt.Sprintf("waits for run %s of stack %s, %s", r.ID, stacks[r.Stack].Slug, r.State)
	}
	if st.WorkerPool == nil {
		// The public pool takes normal priority alone.
		priority = kernel.RunPriorityNormal
	}
	run, _, err := c.d.Creator.Create(ctx, lifecycle.NewRun{
		Account: awaited[0].Account, Stack: st.ID, Type: kernel.RunTypeTracked, Commit: at,
		Actor:    lifecycle.Actor{Login: TriggerPrefix + stacks[awaited[0].Stack].Slug},
		Priority: priority, ForceApply: force, Note: strings.Join(notes, "; "),
		Workflow: &workflow, Unchained: true, AlwaysCreate: true,
	})
	if err != nil {
		return lifecycle.Run{}, false, fmt.Errorf("runs: create the run of dependant stack %s: %w", st.Slug, err)
	}
	return run, true, c.link(ctx, run, workflow, awaited)
}

// link records that run waits for awaited in the chain workflow.
func (c *Chain) link(ctx context.Context, run lifecycle.Run, workflow kernel.ULID, awaited []lifecycle.Run) error {
	ids := make([]kernel.ULID, len(awaited))
	for i, r := range awaited {
		ids[i] = r.ID
	}
	//nolint:wrapcheck // the store names the write
	return c.d.Store.Link(ctx, run.Account, run.ID, workflow, ids)
}

// ForceCascade is the force-apply mode that a dependant's run inherits;
// SINGLE forces only the run it is set on.
//
// ref: report 18 § "5. Force apply"
const ForceCascade = "CASCADE"

// topological orders the dependants of ups, each after every upstream
// it has among them, ties by slug, so a run is created after the runs
// it waits for. The graph is acyclic, so every dependant is ordered.
func topological(ups map[kernel.ULID][]stacksapi.Stack, stacks map[kernel.ULID]stacksapi.Stack) []kernel.ULID {
	pending := make(map[kernel.ULID]int, len(ups))
	downs := map[kernel.ULID][]kernel.ULID{}
	for id, us := range ups {
		for _, u := range us {
			if _, dependant := ups[u.ID]; dependant {
				pending[id]++
				downs[u.ID] = append(downs[u.ID], id)
			}
		}
	}
	bySlug := func(a, b kernel.ULID) int { return cmp.Compare(stacks[a].Slug, stacks[b].Slug) }
	var ready []kernel.ULID
	for id := range ups {
		if pending[id] == 0 {
			ready = append(ready, id)
		}
	}
	out := make([]kernel.ULID, 0, len(ups))
	for len(ready) > 0 {
		slices.SortFunc(ready, bySlug)
		id := ready[0]
		ready = ready[1:]
		out = append(out, id)
		for _, d := range downs[id] {
			if pending[d]--; pending[d] == 0 {
				ready = append(ready, d)
			}
		}
	}
	return out
}

// Waiting lists, in the transaction ctx carries, the stacks of the runs
// waiting in QUEUED for run, each once.
func (c *Chain) Waiting(ctx context.Context, run lifecycle.Run) ([]kernel.ULID, error) {
	downs, err := c.d.Store.Downstreams(ctx, run.Account, []kernel.ULID{run.ID})
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	var out []kernel.ULID
	for _, l := range downs[run.ID] {
		if l.State == kernel.RunStateQueued && !slices.Contains(out, l.Stack) {
			out = append(out, l.Stack)
		}
	}
	return out, nil
}

// Gate is what a QUEUED run's upstream runs decide of it: Waiting while
// one has not ended, else Skip, the note it ends SKIPPED with, empty when
// it moves on.
type Gate struct {
	Waiting bool
	Skip    string
}

// Gates reads, in the transaction ctx carries, the gate of each of runs
// that waits for upstream runs; a run that waits for none is absent. Once
// every upstream run has ended, a run whose upstream did not finish is
// skipped naming it. Otherwise a run moves on when a dependency of its
// stack on an upstream run's stack triggers always, has a reference that
// triggers always, has no references, or has a reference added since the
// stack last finished a run or whose output the upstream's apply created,
// changed or removed; a run none moves on is skipped.
//
// ref: decision 0008 § "From QUEUED to READY"
// ref: report 18 § "4.4 Run ordering and states"
func (c *Chain) Gates(ctx context.Context, acct kernel.AccountID, runs []lifecycle.Run) (map[kernel.ULID]Gate, error) {
	ids := make([]kernel.ULID, len(runs))
	for i, r := range runs {
		ids[i] = r.ID
	}
	ups, err := c.d.Store.Upstreams(ctx, acct, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := map[kernel.ULID]Gate{}
	for _, run := range runs {
		links := ups[run.ID]
		if len(links) == 0 {
			continue
		}
		gate, err := c.gate(ctx, run, links)
		if err != nil {
			return nil, err
		}
		out[run.ID] = gate
	}
	return out, nil
}

// gate is run's gate over its upstream links.
func (c *Chain) gate(ctx context.Context, run lifecycle.Run, links []Link) (Gate, error) {
	for _, l := range links {
		if !l.State.Terminal() {
			return Gate{Waiting: true}, nil
		}
	}
	for _, l := range links {
		if l.State != kernel.RunStateFinished {
			st, err := c.d.Stacks.Get(ctx, run.Account, l.Stack)
			if err != nil && !errors.Is(err, stacksapi.ErrNotFound) {
				return Gate{}, fmt.Errorf("runs: read upstream stack %s: %w", l.Stack, err)
			}
			return Gate{Skip: fmt.Sprintf("upstream run %s of stack %s ended %s", l.Run, cmp.Or(st.Slug, l.Stack.String()), l.State)}, nil
		}
	}
	triggered, err := c.triggered(ctx, run, links)
	if err != nil || triggered {
		return Gate{}, err
	}
	return Gate{Skip: "no output the stack references changed in its upstream runs"}, nil
}

// triggered reports whether a dependency of run's stack on the stack of
// one of links, all FINISHED, triggers run.
func (c *Chain) triggered(ctx context.Context, run lifecycle.Run, links []Link) (bool, error) {
	deps, err := c.d.Graph.DependsOn(ctx, run.Account, []kernel.ULID{run.Stack})
	if err != nil {
		return false, fmt.Errorf("runs: read the dependencies of stack %s: %w", run.Stack, err)
	}
	byUpstream := map[kernel.ULID]stacksapi.Dependency{}
	for _, d := range deps[run.Stack] {
		byUpstream[d.DependsOn.ID] = d
	}
	var (
		since time.Time
		read  bool
	)
	for _, l := range links {
		d, ok := byUpstream[l.Stack]
		if !ok {
			// The dependency was deleted since the chain was created.
			continue
		}
		if d.TriggerAlways || len(d.References) == 0 {
			return true, nil
		}
		for _, ref := range d.References {
			if ref.TriggerAlways || slices.Contains(l.Changed, ref.OutputName) {
				return true, nil
			}
		}
		if !read {
			var finished bool
			since, finished, err = c.d.Store.LastFinished(ctx, run.Account, run.Stack, run.CreatedAt)
			if err != nil {
				return false, err //nolint:wrapcheck // the store names the read
			}
			if !finished {
				return true, nil
			}
			read = true
		}
		for _, ref := range d.References {
			if ref.AddedAt.After(since) {
				return true, nil
			}
		}
	}
	return false, nil
}
