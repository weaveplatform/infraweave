package lock

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
	"github.com/weaveplatform/infraweave/internal/state/core/stackaudit"
	"github.com/weaveplatform/infraweave/internal/state/core/workspace"
	"github.com/weaveplatform/infraweave/internal/state/statetest"
)

// lockList are those of locks whose IDs are among of, in order.
func lockList(locks []model.Lock, of []string) []model.Lock {
	var out []model.Lock
	for _, l := range locks {
		if slices.Contains(of, l.ID) {
			out = append(out, l)
		}
	}
	return out
}

// locksOver is a lock service over m, which holds the stacks too.
func locksOver(m *statetest.Store) *Service {
	return New(Deps{
		DB: statetest.DB{}, Store: m, Stacks: m,
		Workspaces: workspace.New(workspace.Deps{Store: m, Stacks: m}),
	})
}

// TestUnitLockConflicts checks every row of the table of taking a lock:
// nothing held grants either mode, shared locks grant another shared
// lock and refuse an exclusive one naming the oldest, an exclusive lock
// refuses either naming itself, and a run's retry of its lock with the
// same ID and mode is granted again while the same ID in another mode or
// of another run is refused.
//
// ref: decision 0010 § "Locks"
func TestUnitLockConflicts(t *testing.T) {
	a, b, c := kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	for _, tc := range []struct {
		name   string
		held   []model.Lock
		want   model.Lock
		holder string
		after  []string
	}{
		{"nothing held, shared", nil, statetest.LockOf("1", model.Shared, a), "", []string{"1"}},
		{"nothing held, exclusive", nil, statetest.LockOf("1", model.Exclusive, a), "", []string{"1"}},
		{
			"shared held, shared",
			[]model.Lock{statetest.LockOf("1", model.Shared, a)},
			statetest.LockOf("2", model.Shared, b), "",
			[]string{"1", "2"},
		},
		{
			"shared held, exclusive",
			[]model.Lock{statetest.LockOf("1", model.Shared, a), statetest.LockOf("2", model.Shared, b)},
			statetest.LockOf("3", model.Exclusive, c), "1",
			[]string{"1", "2"},
		},
		{
			"exclusive held, shared",
			[]model.Lock{statetest.LockOf("1", model.Exclusive, a)},
			statetest.LockOf("2", model.Shared, b),
			"1",
			[]string{"1"},
		},
		{
			"exclusive held, exclusive",
			[]model.Lock{statetest.LockOf("1", model.Exclusive, a)},
			statetest.LockOf("2", model.Exclusive, b), "1",
			[]string{"1"},
		},
		{
			"a retry",
			[]model.Lock{statetest.LockOf("1", model.Shared, b), statetest.LockOf("2", model.Exclusive, a)},
			statetest.LockOf("2", model.Exclusive, a), "",
			[]string{"1", "2"},
		},
		{
			"the same ID in another mode",
			[]model.Lock{statetest.LockOf("1", model.Shared, a)},
			statetest.LockOf("1", model.Exclusive, a), "1",
			[]string{"1"},
		},
		{
			"the same ID of another run",
			[]model.Lock{statetest.LockOf("1", model.Shared, a)},
			statetest.LockOf("1", model.Shared, b), "1",
			[]string{"1"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := statetest.NewStore()
			s := locksOver(m)
			at := model.Target{Account: kernel.NewAccountID(), Stack: kernel.NewULID()}
			m.Held[at] = slices.Clone(tc.held)
			err := s.Lock(t.Context(), at, tc.want)
			conflict, ok := errors.AsType[*Conflict](err)
			switch {
			case tc.holder == "" && err != nil:
				t.Errorf("Lock = %v, want it granted", err)
			case tc.holder != "" && (!ok || conflict.Holder.ID != tc.holder ||
				string(conflict.Holder.Info) != `{"ID":"`+tc.holder+`"}`):
				t.Errorf("Lock = %v, want a conflict with %s", err, tc.holder)
			case ok && !strings.Contains(err.Error(), conflict.Holder.Run.String()):
				t.Errorf("the conflict %q does not name its holder's run", err)
			}
			if got := statetest.LockIDs(m.Held[at]); !slices.Equal(got, tc.after) {
				t.Errorf("held %v, want %v", got, tc.after)
			}
			if !m.Workspaces[at] {
				t.Error("the workspace was not made to exist")
			}
		})
	}
}

