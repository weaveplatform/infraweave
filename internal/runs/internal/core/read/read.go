package read

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policiesapi "github.com/weaveplatform/infraweave/internal/policies/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/evidence"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/external"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/review"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// ErrNotFound reports a run the caller's account lacks, or one of another
// stack than the request names.
var ErrNotFound = errors.New("runs: no such run")

// Fields are the fields a run search filters, and the orderable ones
// order: its ID, its stack's slug and space, its type, state, commit SHA,
// trigger, priority and drift detection, and when it was created.
var Fields = []search.Field{
	{Name: "id", Type: search.String},
	{Name: "stack", Type: search.String, Orderable: true},
	{Name: "space", Type: search.Hierarchy},
	{Name: "type", Type: search.Enum, Values: names(kernel.RunTypes())},
	{Name: "state", Type: search.Enum, Values: names(kernel.RunStates()), Orderable: true},
	{Name: "commit", Type: search.String},
	{Name: "triggeredBy", Type: search.String, Orderable: true},
	{Name: "priority", Type: search.Enum, Values: names(kernel.RunPriorities())},
	{Name: "driftDetection", Type: search.Boolean},
	{Name: "createdAt", Type: search.Time, Orderable: true},
}

func names[T ~string](all []T) []string {
	out := make([]string, len(all))
	for i, v := range all {
		out[i] = string(v)
	}
	return out
}

// Scope is what a run search sees: the spaces the caller may read, the
// account's tree, and the stacks in those spaces, whose runs it reads.
type Scope struct {
	Reachable []kernel.ULID
	Spaces    []accessapi.SpaceNode
	Stacks    []stacksapi.Stack
}

// Query is a page of a stack's list: at most Limit runs, newest first,
// those older than After, the last run of the page before, and than
// Before; and, for ListInRange, those created from From until To.
type Query struct {
	Limit    int32
	After    *kernel.ULID
	Before   *kernel.ULID
	From, To time.Time
}

// List is one of a stack's lists of runs.
type List string

// The stack's lists: its tracked and destroy runs, its proposed runs, its
// tasks, and all its runs created in a range.
const (
	ListRuns     List = "stack-runs"
	ListProposed List = "stack-proposed-runs"
	ListTasks    List = "stack-tasks"
	ListInRange  List = "stack-runs-in-range"
)

// Types are the run types l holds, every type for ListInRange.
func (l List) Types() []kernel.RunType {
	switch l {
	case ListRuns:
		return []kernel.RunType{kernel.RunTypeTracked, kernel.RunTypeDestroy}
	case ListProposed:
		return []kernel.RunType{kernel.RunTypeProposed}
	case ListTasks:
		return []kernel.RunType{kernel.RunTypeTask}
	}
	return kernel.RunTypes()
}

// Store reads runs. Each method joins the transaction its context carries.
type Store interface {
	// Get reads acct's run id; ErrNotFound when acct lacks it.
	Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (lifecycle.Run, error)
	// Histories reads the transitions of acct's runs, oldest first.
	Histories(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]lifecycle.Step, error)
	// Comments reads the comments on acct's runs, oldest first.
	Comments(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]Comment, error)
	// ExternalDependencies reads the external dependencies each of acct's
	// runs carries, by ID.
	ExternalDependencies(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]external.Dependency, error)
	// Blockers reads the run that holds each of acct's stacks' run lock,
	// with a stack no run holds absent.
	Blockers(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]stacksapi.Blocker, error)
	// Places reads where each of acct's runs stands among its stack's.
	Places(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID]Place, error)
	// Workspaces reads the object key of the workspace each of acct's runs
	// saved last, with a run that saved none absent.
	Workspaces(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID]string, error)
	// Traces reads the spans recorded for each of acct's runs, by state
	// version, with a run that has none absent.
	Traces(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]Trace, error)
	// Diagnoses reads how those of acct's runs that were measured went.
	Diagnoses(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID]Diagnosis, error)
	// List reads up to q.Limit+1 of acct's stack's runs of types, as q
	// pages them.
	List(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, types []kernel.RunType, q Query) ([]lifecycle.Run, error)
	// Search reads a page of acct's runs in scope that in keeps, by
	// Fields; an input they cannot answer is a *search.Invalid.
	Search(ctx context.Context, acct kernel.AccountID, in search.Input, scope Scope) (search.Result[lifecycle.Run], error)
	// Count counts acct's runs in scope that in keeps.
	Count(ctx context.Context, acct kernel.AccountID, in search.Input, scope Scope) (int, error)
	// Suggest lists the values acct's runs in scope that in keeps hold.
	Suggest(ctx context.Context, acct kernel.AccountID, in search.SuggestionsInput, scope Scope) (search.Suggestions, error)
}

