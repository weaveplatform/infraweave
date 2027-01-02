package statetest

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
)

func (m *Store) LockForRun(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Settings, error) {
	if err := m.Failing("LockForRun"); err != nil {
		return stacksapi.Settings{}, err
	}
	set, ok := m.Settings[id]
	if !ok || set.Account != acct {
		return stacksapi.Settings{}, stacksapi.ErrNotFound
	}
	m.LockedRun = append(m.LockedRun, id.String()+InTx(ctx))
	return set, nil
}

var ErrDown = errors.New("down")

// Store is an in-memory Store and Stacks: the workspaces that exist, each
// one's locks oldest first, the locks released from under their runs and
// current version, the workspaces that have an ID, the stacks with their
// settings and each stack LockForRun locked, and the audit entries
// recorded. fail names the one method that fails with ErrDown.
type Store struct {
	Workspaces      map[model.Target]bool
	Held            map[model.Target][]model.Lock
	BrokenLocks     map[model.Target][]model.Lock
	CurrentVersions map[model.Target]model.Version
	Versions        map[kernel.ULID]model.Version
	Named           map[kernel.ULID]model.Target
	Stacks          []stacksapi.Stack
	Settings        map[kernel.ULID]stacksapi.Settings
	LockedRun       []string
	Audits          []kernel.AuditEntry
	FailMethod      string
	// rolledBack are the stacks RolledBack answers.
	RolledBackStacks []kernel.ULID
	// searched is the last search's or suggestion's input and scope.
	Searched struct {
		In       any
		Scope    model.WorkspaceScope
		Versions model.VersionScope
		Account  kernel.AccountID
	}
}

// NewStore returns an empty store.
func NewStore() *Store {
	return &Store{
		Workspaces:      map[model.Target]bool{},
		Held:            map[model.Target][]model.Lock{},
		BrokenLocks:     map[model.Target][]model.Lock{},
		CurrentVersions: map[model.Target]model.Version{},
		Versions:        map[kernel.ULID]model.Version{},
		Named:           map[kernel.ULID]model.Target{},
		Settings:        map[kernel.ULID]stacksapi.Settings{},
	}
}

func (m *Store) Failing(method string) error {
	if m.FailMethod == method {
		return ErrDown
	}
	return nil
}

func (m *Store) Hold(context.Context, kernel.AccountID, kernel.ULID) error {
	return m.Failing("Hold")
}

func (m *Store) OpenWorkspace(_ context.Context, acct kernel.AccountID, stack kernel.ULID, name string) error {
	m.Workspaces[model.Target{Account: acct, Stack: stack, Workspace: name}] = true
	return m.Failing("OpenWorkspace")
}

func (m *Store) LockWorkspace(_ context.Context, t model.Target) (bool, error) {
	return m.Workspaces[t], m.Failing("LockWorkspace")
}

func (m *Store) Locks(_ context.Context, t model.Target) ([]model.Lock, error) {
	return slices.Clone(m.Held[t]), m.Failing("Locks")
}

func (m *Store) AddLock(_ context.Context, t model.Target, l model.Lock) error {
	if err := m.Failing("AddLock"); err != nil {
		return err
	}
	m.Held[t] = append(m.Held[t], l)
	return nil
}

func (m *Store) RemoveLocks(_ context.Context, t model.Target, ids []string) error {
	if err := m.Failing("RemoveLocks"); err != nil {
		return err
	}
	m.Held[t] = slices.DeleteFunc(
		m.Held[t],
		func(l model.Lock) bool { return slices.Contains(ids, l.ID) },
	)
	return nil
}

func (m *Store) BreakLocks(_ context.Context, t model.Target, locks []model.Lock) error {
	if err := m.Failing("BreakLocks"); err != nil {
		return err
	}
	m.BrokenLocks[t] = append(m.BrokenLocks[t], locks...)
	return nil
}

func (m *Store) Broken(_ context.Context, t model.Target, id string, run kernel.ULID) (bool, error) {
	return slices.ContainsFunc(m.BrokenLocks[t], func(l model.Lock) bool {
		return l.ID == id && l.Run == run
	}), m.Failing("Broken")
}

func (m *Store) ReleaseRun(_ context.Context, acct kernel.AccountID, run kernel.ULID) error {
	if err := m.Failing("ReleaseRun"); err != nil {
		return err
	}
	mine := func(l model.Lock) bool { return l.Run == run }
	for t := range m.Held {
		if t.Account == acct {
			m.Held[t] = slices.DeleteFunc(m.Held[t], mine)
		}
	}
	for t := range m.BrokenLocks {
		if t.Account == acct {
			m.BrokenLocks[t] = slices.DeleteFunc(m.BrokenLocks[t], mine)
		}
	}
	return nil
}

func (m *Store) Audit(_ context.Context, e kernel.AuditEntry) error {
	if err := m.Failing("Audit"); err != nil {
		return err
	}
	m.Audits = append(m.Audits, e)
	return nil
}

func (m *Store) Current(_ context.Context, t model.Target) (model.Version, bool, error) {
	v, ok := m.CurrentVersions[t]
	return v, ok, m.Failing("Current")
}

func (m *Store) AddVersion(_ context.Context, acct kernel.AccountID, v model.Version) error {
	if err := m.Failing("AddVersion"); err != nil {
		return err
	}
	m.CurrentVersions[model.Target{Account: acct, Stack: v.Stack, Workspace: v.Workspace}] = v
	m.Versions[v.ID] = v
	return nil
}