// TestUnitUnlock checks releasing a run's own lock by its ID, a
// mismatched ID answering the holder, an ID nothing holds, a lock of the
// caller's run released from under it answering a conflict with no
// holder, which another run's or another ID's release does not, a
// workspace no lock was taken on, and releasing another run's lock or
// every lock: allowed with Break, recorded as broken and audited naming
// the caller, the workspace and each LockInfo of another run, refused
// with ErrBreak without it.
//
// ref: decision 0010 § "Locks"
// ref: decision 0010 § "Constraints"
func TestUnitUnlock(t *testing.T) {
	me, other := kernel.NewULID(), kernel.NewULID()
	for _, tc := range []struct {
		name     string
		held     []model.Lock
		broken   []model.Lock
		id       string
		brk      bool
		err      error
		holder   string
		noHolder bool
		after    []string
		released []string
	}{
		{
			name: "my lock", held: []model.Lock{statetest.LockOf("1", model.Shared, me), statetest.LockOf("2", model.Shared, other)},
			id: "1", after: []string{"2"},
		},
		{
			name: "a mismatched ID", held: []model.Lock{statetest.LockOf("1", model.Shared, other), statetest.LockOf("2",
				model.Exclusive, me)},
			id: "3", holder: "2", after: []string{"1", "2"},
		},
		{name: "an ID nothing holds", id: "3", after: []string{}},
		{
			name: "my lock, broken", broken: []model.Lock{statetest.LockOf("3", model.Shared, me)}, id: "3",
			noHolder: true, after: []string{},
		},
		{
			name: "another run's lock, broken", broken: []model.Lock{statetest.LockOf("3", model.Shared, other)},
			id: "3", after: []string{},
		},
		{
			name: "another of my locks, broken", broken: []model.Lock{statetest.LockOf("4", model.Shared, me)},
			id: "3", after: []string{},
		},
		{
			name: "my lock, broken, with another held", id: "3",
			held: []model.Lock{statetest.LockOf("1", model.Shared, other)}, broken: []model.Lock{statetest.LockOf("3", model.Shared, me)},
			holder: "1", after: []string{"1"},
		},
		{
			name: "another run's lock, breaking", held: []model.Lock{statetest.LockOf("1", model.Exclusive, other)},
			id: "1", brk: true, after: []string{}, released: []string{"1"},
		},
		{
			name: "another run's lock", held: []model.Lock{statetest.LockOf("1", model.Exclusive, other)}, id: "1",
			err: ErrBreak, after: []string{"1"},
		},
		{
			name: "a force-unlock", brk: true,
			held:  []model.Lock{statetest.LockOf("1", model.Shared, me), statetest.LockOf("2", model.Shared, other)},
			after: []string{}, released: []string{"2"},
		},
		{
			name: "a force-unlock of my locks", brk: true, held: []model.Lock{statetest.LockOf("1", model.Shared, me)},
			after: []string{},
		},
		{
			name: "a force-unlock without breaking", held: []model.Lock{statetest.LockOf("1", model.Shared, me)},
			err: ErrBreak, after: []string{"1"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := statetest.NewStore()
			s := locksOver(m)
			at := model.Target{Account: kernel.NewAccountID(), Stack: kernel.NewULID(), Workspace: "w"}
			m.Stacks = []stacksapi.Stack{{Account: at.Account, ID: at.Stack, Slug: "web", Name: "Web"}}
			m.Workspaces[at], m.Held[at] = true, slices.Clone(tc.held)
			m.BrokenLocks[at] = slices.Clone(tc.broken)
			err := s.Unlock(t.Context(), Unlock{
				Target: at, Run: me, ID: tc.id, Break: tc.brk, RemoteIP: "192.0.2.1",
			})
			conflict, ok := errors.AsType[*Conflict](err)
			switch {
			case tc.holder != "":
				if !ok || conflict.Holder.ID != tc.holder {
					t.Errorf("Unlock = %v, want a conflict with %s", err, tc.holder)
				}
			case tc.noHolder:
				if !ok || conflict.Holder.ID != "" || string(conflict.Holder.Info) != "{}" {
					t.Errorf("Unlock = %v, want a conflict with no holder", err)
				}
			case !errors.Is(err, tc.err):
				t.Errorf("Unlock = %v, want %v", err, tc.err)
			}
			if got := statetest.LockIDs(m.Held[at]); !slices.Equal(got, tc.after) {
				t.Errorf("held %v, want %v", got, tc.after)
			}
			if got, want := statetest.LockIDs(m.BrokenLocks[at]), statetest.LockIDs(append(slices.Clone(tc.broken),
				lockList(tc.held, tc.released)...)); !slices.Equal(got, want) {
				t.Errorf("broken %v, want %v", got, want)
			}
			if tc.released == nil {
				if len(m.Audits) != 0 {
					t.Errorf("audited %+v", m.Audits)
				}
				return
			}
			want := `{"id":"web","name":"Web","released":[`
			for i, id := range tc.released {
				if i > 0 {
					want += ","
				}
				want += `{"ID":"` + id + `"}`
			}
			want += `],"workspace":"w"}`
			if len(m.Audits) != 1 {
				t.Fatalf("audited %+v", m.Audits)
			}
			e := m.Audits[0]
			if e.AccountID != at.Account.ULID || e.Actor != (kernel.AuditActor{
				Username: audit.Infraweave, Run: me,
			}) || e.Action != ActionBreakLock || e.EventType != "DELETE" ||
				e.AffectedResource.Type != stackaudit.ResourceStack ||
				e.AffectedResource.ID != at.Stack.String() ||
				string(e.AffectedResource.Metadata) != want || e.RelatedResource == nil ||
				e.RelatedResource.Type != ResourceRun || e.RelatedResource.ID != me.String() ||
				e.RemoteIP != "192.0.2.1" {
				t.Errorf("audit entry %+v, metadata %s; want %s", e, e.AffectedResource.Metadata,
					want)
			}
		})
	}
	m := statetest.NewStore()
	if err := locksOver(m).Unlock(t.Context(), Unlock{Run: me, ID: "1"}); !errors.Is(
		err,
		ErrNoWorkspace,
	) {
		t.Errorf("a workspace no lock was taken on = %v", err)
	}
}

