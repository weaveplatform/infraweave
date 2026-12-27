package dependency

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/internal/core"
)

// Dependency is a stored dependency: the graph's edge with its account
// and version, which an If-Match names.
type Dependency struct {
	stacksapi.Dependency
	Account kernel.AccountID
	Version int64
}

// Owned is a stored reference with the dependency it belongs to.
type Owned struct {
	stacksapi.Reference
	Dependency kernel.ULID
}

// Store is what the service needs of the graph's storage. Every method
// joins the transaction its context carries.
type Store interface {
	stacksapi.StackDependencies
	core.Dependants
	// Lock holds acct's dependency graph until the context's transaction
	// ends, so two writers never check a cycle against the same graph.
	Lock(ctx context.Context, acct kernel.AccountID) error
	// Edges lists acct's dependencies in the order they were created.
	Edges(ctx context.Context, acct kernel.AccountID) ([]Edge, error)
	// Create writes d without references; an *Exists when its stack
	// already depends on its upstream, and stacksapi.ErrNotFound when
	// either is gone.
	Create(ctx context.Context, d Dependency) error
	// Get reads acct's dependency id with its ends and references,
	// locking its row FOR UPDATE when lock is set; ErrNoDependency when
	// acct lacks it.
	Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID, lock bool) (Dependency, error)
	// Find reads acct's dependency of stack on dependsOn; ErrNoDependency
	// when there is none.
	Find(ctx context.Context, acct kernel.AccountID, stack, dependsOn kernel.ULID) (Dependency, error)
	// Write sets d's triggerAlways and version.
	Write(ctx context.Context, d Dependency) error
	// Delete deletes acct's dependency id with its references.
	Delete(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error
	// AddReferences adds refs to acct's dependency dep; an *Exists when
	// one's input name is taken.
	AddReferences(ctx context.Context, acct kernel.AccountID, dep kernel.ULID, refs []stacksapi.Reference) error
	// References reads those of acct's references ids that it has.
	References(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) ([]Owned, error)
	// WriteReference replaces r's fields; an *Exists when its input name
	// is another reference's of its dependency.
	WriteReference(ctx context.Context, acct kernel.AccountID, r Owned) error
	// DeleteReferences deletes acct's references ids.
	DeleteReferences(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) error
	// Audit records e in the context's transaction.
	Audit(ctx context.Context, e kernel.AuditEntry) error
}

// Stacks reads the stacks a dependency joins; the stacks service is one.
type Stacks interface {
	Stack(ctx context.Context, acct kernel.AccountID, slug string) (core.Stack, error)
	ByIDs(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID]stacksapi.Stack, error)
}

// Checker type-checks an expression against a surface; expr.Registry is
// one.
type Checker interface {
	Check(req expr.Request) (expr.Check, error)
}

// Deps are what the service is constructed over.
type Deps struct {
	Store  Store
	DB     tx.Beginner
	Stacks Stacks
	Authz  accessapi.Authorizer
}

// Service is the dependency graph's logic. Every write runs in one
// transaction with its audit entries.
type Service struct {
	store  Store
	db     tx.Beginner
	stacks Stacks
	authz  accessapi.Authorizer

	mu    sync.RWMutex
	exprs Checker
}

// New returns the service over d.
func New(d Deps) *Service {
	return &Service{store: d.Store, db: d.DB, stacks: d.Stacks, authz: d.Authz}
}

// BindExpressions binds the checker a reference's expression is checked
// with when it is saved, before the service takes a request: the
// registry is built from the service's own surface, so it cannot be one
// of Deps.
func (s *Service) BindExpressions(c Checker) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.exprs = c
}

var (
	// ErrNoDependency is a dependency the account lacks, or one whose
	// stacks the caller cannot read.
	ErrNoDependency = errors.New("stacks: no such stack dependency")
	// errNoChecker is an expression saved before internal/app binds a
	// Checker.
	errNoChecker = errors.New("stacks: no expression checker is bound")
)

