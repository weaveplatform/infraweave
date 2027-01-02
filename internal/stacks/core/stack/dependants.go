package stack

import (
	"context"
	"fmt"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Dependants reads the stacks that depend on a stack, in the transaction
// its context carries.
type Dependants interface {
	// Dependants lists acct's stacks that depend on stack id, by slug.
	Dependants(ctx context.Context, acct kernel.AccountID, id kernel.ULID) ([]stacksapi.Stack, error)
}

// HasDependants is a delete of a stack other stacks depend on, which
// names them.
type HasDependants struct {
	Slug       string
	Dependants []stacksapi.Stack
}

func (e *HasDependants) Error() string {
	return fmt.Sprintf("stacks: stack %s has dependants", e.Slug)
}

// Detail names e's dependants for the problem that answers it.
func (e *HasDependants) Detail() string {
	names := make([]string, 0, len(e.Dependants))
	for _, d := range e.Dependants {
		names = append(names, d.Slug)
	}
	return fmt.Sprintf("Stacks depend on %s: %s; delete their dependencies first.",
		e.Slug, strings.Join(names, ", "))
}

// refuseDependants refuses deleting st while a stack depends on it. The
// caller holds st's row FOR UPDATE, so a dependency created concurrently
// either committed before this read or waits on the row and then fails
// its key check.
//
// ref: report 18 § "4.9 Stack deletion"
func (s *Service) refuseDependants(ctx context.Context, st Stack) error {
	if s.dependants == nil {
		return nil
	}
	ds, err := s.dependants.Dependants(ctx, st.Account, st.ID)
	switch {
	case err != nil:
		return err //nolint:wrapcheck // the store names the read
	case len(ds) > 0:
		return &HasDependants{Slug: st.Slug, Dependants: ds}
	}
	return nil
}
