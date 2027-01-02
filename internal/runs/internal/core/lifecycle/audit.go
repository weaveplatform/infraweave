package lifecycle

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Audit records, in the context's transaction, that p did action on r, a
// run of owner, which is a stack or, for a module's run, the module as one.
//
// ref: decision 0015 § "Audit trail"
func Audit(ctx context.Context, p kernel.Principal, action string, r Run, owner stacksapi.Stack) error {
	kind := "STACK"
	if r.Module != nil {
		kind = "MODULE"
	}
	//nolint:wrapcheck // the trail names the write
	return audit.Change(ctx, p, action, audit.Resource("", r.ID, r.ID.String(), r.Title), audit.Resource(kind, owner.ID, owner.Slug, owner.Name))
}
