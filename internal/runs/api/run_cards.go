package api

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// RunCard is a run as a message about it names it, in its current state.
// Stack is the stack or, with IsModule, the module it belongs to. Title is
// a module's run's own, empty for a run its commit's message titles.
// TriggeredBy is empty when nothing recorded who did, and Delta nil until a
// plan is recorded.
type RunCard struct {
	ID             kernel.ULID
	Stack          kernel.ULID
	IsModule       bool
	Type           kernel.RunType
	DriftDetection bool
	State          kernel.RunState
	Sequence       int64
	Title          string
	CommitMessage  string
	CommitAuthor   string
	TriggeredBy    string
	Delta          *kernel.PlanDelta
}

// ResourceChange is one resource a run changes: its address and what
// happens to it, the reference's EntityChangeType. It holds none of the
// resource's values, as the run's own list of changes doesn't.
type ResourceChange struct{ Address, Action string }

// ChangedResources are the first of the resources a run changes, in its
// plan's order, and how many there are.
type ChangedResources struct {
	Changes []ResourceChange
	Total   int
}

// RunCards supplies what a message about a run shows. Reads join the
// transaction carried by ctx. A run the account lacks is
// ErrCheckRunNotFound.
type RunCards interface {
	Card(ctx context.Context, account kernel.AccountID, run kernel.ULID) (RunCard, error)
	// ChangedResources reads at most limit of the resources run changes. A
	// run that recorded none, or whose record has expired, changes none.
	ChangedResources(ctx context.Context, account kernel.AccountID, run kernel.ULID, limit int) (ChangedResources, error)
}
