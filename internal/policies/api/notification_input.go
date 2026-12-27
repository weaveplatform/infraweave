package api

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// NotificationInputBuilder projects one event and what other domains know
// of it into a notification policy's input. The events domain binds it
// lazily after policy selection.
type NotificationInputBuilder interface {
	BuildNotificationInput(context.Context, NotificationFacts) (json.RawMessage, error)
}

// NotificationFacts is one event of the account AccountName: exactly one
// of Run, InternalError, ModuleVersion and WorkerUsage. The last two are
// documents their domains write in the contract's own shape. Webhooks are
// the named webhooks a policy may route to.
type NotificationFacts struct {
	AccountName   string
	Webhooks      []WebhookFacts
	Run           *RunUpdatedFacts
	InternalError *InternalErrorFacts
	ModuleVersion json.RawMessage
	WorkerUsage   json.RawMessage
}

// WebhookFacts is one named webhook.
type WebhookFacts struct {
	ID     string
	Labels []string
}

// InternalErrorFacts is something infraweave failed at.
type InternalErrorFacts struct{ Error, Message, Severity string }

// RunUpdatedFacts is one change of a run's state. Subject holds the run in
// the state it changed to and the stack or module it belongs to. History
// ends with that state, and Timing holds how long the run was in each
// state before it. Plan is nil when no plan policy judged the run.
type RunUpdatedFacts struct {
	Subject        RunInputFacts
	Note, Username string
	History        []TransitionFacts
	Timing         []StateTimingFacts
	Receipts       []ReceiptFacts
	Plan           *PlanDecision
	URL            string
}

// StateTimingFacts is how long a run was in one state.
type StateTimingFacts struct {
	State    kernel.RunState
	Duration time.Duration
}

// ReceiptFacts is what a run's policy evaluation came to.
type ReceiptFacts struct {
	Type, Name, Outcome string
	Flags               []string
}

// ErrNoEventRun is a run_updated event whose run or transition is gone.
var ErrNoEventRun = errors.New("policies: the event's run is gone")

// EventRuns supplies what a run_updated event's document leaves out, for
// the policies that route it. The runs domain implements it.
type EventRuns interface {
	// RunAt is account's run as it was at its transition sequence: its
	// state, history and time in each state then, with its stack or module
	// and the plan's changes as they are now. The document's own members,
	// such as the receipts, are absent. It takes no lock on the run, so a
	// slow reader holds up no transition. A run or transition that is not
	// there is ErrNoEventRun.
	RunAt(ctx context.Context, account kernel.AccountID, run kernel.ULID, sequence int64) (RunUpdatedFacts, error)
}