// NoStack is a stack the account lacks or the caller cannot read, which
// answers as one that does not exist.
type NoStack struct{ Slug string }

func (e *NoStack) Error() string { return fmt.Sprintf("stacks: no stack %q", e.Slug) }

// NoReference is a reference the account lacks, or one whose stacks the
// caller cannot read.
type NoReference struct{ ID string }

func (e *NoReference) Error() string {
	return fmt.Sprintf("stacks: no stack dependency reference %q", e.ID)
}

// Exists is a dependency or reference that would duplicate another.
type Exists struct{ Detail string }

func (e *Exists) Error() string { return "stacks: " + e.Detail }

// Deleting is a dependency on or of a stack whose delete waits for its
// destroy run, which would lose the dependency when it ends.
type Deleting struct{ Slug string }

func (e *Deleting) Error() string { return fmt.Sprintf("stacks: stack %s is being deleted", e.Slug) }

// Input is a new dependency: the stack Stack, by slug, depends on the
// stack DependsOn.
type Input struct {
	Stack, DependsOn string
	TriggerAlways    bool
}

// Create creates the dependencies ins for p, all or none, in order. Each
// needs STACK_DEPENDENCIES_MANAGE on its dependant's space and SPACE_READ
// on its upstream's; a stack p cannot read is a *NoStack, as one the account
// lacks is. The account's graph is locked while the edges are checked,
// so two creates that together close a cycle cannot both succeed; an
// edge that closes one is a *kernel.Invalid naming its path, at the
// pointer at gives the edge's index.
//
// ref: report 18 § "4.3 Graph rules"
func (s *Service) Create(ctx context.Context, p kernel.Principal, ins []Input, at func(int) string) ([]Dependency, error) {
	out := make([]Dependency, 0, len(ins))
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		out = out[:0]
		checks := newReads(s, p)
		for _, in := range ins {
			st, err := checks.dependant(ctx, in.Stack)
			if err != nil {
				return err
			}
			up, err := checks.upstream(ctx, in.DependsOn)
			if err != nil {
				return err
			}
			out = append(out, Dependency{
				Dependency: stacksapi.Dependency{
					ID: kernel.NewULID(), Stack: st, DependsOn: up, TriggerAlways: in.TriggerAlways,
					References: []stacksapi.Reference{},
				},
				Account: p.AccountID, Version: 1,
			})
		}
		if err := s.store.Lock(ctx, p.AccountID); err != nil {
			return err //nolint:wrapcheck // the store names the lock
		}
		edges, err := s.store.Edges(ctx, p.AccountID)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		g := NewGraph(edges)
		for i, d := range out {
			e := Edge{Stack: d.Stack.ID, DependsOn: d.DependsOn.ID}
			if cycle := g.Cycle(e); cycle != nil {
				return s.cycle(ctx, p.AccountID, cycle, at(i))
			}
			g.Add(e)
			if err := s.store.Create(ctx, d); err != nil {
				return createError(err, d)
			}
			if err := s.audit(ctx, p, "create", "CREATE", d, nil); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // each step in the transaction names itself
	}
	return out, nil
}

// createError is err of creating d, naming its stacks.
func createError(err error, d Dependency) error {
	if errors.Is(err, stacksapi.ErrNotFound) {
		return &NoStack{Slug: d.DependsOn.Slug}
	}
	if e, ok := errors.AsType[*Exists](err); ok {
		e.Detail = fmt.Sprintf("Stack %s already depends on %s.", d.Stack.Slug, d.DependsOn.Slug)
		return e
	}
	return err
}

// cycle refuses an edge that closes the cycle of stacks ids, naming them
// by slug, at the edge's pointer at.
func (s *Service) cycle(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID, at string) error {
	stacks, err := s.stacks.ByIDs(ctx, acct, ids)
	if err != nil {
		return err //nolint:wrapcheck // the stacks service names the read
	}
	names := make([]string, 0, len(ids)+1)
	for _, id := range ids {
		names = append(names, stacks[id].Slug)
	}
	names = append(names, names[0])
	msg := "The dependency would close the cycle " + strings.Join(names, " → ") + "."
	return &kernel.Invalid{Detail: msg, Errors: []kernel.FieldError{{
		Pointer: at + "/dependsOnStackId", Reason: kernel.ReasonRule, Message: msg,
	}}}
}

