package dependencies

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/references"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

var errBroken = errors.New("broken")

// world is a fake account: its stacks by slug, its dependency graph, the
// runs the chain created and the edges it linked.
type world struct {
	acct     kernel.AccountID
	stacks   map[string]stacksapi.Settings
	edges    []stacksapi.Dependency
	created  []lifecycle.NewRun
	runs     map[kernel.ULID]lifecycle.Run
	links    map[kernel.ULID][]kernel.ULID
	workflow map[kernel.ULID]kernel.ULID
	upstream map[kernel.ULID][]Link
	down     map[kernel.ULID][]Link
	finished map[kernel.ULID]time.Time
	digests  map[kernel.ULID]map[string]string
	recorded map[kernel.ULID]map[string]string
	outputs  map[kernel.ULID]map[string]references.Output
	exprs    *expr.Registry
	held     []kernel.ULID
	locked   []string
	fail     string
}

func newWorld(slugs ...string) *world {
	w := &world{
		acct: kernel.AccountID{ULID: kernel.NewULID()}, stacks: map[string]stacksapi.Settings{},
		runs: map[kernel.ULID]lifecycle.Run{}, links: map[kernel.ULID][]kernel.ULID{},
		workflow: map[kernel.ULID]kernel.ULID{}, upstream: map[kernel.ULID][]Link{},
		down: map[kernel.ULID][]Link{}, finished: map[kernel.ULID]time.Time{},
		digests: map[kernel.ULID]map[string]string{}, recorded: map[kernel.ULID]map[string]string{},
		outputs: map[kernel.ULID]map[string]references.Output{},
	}
	head := stacksapi.Commit{Hash: "head"}
	for _, s := range slugs {
		w.stacks[s] = stacksapi.Settings{
			Stack:  stacksapi.Stack{ID: kernel.NewULID(), Account: w.acct, Slug: s, Name: strings.ToUpper(s), Space: kernel.NewULID()},
			Branch: "main", TrackedCommit: &head, WorkerPool: new(kernel.NewULID()),
		}
	}
	return w
}

func (w *world) stack(slug string) stacksapi.Stack { return w.stacks[slug].Stack }

// depend makes dependant depend on upstream with refs.
func (w *world) depend(dependant, upstream string, always bool, refs ...stacksapi.Reference) {
	w.edges = append(w.edges, stacksapi.Dependency{
		ID: kernel.NewULID(), Stack: w.stack(dependant), DependsOn: w.stack(upstream),
		TriggerAlways: always, References: refs,
	})
}

func (w *world) byID(id kernel.ULID) (stacksapi.Settings, bool) {
	for _, s := range w.stacks {
		if s.ID == id {
			return s, true
		}
	}
	return stacksapi.Settings{}, false
}

func (w *world) root(slug string) lifecycle.Run {
	r := lifecycle.Run{
		Account: w.acct, ID: kernel.NewULID(), Stack: w.stack(slug).ID, Type: kernel.RunTypeTracked,
		State: kernel.RunStateQueued, Priority: kernel.RunPriorityNormal,
	}
	w.runs[r.ID] = r
	return r
}

func (w *world) chain() *Chain {
	d := Deps{Store: w, Graph: w, Stacks: stacksFake{w: w}, Spaces: spacesFake{w}, Creator: w}
	if w.exprs != nil {
		d.References = references.New(w)
		d.References.BindExpressions(w.exprs)
	}
	return New(d)
}

// output keeps value, JSON, as slug's output name, sensitive when
// sensitive is set; an empty value is one kept with none.
func (w *world) output(slug, name, value string, sensitive bool) {
	id := w.stack(slug).ID
	if w.outputs[id] == nil {
		w.outputs[id] = map[string]references.Output{}
	}
	o := references.Output{Name: name, Sensitive: sensitive, Run: kernel.NewULID()}
	if value != "" {
		o.Value = json.RawMessage(value)
	}
	w.outputs[id][name] = o
}

func (w *world) ReferencedOutputs(_ context.Context, _ kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]map[string]references.Output, error) {
	if w.fail == "outputs" {
		return nil, errBroken
	}
	out := map[kernel.ULID]map[string]references.Output{}
	for _, id := range stacks {
		if o, ok := w.outputs[id]; ok {
			out[id] = o
		}
	}
	return out, nil
}

func (w *world) RecordInputs(_ context.Context, _ kernel.AccountID, run kernel.ULID, digests map[string]string) error {
	if w.fail == "record" {
		return errBroken
	}
	w.recorded[run] = digests
	return nil
}

// runOn is the run the chain created on slug, and whether it did.
func (w *world) runOn(slug string) (lifecycle.Run, bool) {
	for _, r := range w.runs {
		if r.Stack == w.stack(slug).ID && strings.HasPrefix(r.TriggeredBy, TriggerPrefix) {
			return r, true
		}
	}
	return lifecycle.Run{}, false
}

