package read

import (
	"context"
	"slices"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Comment is a comment on a run: the login that wrote it, its Markdown
// body and when it was written.
type Comment struct {
	ID       kernel.ULID
	Username string
	Body     string
	At       time.Time
}

// Guards are why a run cannot be retried, why it cannot be promoted and why
// the caller cannot confirm it, each empty when it can be.
type Guards struct {
	Retry   string
	Promote string
	Confirm string
}

// What a retry and a promotion need of a run, which a blocker answers.
const (
	needsRetryType       = "a retry needs a proposed or tracked run"
	needsRetryEnded      = "a retry needs a run that has ended"
	needsRetryUnfinished = "a retry needs a run that ended other than in FINISHED"
	needsRetryCommit     = "a retry needs a run on a commit, not on a local workspace"
	needsRetryTracked    = "a retry needs a tracked run on the stack's tracked commit"
	needsPromoteType     = "a promotion needs a proposed run"
	needsPromoteCommit   = "a promotion needs a run on a commit, not on a local workspace"
	needsPromoteStack    = "a promotion needs a stack that allows run promotion"
	needsPromoteNewer    = "a promotion needs a commit newer than the stack's tracked commit"
)

// ConfirmNeedsPlan and ConfirmNeedsApproval are what a confirm refuses a
// waiting run for, in the words its confirmBlocker gives.
const (
	ConfirmNeedsPlan     = "a confirm needs the plan the run saved, which has expired"
	ConfirmNeedsApproval = "confirmation needs approval from every applicable policy"
)

// confirmNotWaiting is the reference's text, and confirmForbidden the
// confirm route's own refusal.
//
// ref: Spacelift as observed, 2026-12-24
const (
	confirmNotWaiting = "this run is not confirmable"
	confirmForbidden  = "You may not perform RUN_CONFIRM here."
)

// RetryBlocker is why r cannot be retried, empty when it can: a retry
// takes a proposed or tracked run, or a module's test run, that ended
// other than in FINISHED, on a commit, and a tracked run must still be on st's tracked commit.
// Whether the repository still has the commit is the retry's to find
// out, as a read does not ask the repository.
//
// ref: decision 0008 § "The state machine is the authority", runRetry
func RetryBlocker(r lifecycle.Run, st stacksapi.Settings) string {
	switch {
	case r.Type != kernel.RunTypeProposed && r.Type != kernel.RunTypeTracked && (r.Module == nil || r.Type != kernel.RunTypeTesting):
		return needsRetryType
	case !r.State.Terminal():
		return needsRetryEnded
	case r.State == kernel.RunStateFinished:
		return needsRetryUnfinished
	case r.LocalPreview():
		return needsRetryCommit
	case r.Type == kernel.RunTypeTracked && (st.TrackedCommit == nil || r.Commit.Hash != st.TrackedCommit.Hash):
		return needsRetryTracked
	}
	return ""
}

// NeedsRetryVersion is why a module's run that tests a version cannot be
// retried, in Spacelift's words.
//
// ref: capture C358
const NeedsRetryVersion = "cannot retry a module testing run that belongs to a version"

// ModuleRetryBlocker is why the module's run r cannot be retried: one
// that tests a version never is, and any other by the type rule.
func (s *Service) ModuleRetryBlocker(ctx context.Context, r lifecycle.Run) (string, error) {
	versions, err := s.versionsOf(ctx, r.Account, []lifecycle.Run{r})
	if err != nil {
		return "", err
	}
	return moduleRetryBlocker(r, stacksapi.Settings{}, versions), nil
}

// moduleRetryBlocker is why r, a run of the stack st or of a module,
// cannot be retried, over versions, the versions of the module runs
// being read: a module's run has no stack, so st is zero for it.
func moduleRetryBlocker(r lifecycle.Run, st stacksapi.Settings, versions map[kernel.ULID]kernel.ULID) string {
	if _, ok := versions[r.ID]; ok {
		return NeedsRetryVersion
	}
	return RetryBlocker(r, st)
}

// PromoteBlocker is why r, a run of the stack st, cannot be promoted,
// empty when it can: a promotion takes a proposed run on a commit newer,
// by commit time, than the stack's tracked commit, on a stack that allows
// promotion. Any commit is newer than none.
//
// ref: report 08 § "7. Promotion, autodeploy, autoretry and the PR loop"
func PromoteBlocker(r lifecycle.Run, st stacksapi.Settings) string {
	switch {
	case r.Type != kernel.RunTypeProposed:
		return needsPromoteType
	case r.LocalPreview():
		return needsPromoteCommit
	case !st.GithubActionDeploy:
		return needsPromoteStack
	case st.TrackedCommit != nil && !r.Commit.Timestamp.After(st.TrackedCommit.Timestamp):
		return needsPromoteNewer
	}
	return ""
}

// ConfirmBlocker is why a caller holding held cannot confirm r, empty when
// it can: a confirm takes a run waiting for confirmation whose saved plan
// has not expired and whose approval policies approve.
func ConfirmBlocker(r lifecycle.Run, expired, needsApproval bool, held []accessapi.Action) string {
	switch {
	case r.State != kernel.RunStateUnconfirmed:
		return confirmNotWaiting
	case expired:
		return ConfirmNeedsPlan
	case needsApproval:
		return ConfirmNeedsApproval
	case !slices.Contains(held, accessapi.ActionRunConfirm):
		return confirmForbidden
	}
	return ""
}
