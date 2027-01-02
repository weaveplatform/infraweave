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

// TestUnitWorkspaceLockedBy checks that a workspace answers the run that
// holds it as a conflict names it: the exclusive lock's, else the oldest
// shared lock's.
func TestUnitWorkspaceLockedBy(t *testing.T) {
	f := statetest.NewFixture()
	for id, want := range map[kernel.ULID]string{f.Default: "alice", f.Green: "carol", f.Blue: ""} {
		w, ok, err := f.Store.WorkspaceByID(t.Context(), f.Stack.Account, id)
		if got := w.LockedBy(); err != nil || !ok || (got == nil) != (want == "") ||
			(got != nil && *got != want) {
			t.Errorf("%s locked by %v, want %q", w.Name, got, want)
		}
	}
}

// TestUnitUnlockWorkspace checks that releasing a workspace deletes every
// lock on it, records each as broken, so its run's own release answers a
// conflict, and records one entry naming the caller, its address, the
// workspace and each LockInfo released; that a free workspace answers as
// it is and records nothing; that an in-run caller acts as its run; and
// that a workspace the account lacks, or no workspace ID, is ErrNotFound.
//
// ref: decision 0010 § "Locks"
func TestUnitUnlockWorkspace(t *testing.T) {
	f := statetest.NewFixture()
	w, err := locksOver(f.Store).UnlockWorkspace(t.Context(), f.User("dave"), "192.0.2.1", f.Default.String())
	if err != nil || w.ID != f.Default || w.Locked || w.LockedBy() != nil || w.DisplayName() != model.DefaultName {
		t.Fatalf("UnlockWorkspace = %+v, %v", w, err)
	}
	if held := f.Store.Held[f.Target("")]; len(held) != 0 {
		t.Errorf("%v outlive the release", statetest.LockIDs(held))
	}
	if broken := statetest.LockIDs(f.Store.BrokenLocks[f.Target("")]); !slices.Equal(broken, []string{"a", "b"}) {
		t.Errorf("broken %v, want a and b", broken)
	}
	if _, ok := errors.AsType[*Conflict](locksOver(f.Store).Unlock(t.Context(), Unlock{
		Target: f.Target(""), Run: f.Store.BrokenLocks[f.Target("")][0].Run, ID: "a",
	})); !ok {
		t.Error("the run whose lock was released releases it unrefused")
	}
	if len(f.Store.Audits) != 1 {
		t.Fatalf("%d entries, want one", len(f.Store.Audits))
	}
	e := f.Store.Audits[0]
	meta := string(e.AffectedResource.Metadata)
	if e.AccountID != f.Stack.Account.ULID || e.Actor != (kernel.AuditActor{Username: "oidc::dave"}) ||
		e.Action != ActionBreakLock || e.EventType != "DELETE" ||
		e.AffectedResource.Type != stackaudit.ResourceStack || e.AffectedResource.ID != f.Stack.ID.String() ||
		!strings.Contains(meta, `"workspaceId":"`+f.Default.String()+`"`) ||
		!strings.Contains(meta, `"workspace":""`) ||
		!strings.Contains(meta, `{"ID":"a"}`) || !strings.Contains(meta, `{"ID":"b"}`) ||
		e.RemoteIP != "192.0.2.1" {
		t.Errorf("the release recorded %+v with %s", e, meta)
	}

	again, err := locksOver(f.Store).UnlockWorkspace(t.Context(), f.User("dave"), "192.0.2.1", f.Default.String())
	if err != nil || again != w || len(f.Store.Audits) != 1 {
		t.Errorf("a free workspace = %+v, %v after %d entries", again, err, len(f.Store.Audits))
	}

	run := kernel.Principal{Kind: kernel.PrincipalRun, AccountID: f.Stack.Account, ActorID: kernel.NewULID()}
	if _, err := locksOver(f.Store).UnlockWorkspace(t.Context(), run, "192.0.2.1", f.Green.String()); err != nil {
		t.Fatal(err)
	}
	if got := f.Store.Audits[len(f.Store.Audits)-1].Actor; got != (kernel.AuditActor{
		Username: audit.Infraweave, Run: run.ActorID,
	}) {
		t.Errorf("an in-run release recorded %+v", got)
	}

	stranger := f.User("dave")
	stranger.AccountID = kernel.NewAccountID()
	for _, tc := range []struct {
		p   kernel.Principal
		raw string
	}{
		{f.User("dave"), kernel.NewULID().String()},
		{f.User("dave"), "not-an-id"},
		{stranger, f.Blue.String()},
	} {
		if _, err := locksOver(f.Store).UnlockWorkspace(t.Context(), tc.p, "192.0.2.1", tc.raw); !errors.Is(err, workspace.ErrNotFound) {
			t.Errorf("workspace %q of another account or none = %v", tc.raw, err)
		}
	}
	delete(f.Store.Workspaces, f.Target("blue"))
	if _, err := locksOver(f.Store).UnlockWorkspace(t.Context(), f.User("dave"), "192.0.2.1", f.Blue.String()); !errors.Is(err,
		workspace.ErrNotFound) {
		t.Errorf("a workspace deleted after its read = %v", err)
	}
}