// Deps are what the reads read through.
type Deps struct {
	DB           tx.Beginner
	Store        Store
	Stacks       stacksapi.Stacks
	Spaces       accessapi.Spaces
	Authz        accessapi.Authorizer
	Evidence     evidence.Store
	Policies     policiesapi.PolicyIdentities
	Samples      policiesapi.SampleRetentions
	SampleReader policiesapi.SampleReader
	SampleOwners SampleOwners
	Reviews      review.Store
	Approvals    evidence.ApprovalStore
	Plans        evidence.PlanStore
	// Queue reads the runs waiting for a worker; PublicPoolEnabled is
	// worker.public_pool.enabled, without which no worker claims a run of
	// the public pool's queue.
	Queue             QueueStore
	PublicPoolEnabled bool
	// Chains reads the runs of each run's dependency chain, none when nil.
	Chains ChainStore
	// Objects tells which saved plans remain; with none, no run is expired.
	Objects Objects
	// Now is the clock object expiries are read against, time.Now when nil.
	Now func() time.Time
}

// Service reads runs as the API answers them.
type Service struct {
	d Deps
	// versions reads the versions module test runs test, none until
	// BindVersionRuns.
	versions runsapi.VersionRuns
}

// BindVersionRuns binds the registry's reads of the versions module test
// runs test.
func (s *Service) BindVersionRuns(v runsapi.VersionRuns) { s.versions = v }

// versionsOf maps each of acct's runs that tests a module version to the
// version, none before BindVersionRuns.
func (s *Service) versionsOf(ctx context.Context, acct kernel.AccountID, runs []lifecycle.Run) (map[kernel.ULID]kernel.ULID, error) {
	var tests []kernel.ULID
	for _, r := range runs {
		if r.Module != nil {
			tests = append(tests, r.ID)
		}
	}
	if s.versions == nil || len(tests) == 0 {
		return map[kernel.ULID]kernel.ULID{}, nil
	}
	return s.versions.VersionsOf(ctx, acct, tests) //nolint:wrapcheck // the registry names the read
}

// New returns the service over d.
func New(d Deps) *Service { return &Service{d: d} }

// View is a run as the API answers it: the run, its stack, its
// transitions and its comments, each oldest first, its external
// dependencies by ID, why it cannot be
// retried, promoted or confirmed, and the actions the caller may take on it.
type View struct {
	Run            lifecycle.Run
	Stack          stacksapi.Stack
	History        []lifecycle.Step
	Comments       []Comment
	External       []external.Dependency
	Guards         Guards
	Actions        []accessapi.Action
	PolicyReceipts []PolicyReceipt
	PlanOutcomes   []evidence.PlanOutcome
	Flags          []string
	Reviews        []review.Record
	NeedsApproval  bool
	// TaskPolicy is creation-only metadata for an executed deprecated gate;
	// ordinary tasks and subsequent stored run reads do not set this notice.
	TaskPolicy bool
	// Chain is the run's place in its dependency chain.
	Chain Chain
	// Place is where the run stands among its stack's runs.
	Place Place
	// Expired is whether the run waits for confirmation without its plan.
	Expired bool
	// Traces is how complete the run's spans are.
	Traces TraceStatus
	// Metrics is how complete the run's worker metrics are, and Diagnosis
	// how the run went, which is empty unless they are available.
	Metrics   TraceStatus
	Diagnosis Diagnosis
	// DeletesStack is whether the run's finish deletes its stack.
	DeletesStack bool
	// DetailedResources is whether the run's resource changes can be read.
	DetailedResources bool
}