// TestUnitRunEnded checks that a terminal state releases the run's locks
// in its account alone, and the record of those released from under it,
// and any other state none.
func TestUnitRunEnded(t *testing.T) {
	m := statetest.NewStore()
	s := locksOver(m)
	acct, run, other := kernel.NewAccountID(), kernel.NewULID(), kernel.NewULID()
	mine := model.Target{Account: acct, Stack: kernel.NewULID()}
	theirs := model.Target{Account: kernel.NewAccountID(), Stack: kernel.NewULID()}
	m.Held[mine] = []model.Lock{statetest.LockOf("1", model.Shared, run), statetest.LockOf("2", model.Shared, other)}
	m.Held[theirs] = []model.Lock{statetest.LockOf("3", model.Shared, run)}
	m.BrokenLocks[mine] = []model.Lock{statetest.LockOf("4", model.Shared, run), statetest.LockOf("5", model.Shared, other)}
	if err := s.RunEnded(t.Context(), acct, run, kernel.RunStatePlanning); err != nil ||
		len(m.Held[mine]) != 2 || len(m.BrokenLocks[mine]) != 2 {
		t.Errorf("a planning run = %v, held %v, broken %v", err, statetest.LockIDs(m.Held[mine]),
			statetest.LockIDs(m.BrokenLocks[mine]))
	}
	if err := s.RunEnded(t.Context(), acct, run, kernel.RunStateFailed); err != nil ||
		!slices.Equal(statetest.LockIDs(m.Held[mine]), []string{"2"}) || len(m.Held[theirs]) != 1 ||
		!slices.Equal(statetest.LockIDs(m.BrokenLocks[mine]), []string{"5"}) {
		t.Errorf("a failed run = %v, held %v and %v, broken %v", err, statetest.LockIDs(m.Held[mine]),
			statetest.LockIDs(m.Held[theirs]), statetest.LockIDs(m.BrokenLocks[mine]))
	}
}

// TestUnitLocksDown checks that each failing store method fails a lock or
// an unlock that reaches it, recording nothing after it.
func TestUnitLocksDown(t *testing.T) {
	me, other := kernel.NewULID(), kernel.NewULID()
	at := model.Target{Account: kernel.NewAccountID(), Stack: kernel.NewULID()}
	for _, method := range []string{"Hold", "OpenWorkspace", "LockWorkspace", "Locks", "AddLock"} {
		m := statetest.NewStore()
		m.FailMethod = method
		if err := locksOver(m).Lock(t.Context(), at, statetest.LockOf("1", model.Shared, me)); !errors.Is(err,
			statetest.ErrDown) ||
			len(m.Held[at]) != 0 {
			t.Errorf("Lock with %s failing = %v, held %v", method, err, statetest.LockIDs(m.Held[at]))
		}
	}
	for _, method := range []string{"LockWorkspace", "Locks", "RemoveLocks", "BreakLocks", "Audit"} {
		m := statetest.NewStore()
		m.FailMethod = method
		m.Stacks = []stacksapi.Stack{{Account: at.Account, ID: at.Stack}}
		m.Workspaces[at], m.Held[at] = true, []model.Lock{statetest.LockOf("1", model.Shared, other)}
		err := locksOver(m).Unlock(t.Context(), Unlock{Target: at, Run: me, Break: true})
		if !errors.Is(err, statetest.ErrDown) || len(m.Audits) != 0 {
			t.Errorf("Unlock with %s failing = %v, audited %v", method, err, m.Audits)
		}
	}
	m := statetest.NewStore()
	m.FailMethod, m.Workspaces[at] = "Broken", true
	if err := locksOver(m).Unlock(t.Context(),
		Unlock{Target: at, Run: me, ID: "1"}); !errors.Is(err, statetest.ErrDown) {
		t.Errorf("Unlock with Broken failing = %v", err)
	}
	m = statetest.NewStore()
	m.FailMethod = "ReleaseRun"
	if err := locksOver(m).RunEnded(t.Context(), at.Account, me, kernel.RunStateFinished); !errors.Is(
		err,
		statetest.ErrDown,
	) {
		t.Errorf("RunEnded with ReleaseRun failing = %v", err)
	}
	if err := locksOver(m).Lock(t.Context(), model.Target{Workspace: "\x00"},
		statetest.LockOf("1", model.Shared, me)); !errors.Is(err, workspace.ErrWorkspaceName) {
		t.Errorf("a workspace name the table refuses = %v", err)
	}
}