func (w *world) Create(_ context.Context, n lifecycle.NewRun) (lifecycle.Run, bool, error) {
	if w.fail == "create" {
		return lifecycle.Run{}, false, errBroken
	}
	w.created = append(w.created, n)
	r := lifecycle.Run{
		Account: n.Account, ID: kernel.NewULID(), Stack: n.Stack, Type: n.Type, State: kernel.RunStateQueued,
		Commit: n.Commit, TriggeredBy: n.Actor.Login, Priority: n.Priority, ForceApply: n.ForceApply,
		Workflow: n.Workflow,
	}
	w.runs[r.ID] = r
	return r, true, nil
}

func (w *world) Link(_ context.Context, _ kernel.AccountID, run, workflow kernel.ULID, ups []kernel.ULID) error {
	if w.fail == "link" {
		return errBroken
	}
	w.links[run] = append(w.links[run], ups...)
	w.workflow[run] = workflow
	return nil
}

func (w *world) Upstreams(_ context.Context, _ kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]Link, error) {
	if w.fail == "upstreams" {
		return nil, errBroken
	}
	out := map[kernel.ULID][]Link{}
	for _, id := range runs {
		if l, ok := w.upstream[id]; ok {
			out[id] = l
		}
	}
	return out, nil
}

func (w *world) Downstreams(_ context.Context, _ kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]Link, error) {
	if w.fail == "downstreams" {
		return nil, errBroken
	}
	out := map[kernel.ULID][]Link{}
	for _, id := range runs {
		out[id] = w.down[id]
	}
	return out, nil
}

func (w *world) LastFinished(_ context.Context, _ kernel.AccountID, stack kernel.ULID, _ time.Time) (Finished, bool, error) {
	if w.fail == "finished" {
		return Finished{}, false, errBroken
	}
	at, ok := w.finished[stack]
	return Finished{CreatedAt: at, Digests: w.digests[stack]}, ok, nil
}

func (w *world) DependsOn(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID][]stacksapi.Dependency, error) {
	if w.fail == "dependsOn" {
		return nil, errBroken
	}
	out := map[kernel.ULID][]stacksapi.Dependency{}
	for _, e := range w.edges {
		if slices.Contains(ids, e.Stack.ID) {
			out[e.Stack.ID] = append(out[e.Stack.ID], e)
		}
	}
	return out, nil
}

func (*world) DependedOnBy(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]stacksapi.Dependency, error) {
	return map[kernel.ULID][]stacksapi.Dependency{}, nil
}

func (w *world) Downstream(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) ([]stacksapi.Dependency, error) {
	if w.fail == "downstream" {
		return nil, errBroken
	}
	reached := slices.Clone(ids)
	var out []stacksapi.Dependency
	for changed := true; changed; {
		changed = false
		for _, e := range w.edges {
			if slices.Contains(reached, e.DependsOn.ID) && !slices.ContainsFunc(out, func(d stacksapi.Dependency) bool { return d.ID == e.ID }) {
				out = append(out, e)
				reached = append(reached, e.Stack.ID)
				changed = true
			}
		}
	}
	return out, nil
}

func (*world) Upstream(context.Context, kernel.AccountID, []kernel.ULID) ([]stacksapi.Dependency, error) {
	return nil, nil
}

// stacksFake answers the two reads the chain makes of stacksapi.Stacks.
type stacksFake struct {
	stacksapi.Stacks
	w *world
}

func (f stacksFake) Get(_ context.Context, _ kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error) {
	if f.w.fail == "get" {
		return stacksapi.Stack{}, errBroken
	}
	st, ok := f.w.byID(id)
	if !ok {
		return stacksapi.Stack{}, stacksapi.ErrNotFound
	}
	return st.Stack, nil
}

func (f stacksFake) LockForRun(_ context.Context, _ kernel.AccountID, id kernel.ULID) (stacksapi.Settings, error) {
	if f.w.fail == "lock" {
		return stacksapi.Settings{}, errBroken
	}
	st, _ := f.w.byID(id)
	f.w.locked = append(f.w.locked, st.Slug)
	return st, nil
}

type spacesFake struct{ w *world }

func (f spacesFake) Hold(_ context.Context, _ kernel.AccountID, space kernel.ULID) error {
	if f.w.fail == "hold" {
		return errBroken
	}
	f.w.held = append(f.w.held, space)
	return nil
}

func (spacesFake) Find(context.Context, kernel.AccountID, string) (kernel.ULID, error) {
	return kernel.ULID{}, nil
}

func (spacesFake) Slugs(context.Context, kernel.AccountID) (map[kernel.ULID]string, error) {
	return map[kernel.ULID]string{}, nil
}

func (spacesFake) Tree(context.Context, kernel.AccountID) ([]accessapi.SpaceNode, error) {
	return nil, nil
}