// PolicyReceipt retains the evaluation's metadata snapshot after deletion while
// its public reference identifies only a currently existing account-owned policy.
type PolicyReceipt struct {
	evidence.Receipt
	Deleted                bool
	Sampled, SampleExpired bool
}

// Page is a page of views and whether a later page has runs.
type Page struct {
	Views []View
	More  bool
}

// Found is a page of a run search: each run with its stack, the cursors
// of the page, and how many runs the search keeps in all.
type Found struct {
	Result search.Result[Hit]
	Total  int
}

// Hit is a run a search found and the slug of its owner: its stack's,
// or its module's when IsModule is set.
type Hit struct {
	Run      kernel.ULID
	Stack    string
	IsModule bool
}

// Run reads p's run raw; ErrNotFound for a module's run, which is read
// through its module. The route has decided SPACE_READ on its stack's
// space.
//
// ref: capture C357
func (s *Service) Run(ctx context.Context, p kernel.Principal, raw string) (View, error) {
	return snapshot(ctx, s.d.DB, func(ctx context.Context) (View, error) {
		r, err := s.get(ctx, p.AccountID, raw)
		if err != nil {
			return View{}, err
		}
		if r.Module != nil {
			return View{}, fmt.Errorf("%w: %s is a module's run", ErrNotFound, raw)
		}
		return s.One(ctx, p, r)
	})
}

// StackRun reads p's run raw of stack slug; ErrNotFound when it is
// another stack's. The route has decided SPACE_READ on the stack's
// space.
func (s *Service) StackRun(ctx context.Context, p kernel.Principal, slug, raw string) (View, error) {
	return snapshot(ctx, s.d.DB, func(ctx context.Context) (View, error) {
		st, err := s.d.Stacks.BySlug(ctx, p.AccountID, slug)
		if err != nil {
			return View{}, err //nolint:wrapcheck // the stacks domain names the read
		}
		r, err := s.get(ctx, p.AccountID, raw)
		if err != nil {
			return View{}, err
		}
		if r.Stack != st.ID {
			return View{}, fmt.Errorf("%w: %s on %s", ErrNotFound, raw, slug)
		}
		return s.One(ctx, p, r)
	})
}

// ModuleRuns reads p's runs ids of module, in their order;
// runsapi.ErrModuleRunNotFound when one is no run of module. The caller
// has decided the access to the module's space.
func (s *Service) ModuleRuns(ctx context.Context, p kernel.Principal, module kernel.ULID, ids []kernel.ULID) ([]View, error) {
	return snapshot(ctx, s.d.DB, func(ctx context.Context) ([]View, error) {
		runs := make([]lifecycle.Run, len(ids))
		for i, id := range ids {
			r, err := s.d.Store.Get(ctx, p.AccountID, id)
			switch {
			case errors.Is(err, ErrNotFound) || err == nil && (r.Module == nil || r.Module.ID != module):
				return nil, fmt.Errorf("%w: %s of %s", runsapi.ErrModuleRunNotFound, id, module)
			case err != nil:
				return nil, err //nolint:wrapcheck // the store names the read
			}
			runs[i] = r
		}
		return s.Views(ctx, p, runs...)
	})
}

// get reads acct's run raw; ErrNotFound when raw is no run ID.
func (s *Service) get(ctx context.Context, acct kernel.AccountID, raw string) (lifecycle.Run, error) {
	id, err := kernel.ParseULID(raw)
	if err != nil {
		return lifecycle.Run{}, fmt.Errorf("%w: %q", ErrNotFound, raw)
	}
	return s.d.Store.Get(ctx, acct, id) //nolint:wrapcheck // the store names the read
}

