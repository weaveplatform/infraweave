package app

import (
	"context"
	"errors"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// AttachmentTarget is the kind of entity an operation acts on whose
// {stackId} names a stack or a module: an attachment's target, which a
// stack and a module share the IDs of, so at most one of them answers.
const AttachmentTarget = "attachment_target"

// attachmentTargets is the lookup of an attachment target's space: the
// stack's when stacks finds one, else the module's.
func attachmentTargets(stacks, modules accessapi.SpaceOf) accessapi.SpaceOf {
	return func(ctx context.Context, acct kernel.AccountID, id string) (kernel.ULID, error) {
		space, err := stacks(ctx, acct, id)
		if errors.Is(err, accessapi.ErrNoSubject) {
			return modules(ctx, acct, id)
		}
		return space, err
	}
}
