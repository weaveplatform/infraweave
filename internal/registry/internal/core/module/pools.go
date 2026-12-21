package module

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// invalidDetail is the detail of a refused module input.
const invalidDetail = "The module input is invalid."

// bindPool binds m to the worker pool ref names, or to none when ref is
// nil, holding the pool for the transaction when m's space reaches it. A
// pool out of reach is refused at at.
func (s *Service) bindPool(ctx context.Context, m *port.Module, ref *string, at string) error {
	if ref == nil {
		m.WorkerPool = nil
		return nil
	}
	refused := &kernel.Invalid{Detail: invalidDetail, Errors: []kernel.FieldError{{
		Pointer: at, Reason: kernel.ReasonNotFound,
		Message: fmt.Sprintf("No worker pool %q that the module's space reaches.", *ref),
	}}}
	id, err := kernel.ParseULID(*ref)
	if err != nil || s.pools == nil {
		return refused
	}
	if err := s.pools.Hold(ctx, m.Account, m.Space, id); errors.Is(err, workersapi.ErrNoPool) {
		return s.unreachable(ctx, m.Account, id, at, refused)
	} else if err != nil {
		return err //nolint:wrapcheck // the workers domain names the read
	}
	m.WorkerPool = &id
	return nil
}

// noAccess is Spacelift's refusal of a worker pool that the stack's or
// module's space does not reach.
const noAccess = "stack/module space has no access to the space that the worker pool belongs to"

// unreachable refuses a pool the module's space does not reach: in
// Spacelift's words when acct holds the pool, as missing otherwise.
func (s *Service) unreachable(ctx context.Context, acct kernel.AccountID, id kernel.ULID, at string, missing error) error {
	if s.metadata == nil {
		return missing
	}
	if _, err := s.metadata.PoolMetadata(ctx, acct, id); errors.Is(err, workersapi.ErrNoPool) {
		return missing
	} else if err != nil {
		return err //nolint:wrapcheck // the workers domain names the read
	}
	return &kernel.Invalid{Detail: noAccess, Errors: []kernel.FieldError{{
		Pointer: at, Reason: kernel.ReasonRule, Message: noAccess,
	}}}
}

// PoolInUse lists acct's modules that name the pool id, as the uses a
// pool's delete and move weigh, so a pool a module names is kept.
func (s *Service) PoolInUse(ctx context.Context, acct kernel.AccountID, id kernel.ULID) ([]workersapi.PoolUse, error) {
	all, err := s.store.ByPool(ctx, acct, id)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make([]workersapi.PoolUse, len(all))
	for i, m := range all {
		out[i] = workersapi.PoolUse{Stack: m.Slug, Space: m.Space}
	}
	return out, nil
}