// SpaceOf is the space of acct's run raw's stack, for the route to decide
// an action on; accessapi.ErrNoSubject when acct lacks the run.
func (s *Service) SpaceOf(ctx context.Context, acct kernel.AccountID, raw string) (kernel.ULID, error) {
	r, err := s.get(ctx, acct, raw)
	if errors.Is(err, ErrNotFound) {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	if err != nil {
		return kernel.ULID{}, err
	}
	if r.Module != nil {
		return r.Module.Space, nil
	}
	st, err := s.d.Stacks.Get(ctx, acct, r.Stack)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	return st.Space, err //nolint:wrapcheck // the stacks domain names the read
}

// live are the states in which a run's in-run API token authenticates,
// the phases whose code calls the API or the registry: initialization,
// which installs the run's modules, through planning, applying, destroying
// and a task's command.
//
// ref: decision 0006 § "In-run API token"; Spacelift as observed, 2026-12-19
var live = []kernel.RunState{
	kernel.RunStateInitializing, kernel.RunStatePlanning, kernel.RunStateApplying,
	kernel.RunStateDestroying, kernel.RunStatePerforming,
}

// RunAccess is acct's run's stack, the stack's space and whether the run
// is live, for its in-run API token's authentication, which reads it on
// every request; accessapi.ErrNoSubject when acct lacks the run or its
// stack.
func (s *Service) RunAccess(ctx context.Context, acct kernel.AccountID, run kernel.ULID) (accessapi.RunAccess, error) {
	r, err := s.d.Store.Get(ctx, acct, run)
	if errors.Is(err, ErrNotFound) {
		return accessapi.RunAccess{}, accessapi.ErrNoSubject
	}
	if err != nil {
		return accessapi.RunAccess{}, err //nolint:wrapcheck // the store names the read
	}
	if r.Module != nil {
		// A module's run has no stack: no stack role binding applies to
		// its token, whose space is its module's.
		return accessapi.RunAccess{Space: r.Module.Space, Live: slices.Contains(live, r.State)}, nil
	}
	st, err := s.d.Stacks.Get(ctx, acct, r.Stack)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return accessapi.RunAccess{}, accessapi.ErrNoSubject
	}
	if err != nil {
		return accessapi.RunAccess{}, err //nolint:wrapcheck // the stacks domain names the read
	}
	return accessapi.RunAccess{
		Stack: r.Stack, Space: st.Space, Live: slices.Contains(live, r.State),
	}, nil
}

