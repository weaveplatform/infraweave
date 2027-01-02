package model

import (
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Target is the workspace a request names, of a stack in an account.
type Target struct {
	Account   kernel.AccountID
	Stack     kernel.ULID
	Workspace string
}

// DefaultName is the name a stack's default workspace answers, whose
// stored name is empty.
//
// ref: decision 0010 § "Storage"
const DefaultName = "default"

// Workspace is a stack's workspace as the Tofu Workspaces operations
// answer it: Name is as stored, empty for the default workspace; Locked
// is whether any lock is held on it, and TriggeredBy the login or trigger
// that created the run whose lock holds it, empty when none is held or
// that run names none.
type Workspace struct {
	ID          kernel.ULID
	Stack       kernel.ULID
	Name        string
	CreatedAt   time.Time
	Locked      bool
	TriggeredBy string
}

// DisplayName is w's name, DefaultName for the default workspace.
func (w Workspace) DisplayName() string {
	if w.Name == "" {
		return DefaultName
	}
	return w.Name
}

// LockedBy is who triggered the run whose lock holds w, nil when w is
// free or that run names no one.
func (w Workspace) LockedBy() *string {
	if !w.Locked || w.TriggeredBy == "" {
		return nil
	}
	return new(w.TriggeredBy)
}

// Target is w's workspace in acct.
func (w Workspace) Target(acct kernel.AccountID) Target {
	return Target{Account: acct, Stack: w.Stack, Workspace: w.Name}
}

// WorkspaceFields are the fields a workspace search filters, and the orderable
// ones order: its name, DefaultName for the default workspace, its
// stack's slug, and whether a lock is held on it.
//
// ref: decision 0010 § "Rollback, searches and retention"
var WorkspaceFields = []search.Field{
	{Name: "name", Type: search.String, Orderable: true},
	{Name: "stack", Type: search.String, Orderable: true},
	{Name: "isLocked", Type: search.Boolean},
}

// WorkspaceScope is what a workspace search sees: the spaces the caller
// may read and the stacks in them, whose workspaces it reads.
type WorkspaceScope struct {
	Reachable []kernel.ULID
	Stacks    []stacksapi.Stack
}