// Of reads the dependency of p's account's stack slug that id names, or,
// with no id, its dependency on the stack dependsOn, as p may read it. The
// route has decided SPACE_READ on the stack's space.
func (s *Service) Of(ctx context.Context, p kernel.Principal, slug string, id, dependsOn *string) (Dependency, error) {
	if id == nil && dependsOn == nil {
		return Dependency{}, &kernel.Invalid{
			Detail: "Name the dependency by id or by dependsOnStackId.",
			Errors: []kernel.FieldError{{
				Pointer: "/id", Reason: kernel.ReasonRequired,
				Message: "Name the dependency by id or by dependsOnStackId.",
			}},
		}
	}
	checks := newReads(s, p)
	st, err := checks.stack(ctx, slug)
	if err != nil {
		return Dependency{}, err
	}
	var d Dependency
	if id != nil {
		ref, err := kernel.ParseULID(*id)
		if err != nil {
			return Dependency{}, ErrNoDependency
		}
		if d, err = s.store.Get(ctx, p.AccountID, ref, false); err != nil {
			return Dependency{}, err //nolint:wrapcheck // the store names the read
		}
	} else {
		up, err := checks.stack(ctx, *dependsOn)
		if errorIs[*NoStack](err) {
			return Dependency{}, ErrNoDependency
		} else if err != nil {
			return Dependency{}, err
		}
		if d, err = s.store.Find(ctx, p.AccountID, st.ID, up.ID); err != nil {
			return Dependency{}, err //nolint:wrapcheck // as above
		}
	}
	if d.Stack.ID != st.ID && d.DependsOn.ID != st.ID ||
		dependsOn != nil && d.DependsOn.Slug != *dependsOn {
		return Dependency{}, ErrNoDependency
	}
	if ok, err := checks.both(ctx, d.Dependency); err != nil || !ok {
		return Dependency{}, hiddenDependency(err)
	}
	return d, nil
}

// Get reads p's account's dependency id as p may change it.
func (s *Service) Get(ctx context.Context, p kernel.Principal, id string) (Dependency, error) {
	return newReads(s, p).editable(ctx, id, false, accessapi.ActionStackDependenciesManage)
}

// Update sets the triggerAlways of p's account's dependency id, when
// expect accepts its version. Its ends are fixed: changing one is a
// delete and a create.
//
// ref: report 18 § "4.2 Operations"
func (s *Service) Update(ctx context.Context, p kernel.Principal, id string, expect kernel.Expect, triggerAlways bool) (Dependency, error) {
	var d Dependency
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		var err error
		if d, err = newReads(s, p).editable(ctx, id, true, accessapi.ActionStackDependenciesManage); err != nil {
			return err
		}
		if err := expect.Check(d.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		d.TriggerAlways = triggerAlways
		d.Version++
		if err := s.store.Write(ctx, d); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.audit(ctx, p, "update", "UPDATE", d, map[string]bool{"triggerAlways": triggerAlways})
	})
	return d, err //nolint:wrapcheck // each step in the transaction names itself
}

// Delete deletes p's account's dependency id with its references, when
// expect accepts its version, and answers it as it was.
func (s *Service) Delete(ctx context.Context, p kernel.Principal, id string, expect kernel.Expect) (Dependency, error) {
	var d Dependency
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		var err error
		if d, err = newReads(s, p).editable(ctx, id, true, accessapi.ActionStackDependenciesManage); err != nil {
			return err
		}
		if err := expect.Check(d.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		if err := s.store.Delete(ctx, p.AccountID, d.ID); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.audit(ctx, p, "delete", "DELETE", d, nil)
	})
	return d, err //nolint:wrapcheck // each step in the transaction names itself
}