// StackOf is the stack of acct's run id; ErrNotFound when acct lacks it.
func (s *Service) StackOf(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (kernel.ULID, error) {
	r, err := s.d.Store.Get(ctx, acct, id)
	return r.Stack, err //nolint:wrapcheck // the store names the read
}

// StackRuns reads a page of p's stack slug's list l. The route has
// decided SPACE_READ on the stack's space.
func (s *Service) StackRuns(ctx context.Context, p kernel.Principal, slug string, l List, q Query) (Page, error) {
	return snapshot(ctx, s.d.DB, func(ctx context.Context) (Page, error) {
		st, err := s.d.Stacks.BySlug(ctx, p.AccountID, slug)
		if err != nil {
			return Page{}, err //nolint:wrapcheck // the stacks domain names the read
		}
		runs, err := s.d.Store.List(ctx, p.AccountID, st.ID, l.Types(), q)
		if err != nil {
			return Page{}, err //nolint:wrapcheck // the store names the read
		}
		more := len(runs) > int(q.Limit)
		views, err := s.Views(ctx, p, runs[:min(len(runs), int(q.Limit))]...)
		return Page{Views: views, More: more}, err
	})
}

// Search reads a page of the runs of p's account's stacks and modules in
// the spaces it may read, which the query leaves the others out of, and
// how many it keeps in all.
func (s *Service) Search(ctx context.Context, p kernel.Principal, in search.Input) (Found, error) {
	scope, err := s.scope(ctx, p)
	if err != nil {
		return Found{}, err
	}
	res, err := s.d.Store.Search(ctx, p.AccountID, in, scope)
	if err != nil {
		return Found{}, err //nolint:wrapcheck // the store names the read; a refusal is answered as it is
	}
	total, err := s.d.Store.Count(ctx, p.AccountID, in, scope)
	if err != nil {
		return Found{}, err //nolint:wrapcheck // as above
	}
	slugs := make(map[kernel.ULID]string, len(scope.Stacks))
	for _, st := range scope.Stacks {
		slugs[st.ID] = st.Slug
	}
	out := Found{Total: total, Result: search.Result[Hit]{
		Edges: make([]search.Edge[Hit], len(res.Edges)),
		Start: res.Start, End: res.End, HasNext: res.HasNext, HasPrevious: res.HasPrevious,
	}}
	for i, e := range res.Edges {
		hit := Hit{Run: e.Node.ID, Stack: slugs[e.Node.Stack]}
		if m := e.Node.Module; m != nil {
			hit.Stack, hit.IsModule = m.Slug, true
		}
		out.Result.Edges[i] = search.Edge[Hit]{Cursor: e.Cursor, Node: hit}
	}
	return out, nil
}

// Suggest lists the values the runs of p's account's stacks and modules
// in the spaces it may read hold, under in's predicates, so no value or count names a
// run p cannot read.
func (s *Service) Suggest(ctx context.Context, p kernel.Principal, in search.SuggestionsInput) (search.Suggestions, error) {
	scope, err := s.scope(ctx, p)
	if err != nil {
		return search.Suggestions{}, err
	}
	return s.d.Store.Suggest(ctx, p.AccountID, in, scope) //nolint:wrapcheck // as the store's
}

// scope is what p's searches see: the spaces it may read, its account's
// tree and the stacks in the spaces it may read.
func (s *Service) scope(ctx context.Context, p kernel.Principal) (Scope, error) {
	reach, err := s.d.Authz.Reachable(ctx, p, accessapi.ActionSpaceRead)
	if err != nil {
		return Scope{}, err //nolint:wrapcheck // the snapshot's read names itself
	}
	tree, err := s.d.Spaces.Tree(ctx, p.AccountID)
	if err != nil {
		return Scope{}, err //nolint:wrapcheck // the access domain names the read
	}
	stacks, err := s.d.Stacks.InSpaces(ctx, p.AccountID, reach)
	if err != nil {
		return Scope{}, err //nolint:wrapcheck // the stacks domain names the read
	}
	return Scope{Reachable: reach, Spaces: tree, Stacks: stacks}, nil
}

// One is r as p reads it.
func (s *Service) One(ctx context.Context, p kernel.Principal, r lifecycle.Run) (View, error) {
	vs, err := s.Views(ctx, p, r)
	if err != nil {
		return View{}, err
	}
	return vs[0], nil
}

// Views are runs as p reads them, in their order: each with its stack,
// the stack's branch, its transitions, its comments, its guards and the
// actions p may take on it.
func (s *Service) Views(ctx context.Context, p kernel.Principal, runs ...lifecycle.Run) ([]View, error) {
	acct := p.AccountID
	ids := make([]kernel.ULID, len(runs))
	var stackIDs []kernel.ULID
	for i, r := range runs {
		ids[i] = r.ID
		if r.Module == nil && !slices.Contains(stackIDs, r.Stack) {
			stackIDs = append(stackIDs, r.Stack)
		}
	}
	histories, err := s.d.Store.Histories(ctx, acct, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	comments, err := s.d.Store.Comments(ctx, acct, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	externals, err := s.d.Store.ExternalDependencies(ctx, acct, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	evaluations, err := s.policyEvidence(ctx, acct, ids)
	if err != nil {
		return nil, err
	}
	reviews := map[kernel.ULID][]review.Record{}
	if s.d.Reviews != nil {
		reviews, err = s.d.Reviews.Reviews(ctx, acct, ids)
		if err != nil {
			return nil, err //nolint:wrapcheck // the owner names the failing operation
		}
	}
	approvals := map[kernel.ULID]evidence.Approval{}
	if s.d.Approvals != nil {
		approvals, err = s.d.Approvals.Approvals(ctx, acct, ids)
		if err != nil {
			return nil, err //nolint:wrapcheck // the owner names the failing operation
		}
	}
	plans := map[kernel.ULID][]evidence.PlanOutcome{}
	if s.d.Plans != nil {
		plans, err = s.d.Plans.PlanOutcomes(ctx, acct, ids)
		if err != nil {
			return nil, fmt.Errorf("runs: read public plan outcomes: %w", err)
		}
	}
	blockers, err := s.d.Store.Blockers(ctx, acct, stackIDs)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	chains, err := s.chains(ctx, p, ids)
	if err != nil {
		return nil, err
	}
	places, err := s.d.Store.Places(ctx, acct, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	expired, err := s.expired(ctx, acct, runs)
	if err != nil {
		return nil, err
	}
	traced, err := s.traced(ctx, acct, runs, histories)
	if err != nil {
		return nil, err
	}
	metrics, diagnoses, err := s.diagnosed(ctx, acct, runs, histories)
	if err != nil {
		return nil, err
	}
	settings, held, err := s.permissions(ctx, p, runs, stackIDs)
	if err != nil {
		return nil, err
	}
	versions, err := s.versionsOf(ctx, acct, runs)
	if err != nil {
		return nil, err
	}
	out := make([]View, len(runs))
	for i, r := range runs {
		st := settings[r.Stack]
		space := st.Space
		if r.Module != nil {
			// A module's run has no stack: the zero settings hold no
			// tracked commit and allow no promotion, and its module's
			// space is the one its actions are held in.
			space = r.Module.Space
		}
		blocker, ok := blockers[r.Stack]
		waiting := approvals[r.ID].Waiting()
		g := Guards{
			Retry: moduleRetryBlocker(r, st, versions), Promote: PromoteBlocker(r, st),
			Confirm: ConfirmBlocker(r, expired[r.ID], waiting, held[space]),
		}
		out[i] = View{
			Run: r, Stack: st.Stack, History: histories[r.ID], Comments: comments[r.ID],
			External: externals[r.ID],
			Guards:   g, Actions: Allowed(r, ok && blocker.Run == r.ID, held[space], g),
			PolicyReceipts: evaluations[r.ID].receipts, Flags: evaluations[r.ID].flags,
			Reviews: reviews[r.ID], NeedsApproval: waiting, PlanOutcomes: plans[r.ID],
			Chain: chains[r.ID],
			Place: places[r.ID], Expired: expired[r.ID], Traces: traced[r.ID],
			Metrics: metrics[r.ID], Diagnosis: diagnoses[r.ID],
			DeletesStack: DeletesStack(r, st), DetailedResources: DetailedResources(r, st),
		}
		if g.Confirm != "" {
			out[i].Actions = slices.DeleteFunc(out[i].Actions, func(a accessapi.Action) bool { return a == accessapi.ActionRunConfirm })
		}
		if !approvals[r.ID].HasPolicies {
			out[i].Actions = slices.DeleteFunc(out[i].Actions, func(a accessapi.Action) bool { return a == accessapi.ActionRunReview })
		}
	}
	return out, nil
}

// permissions are the settings of the stacks stackIDs, and the actions p
// holds in the space of each and of each module run's module.
func (s *Service) permissions(
	ctx context.Context,
	p kernel.Principal,
	runs []lifecycle.Run,
	stackIDs []kernel.ULID,
) (map[kernel.ULID]stacksapi.Settings, map[kernel.ULID][]accessapi.Action, error) {
	settings := make(map[kernel.ULID]stacksapi.Settings, len(stackIDs))
	held := map[kernel.ULID][]accessapi.Action{}
	for _, id := range stackIDs {
		st, err := s.d.Stacks.Settings(ctx, p.AccountID, id)
		if err != nil {
			return nil, nil, err //nolint:wrapcheck // the stacks domain names the read
		}
		settings[id] = st
		if _, ok := held[st.Space]; !ok {
			actions, err := s.d.Authz.Actions(ctx, p, st.Space)
			if err != nil {
				return nil, nil, err //nolint:wrapcheck // the snapshot's read names itself
			}
			held[st.Space] = actions
		}
	}
	for _, r := range runs {
		if r.Module == nil {
			continue
		}
		if _, ok := held[r.Module.Space]; !ok {
			actions, err := s.d.Authz.Actions(ctx, p, r.Module.Space)
			if err != nil {
				return nil, nil, err //nolint:wrapcheck // the snapshot's read names itself
			}
			held[r.Module.Space] = actions
		}
	}
	return settings, held, nil
}

// Allowed are the actions a caller holding held may take on r: one for
// each edge its state allows next that a caller drives, stop until one is
// asked of r, kill once one is and until a kill is, RUN_PRIORITIZE_SET
// until it ends, a retry and a promotion while g has no blocker for
// either, and a comment. Cancel, stop and kill need their blocking
// variants when r holds its stack's run lock, and a retry of a tracked
// run RUN_RETRY_BLOCKING.
func Allowed(r lifecycle.Run, blocking bool, held []accessapi.Action, g Guards) []accessapi.Action {
	out := []accessapi.Action{}
	add := func(a accessapi.Action) {
		if slices.Contains(held, a) && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	either := func(plain, blocks accessapi.Action) {
		if blocking {
			add(blocks)
		} else {
			add(plain)
		}
	}
	for _, e := range machine.Next(r.Type, r.State) {
		if !slices.Contains(e.Drivers, machine.DriverAPI) {
			continue
		}
		switch e.To {
		case kernel.RunStateCanceled:
			either(accessapi.ActionRunCancel, accessapi.ActionRunCancelBlocking)
		case kernel.RunStateDiscarded:
			add(accessapi.ActionRunDiscard)
		case kernel.RunStateStopped:
			if r.Stop == nil && r.Stoppable() {
				either(accessapi.ActionRunStop, accessapi.ActionRunStopBlocking)
			}
		case kernel.RunStateConfirmed:
			add(accessapi.ActionRunConfirm)
		case kernel.RunStateReplanRequested:
			add(accessapi.ActionRunTargetedReplan)
		}
	}
	if r.Kill == nil && r.Killable() {
		either(accessapi.ActionRunKill, accessapi.ActionRunKillBlocking)
	}
	if !r.State.Terminal() && r.WorkerPool != nil {
		add(accessapi.ActionRunPrioritizeSet)
	}
	if r.State == kernel.RunStateQueued || r.State == kernel.RunStateUnconfirmed || r.State == kernel.RunStatePendingReview {
		add(accessapi.ActionRunReview)
	}
	if g.Retry == "" {
		blocking = r.Type == kernel.RunTypeTracked
		either(accessapi.ActionRunRetry, accessapi.ActionRunRetryBlocking)
	}
	if g.Promote == "" {
		add(accessapi.ActionRunPromote)
	}
	add(accessapi.ActionRunComment)
	return out
}

// snapshot keeps the base run, its history, policy effects and action guards on
// one committed database snapshot while workers may finish a report. Joining an
// existing transaction preserves the caller's own writes for action responses.
func snapshot[T any](ctx context.Context, db tx.Beginner, read func(context.Context) (T, error)) (T, error) {
	var out T
	err := tx.Do(ctx, db, tx.Options{Serializable: true}, func(ctx context.Context) error {
		var err error
		out, err = read(ctx)
		return err
	})
	return out, sql.Unavailable(err) //nolint:wrapcheck // preserve owner errors and classify transaction outages
}
