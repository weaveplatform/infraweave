package api

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ActionRefused is an action the stack or its run does not allow, in the
// words the API's operation answers. Keep reports that the transaction holds
// what the refusal itself records, such as the approval policies' evidence,
// and is to be committed all the same.
type ActionRefused struct {
	Detail string
	Keep   bool
}

func (e *ActionRefused) Error() string { return "runs: " + e.Detail }

// Actions are what a person does to a stack's runs from another domain, the
// same as the API's operations: the stack's lock, the approvals and the
// history hold alike. The caller has decided that p may; p's login is the
// name in the run's history. Each joins the transaction ctx carries, and a
// refusal is an *ActionRefused.
type Actions interface {
	// Trigger creates a tracked run of the stack slug on its tracked commit,
	// or answers the one of that commit that has not ended.
	Trigger(ctx context.Context, p kernel.Principal, slug string) (kernel.ULID, error)
	Confirm(ctx context.Context, p kernel.Principal, slug string, run kernel.ULID) error
	Discard(ctx context.Context, p kernel.Principal, slug string, run kernel.ULID) error
}