// SpaceOf is the space of acct's dependency id's dependant, which the
// access domain's middleware decides a dependency's operations on;
// accessapi.ErrNoSubject when acct lacks it.
func (s *Service) SpaceOf(ctx context.Context, acct kernel.AccountID, id string) (kernel.ULID, error) {
	ref, err := kernel.ParseULID(id)
	if err != nil {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	d, err := s.store.Get(ctx, acct, ref, false)
	if errors.Is(err, ErrNoDependency) {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	return d.Stack.Space, err //nolint:wrapcheck // the store names the read
}

// ReferenceSpaceOf is the space of the dependant of acct's reference id,
// as SpaceOf finds a dependency's.
func (s *Service) ReferenceSpaceOf(ctx context.Context, acct kernel.AccountID, id string) (kernel.ULID, error) {
	ref, err := kernel.ParseULID(id)
	if err != nil {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	refs, err := s.store.References(ctx, acct, []kernel.ULID{ref})
	if err != nil {
		return kernel.ULID{}, err //nolint:wrapcheck // the store names the read
	}
	if len(refs) == 0 {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	return s.SpaceOf(ctx, acct, refs[0].Dependency.String())
}

// audit records p's change to d, with body as the entry's body when it is
// not nil, in the context's transaction. The metadata names both stacks
// by ID and name.
//
// ref: report 18 § "4.2 Operations"
func (s *Service) audit(ctx context.Context, p kernel.Principal, verb, event string, d Dependency, body any) error {
	// Plain fields, so they always encode.
	meta, _ := json.Marshal(struct {
		ID                 string `json:"id"`
		StackID            string `json:"stackId"`
		StackName          string `json:"stackName"`
		DependsOnStackID   string `json:"dependsOnStackId"`
		DependsOnStackName string `json:"dependsOnStackName"`
	}{d.ID.String(), d.Stack.Slug, d.Stack.Name, d.DependsOn.Slug, d.DependsOn.Name})
	e := kernel.AuditEntry{
		AccountID: p.AccountID.ULID,
		Actor:     actorOf(p),
		Action:    ResourceAction + "." + verb,
		EventType: event,
		AffectedResource: kernel.AuditResource{
			Type: ResourceType, ID: d.ID.String(), Metadata: meta,
		},
		RelatedResource: &kernel.AuditResource{Type: "STACK", ID: d.Stack.ID.String()},
	}
	if body != nil {
		e.Body, _ = json.Marshal(body)
	}
	return s.store.Audit(ctx, e) //nolint:wrapcheck // the store names the write
}

// ResourceType is the audit trail's resource type of a dependency, and
// ResourceAction the resource its entries' actions name.
const (
	ResourceType   = "STACK_DEPENDENCY"
	ResourceAction = "stack_dependency"
)

// actor is the audit trail's username of a change a run makes.
const actor = "infraweave"

func actorOf(p kernel.Principal) kernel.AuditActor {
	switch {
	case p.Kind == kernel.PrincipalRun:
		return kernel.AuditActor{Username: actor, Run: p.ActorID}
	case p.Login != "":
		return kernel.AuditActor{Username: p.Login}
	}
	return kernel.AuditActor{Username: p.ActorID.String()}
}

// reads decides what one caller may read and change, deciding each
// space's SPACE_READ once.
type reads struct {
	s    *Service
	p    kernel.Principal
	read map[kernel.ULID]bool
}

func newReads(s *Service, p kernel.Principal) *reads {
	return &reads{s: s, p: p, read: map[kernel.ULID]bool{}}
}

// readable reports whether the caller may read space.
func (r *reads) readable(ctx context.Context, space kernel.ULID) (bool, error) {
	if ok, seen := r.read[space]; seen {
		return ok, nil
	}
	ok, err := r.s.authz.Authorize(ctx, r.p, accessapi.ActionSpaceRead, space)
	if err != nil {
		return false, err //nolint:wrapcheck // the snapshot's read names itself
	}
	r.read[space] = ok
	return ok, nil
}

// both reports whether the caller may read both of d's stacks.
func (r *reads) both(ctx context.Context, d stacksapi.Dependency) (bool, error) {
	for _, space := range []kernel.ULID{d.Stack.Space, d.DependsOn.Space} {
		if ok, err := r.readable(ctx, space); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// stack reads the stack slug, which the caller must read; a *NoStack
// otherwise.
func (r *reads) stack(ctx context.Context, slug string) (core.Stack, error) {
	st, err := r.s.stacks.Stack(ctx, r.p.AccountID, slug)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return core.Stack{}, &NoStack{Slug: slug}
	}
	if err != nil {
		return core.Stack{}, err //nolint:wrapcheck // the stacks service names the read
	}
	ok, err := r.readable(ctx, st.Space)
	switch {
	case err != nil:
		return core.Stack{}, err
	case !ok:
		return core.Stack{}, &NoStack{Slug: slug}
	}
	return st, nil
}

// upstream reads the stack slug as stack does for a new dependency, which
// refuses a stack being deleted as a *Deleting.
func (r *reads) upstream(ctx context.Context, slug string) (stacksapi.Stack, error) {
	st, err := r.stack(ctx, slug)
	switch {
	case err != nil:
		return stacksapi.Stack{}, err
	case st.Deleting:
		return stacksapi.Stack{}, &Deleting{Slug: slug}
	}
	return st.Stack, nil
}

// dependant reads the stack slug as upstream does, whose space the caller
// must also hold STACK_DEPENDENCIES_MANAGE in: a dependency decides what
// the dependant's runs receive and when they run, so a space writer may
// not make one.
//
// ref: decision 0007 § "Enforcement point"
func (r *reads) dependant(ctx context.Context, slug string) (stacksapi.Stack, error) {
	st, err := r.upstream(ctx, slug)
	if err != nil {
		return stacksapi.Stack{}, err
	}
	return st, r.may(ctx, accessapi.ActionStackDependenciesManage, st.Space)
}

// may refuses the caller action, one of the dependency actions, in space as
// a *core.Denied naming SPACE_ADMIN, which covers each and which the
// routes' refusals name.
func (r *reads) may(ctx context.Context, action accessapi.Action, space kernel.ULID) error {
	ok, err := r.s.authz.Authorize(ctx, r.p, action, space)
	switch {
	case err != nil:
		return err //nolint:wrapcheck // the snapshot's read names itself
	case !ok:
		return &core.Denied{Action: accessapi.ActionSpaceAdmin}
	}
	return nil
}

// editable reads the dependency id, locked when lock is set, which the
// caller must read both stacks of and hold action on the dependant's
// space of; ErrNoDependency when it may not read them.
func (r *reads) editable(ctx context.Context, id string, lock bool, action accessapi.Action) (Dependency, error) {
	ref, err := kernel.ParseULID(id)
	if err != nil {
		return Dependency{}, ErrNoDependency
	}
	d, err := r.s.store.Get(ctx, r.p.AccountID, ref, lock)
	if err != nil {
		return Dependency{}, err //nolint:wrapcheck // the store names the read
	}
	if ok, err := r.both(ctx, d.Dependency); err != nil || !ok {
		return Dependency{}, hiddenDependency(err)
	}
	return d, r.may(ctx, action, d.Stack.Space)
}

// hiddenDependency is err, or ErrNoDependency for a dependency the
// caller may not read.
func hiddenDependency(err error) error {
	if err != nil {
		return err
	}
	return ErrNoDependency
}

func errorIs[T error](err error) bool {
	_, ok := errors.AsType[T](err)
	return ok
}

// sortedIDs is ids in order without repeats.
func sortedIDs(ids []kernel.ULID) []kernel.ULID {
	out := slices.Clone(ids)
	slices.SortFunc(out, func(a, b kernel.ULID) int { return strings.Compare(a.String(), b.String()) })
	return slices.Compact(out)
}
