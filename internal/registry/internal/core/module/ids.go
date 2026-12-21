package module

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// IDHeldByStack is an ID a stack of the account holds as its slug, which
// a module never takes.
type IDHeldByStack struct{ Slug string }

func (e *IDHeldByStack) Error() string {
	return fmt.Sprintf("registry: a stack holds the ID %q", e.Slug)
}

// reserve takes the transaction's lock on m's ID, which a stack's create
// takes too, and refuses it as an *IDHeldByStack when a stack holds it.
// Without the stacks domain's fence, no stack does.
func (s *Service) reserve(ctx context.Context, m port.Module) error {
	if s.stackIDs == nil {
		return nil
	}
	taken, err := s.stackIDs.Reserve(ctx, m.Account, m.Slug)
	if err != nil {
		return err //nolint:wrapcheck // the stacks domain names the lock
	}
	if taken {
		return &IDHeldByStack{Slug: m.Slug}
	}
	return nil
}

// Held reports whether a module of acct holds the ID slug, which a
// stack's create asks.
func (s *Service) Held(ctx context.Context, acct kernel.AccountID, slug string) (bool, error) {
	_, err := s.store.BySlug(ctx, acct, slug, port.NoLock)
	if errors.Is(err, port.ErrNotFound) {
		return false, nil
	}
	return err == nil, err //nolint:wrapcheck // the store names the read
}