func (m *Store) Version(_ context.Context, _ kernel.AccountID, id kernel.ULID) (model.Version, bool, error) {
	v, ok := m.Versions[id]
	return v, ok, m.Failing("Version")
}

func (m *Store) Purge(context.Context, kernel.AccountID, *kernel.ULID, int) ([]string, bool, error) {
	return nil, true, m.Failing("Purge")
}

func (m *Store) Expired(context.Context, model.Expired, time.Duration, int) ([]model.Expired, error) {
	return nil, m.Failing("Expired")
}

func (m *Store) DeleteVersions(context.Context, kernel.AccountID, []kernel.ULID) ([]string, error) {
	return nil, m.Failing("DeleteVersions")
}

// LockOf is a lock of run with id in mode, whose LockInfo names id.
func LockOf(id string, mode model.Mode, run kernel.ULID) model.Lock {
	return model.Lock{ID: id, Mode: mode, Run: run, Info: json.RawMessage(`{"ID":"` + id + `"}`)}
}

// LockIDs are the IDs of locks, in order.
func LockIDs(locks []model.Lock) []string {
	out := make([]string, 0, len(locks))
	for _, l := range locks {
		out = append(out, l.ID)
	}
	return out
}

func (m *Store) SearchVersions(_ context.Context, in search.Input, scope model.VersionScope) (search.Result[model.Version], error) {
	m.Searched.In, m.Searched.Versions = in, scope
	var out search.Result[model.Version]
	for _, v := range m.Versions {
		if v.Stack == scope.Stack && v.Workspace == scope.Workspace {
			out.Edges = append(out.Edges, search.Edge[model.Version]{Node: v})
		}
	}
	return out, m.Failing("SearchVersions")
}

func (m *Store) RolledBack(_ context.Context, acct kernel.AccountID, stacks []kernel.ULID) ([]kernel.ULID, error) {
	m.Searched.Account = acct
	var out []kernel.ULID
	for _, id := range m.RolledBackStacks {
		if slices.Contains(stacks, id) {
			out = append(out, id)
		}
	}
	return out, m.Failing("RolledBack")
}

func (m *Store) Get(_ context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error) {
	return m.stack(func(st stacksapi.Stack) bool { return st.Account == acct && st.ID == id }, "Get")
}

func (m *Store) BySlug(_ context.Context, acct kernel.AccountID, slug string) (stacksapi.Stack, error) {
	return m.stack(func(st stacksapi.Stack) bool { return st.Account == acct && st.Slug == slug }, "BySlug")
}

func (m *Store) stack(match func(stacksapi.Stack) bool, method string) (stacksapi.Stack, error) {
	if err := m.Failing(method); err != nil {
		return stacksapi.Stack{}, err
	}
	if i := slices.IndexFunc(m.Stacks, match); i >= 0 {
		return m.Stacks[i], nil
	}
	return stacksapi.Stack{}, stacksapi.ErrNotFound
}

func (m *Store) InSpaces(_ context.Context, acct kernel.AccountID, spaces []kernel.ULID) ([]stacksapi.Stack, error) {
	var out []stacksapi.Stack
	for _, st := range m.Stacks {
		if st.Account == acct && slices.Contains(spaces, st.Space) {
			out = append(out, st)
		}
	}
	return out, m.Failing("InSpaces")
}

// view is the workspace id names as the store answers it, with the lock
// that holds it.
func (m *Store) view(id kernel.ULID, t model.Target) model.Workspace {
	w := model.Workspace{ID: id, Stack: t.Stack, Name: t.Workspace}
	if held := m.Held[t]; len(held) > 0 {
		w.Locked, w.TriggeredBy = true, model.Holder(held).TriggeredBy
	}
	return w
}

func (m *Store) WorkspaceByID(_ context.Context, acct kernel.AccountID, id kernel.ULID) (model.Workspace, bool, error) {
	t, ok := m.Named[id]
	if !ok || t.Account != acct {
		return model.Workspace{}, false, m.Failing("WorkspaceByID")
	}
	return m.view(id, t), true, m.Failing("WorkspaceByID")
}

func (m *Store) LockStackWorkspaces(_ context.Context, acct kernel.AccountID, stack kernel.ULID) ([]model.Workspace, error) {
	var out []model.Workspace
	for id, t := range m.Named {
		if t.Account == acct && t.Stack == stack {
			out = append(out, model.Workspace{ID: id, Stack: stack, Name: t.Workspace})
		}
	}
	slices.SortFunc(out, func(a, b model.Workspace) int { return strings.Compare(a.Name, b.Name) })
	return out, m.Failing("LockStackWorkspaces")
}

func (m *Store) SearchWorkspaces(_ context.Context, acct kernel.AccountID, in search.Input, scope model.WorkspaceScope) (search.Result[model.Workspace], error) {
	m.Searched.In, m.Searched.Scope, m.Searched.Account = in, scope, acct
	var out search.Result[model.Workspace]
	for id, t := range m.Named {
		if slices.ContainsFunc(scope.Stacks, func(st stacksapi.Stack) bool { return st.ID == t.Stack }) {
			out.Edges = append(out.Edges, search.Edge[model.Workspace]{Cursor: id.String(), Node: m.view(id, t)})
		}
	}
	return out, m.Failing("SearchWorkspaces")
}

func (m *Store) SuggestWorkspaces(_ context.Context, acct kernel.AccountID, in search.SuggestionsInput, scope model.WorkspaceScope) (search.Suggestions, error) {
	m.Searched.In, m.Searched.Scope, m.Searched.Account = in, scope, acct
	return search.Suggestions{Count: len(scope.Stacks)}, m.Failing("SuggestWorkspaces")
}