// TestUnitUnlockStack checks that releasing a stack's workspaces deletes
// every lock on each, records each as broken and an entry for each
// workspace released, with the caller's address, and answers
// those it unlocked by name, leaving the free one out; that a stack with
// none locked answers an empty list; and that a stack the account lacks
// is stacksapi.ErrNotFound.
//
// ref: decision 0010 § "Locks"
func TestUnitUnlockStack(t *testing.T) {
	f := statetest.NewFixture()
	got, err := locksOver(f.Store).UnlockStack(t.Context(), f.User("dave"), "192.0.2.1", "app")
	names := make([]string, len(got))
	for i, w := range got {
		names[i] = w.DisplayName()
		if w.Locked || w.LockedBy() != nil {
			t.Errorf("%s answers locked", names[i])
		}
	}
	if err != nil || !slices.Equal(names, []string{model.DefaultName, "green"}) {
		t.Fatalf("UnlockStack = %v, %v", names, err)
	}
	for _, name := range []string{"", "green"} {
		if held := f.Store.Held[f.Target(name)]; len(held) != 0 {
			t.Errorf("%v outlive the release of %q", statetest.LockIDs(held), name)
		}
	}
	if len(f.Store.Audits) != 2 || !strings.Contains(string(f.Store.Audits[1].AffectedResource.Metadata),
		`"workspaceId":"`+f.Green.String()+`"`) || f.Store.Audits[1].RemoteIP != "192.0.2.1" {
		t.Errorf("the releases recorded %+v", f.Store.Audits)
	}
	if broken := statetest.LockIDs(f.Store.BrokenLocks[f.Target("green")]); !slices.Equal(broken, []string{"x"}) {
		t.Errorf("broken %v on green, want x", broken)
	}

	again, err := locksOver(f.Store).UnlockStack(t.Context(), f.User("dave"), "192.0.2.1", "app")
	if err != nil || again == nil || len(again) != 0 || len(f.Store.Audits) != 2 {
		t.Errorf("a stack with no lock = %v, %v", again, err)
	}
	if _, err := locksOver(f.Store).UnlockStack(t.Context(), f.User("dave"), "192.0.2.1", "gone"); !errors.Is(err,
		stacksapi.ErrNotFound) {
		t.Errorf("a stack the account lacks = %v", err)
	}
}

// TestUnitWorkspacesDown checks that each failing method fails a release
// that reaches it, answering nothing.
func TestUnitWorkspacesDown(t *testing.T) {
	for _, method := range []string{
		"WorkspaceByID", "LockWorkspace", "Locks", "RemoveLocks", "BreakLocks", "Audit",
	} {
		f := statetest.NewFixture()
		f.Store.FailMethod = method
		if w, err := locksOver(f.Store).UnlockWorkspace(t.Context(), f.User("dave"), "192.0.2.1", f.Default.String()); !errors.Is(err,
			statetest.ErrDown) || w != (model.Workspace{}) {
			t.Errorf("UnlockWorkspace with %s failing = %+v, %v", method, w, err)
		}
	}
	for _, method := range []string{
		"BySlug", "LockStackWorkspaces", "Locks", "RemoveLocks", "BreakLocks", "Audit",
	} {
		f := statetest.NewFixture()
		f.Store.FailMethod = method
		if _, err := locksOver(f.Store).UnlockStack(t.Context(), f.User("dave"), "192.0.2.1", "app"); !errors.Is(err, statetest.ErrDown) {
			t.Errorf("UnlockStack with %s failing = %v", method, err)
		}
	}
}
