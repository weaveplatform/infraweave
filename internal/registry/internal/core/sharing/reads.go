package sharing

import (
	"context"
	"errors"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// Feature is the capability a consumer reads a shared module through.
const Feature = "module-sharing"

// Reads is the registry's one read rule: whether p reads m, through the
// module's own space, a share or its publication. A principal of m's
// account reads it with SPACE_READ on its space or on a space it is
// shared to, each of which a reader of a space inheriting from it holds;
// a principal of another account of its organization reads it through a
// share to that account. Every caller, one with no credential included,
// reads a published module; every other caller reads nothing of another
// account. No other query of the registry drops its account filter.
//
// ref: decision 0014 § "Authentication and authorization", § "Sharing"; decision 0007 § "Tenancy"
func (s *Service) Reads(ctx context.Context, p kernel.Principal, m port.Module) (bool, error) {
	if m.Public {
		return true, nil
	}
	if p.AccountID.IsZero() {
		return false, nil
	}
	if p.AccountID == m.Account {
		read, err := s.authz.Authorize(ctx, p, accessapi.ActionSpaceRead, m.Space)
		if err != nil || read {
			return read, err //nolint:wrapcheck // the snapshot's read names itself
		}
	}
	shares, err := s.store.ModuleShares(ctx, m.Account, m.ID)
	if err != nil {
		return false, err //nolint:wrapcheck // the store names the read
	}
	for _, sh := range shares {
		ok, err := s.admits(ctx, p, sh)
		if err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

// admits reports whether sh lets p consume its module: p is a principal
// of the share's target account, or reads its target space of the
// module's own account, and p's organization has Feature. Every principal
// of a target account consumes.
//
// ref: capture C355
func (s *Service) admits(ctx context.Context, p kernel.Principal, sh port.ModuleShare) (bool, error) {
	switch {
	case !sh.TargetAccount.IsZero() && sh.TargetAccount == p.AccountID:
	case !sh.TargetSpace.IsZero() && p.AccountID == sh.Account:
		read, err := s.authz.Authorize(ctx, p, accessapi.ActionSpaceRead, sh.TargetSpace)
		if err != nil || !read {
			return false, err //nolint:wrapcheck // the snapshot's read names itself
		}
	default:
		return false, nil
	}
	return s.entitled(ctx, p)
}

// entitled reports whether p's organization has Feature; every caller
// does while no features are bound.
func (s *Service) entitled(ctx context.Context, p kernel.Principal) (bool, error) {
	if s.features == nil {
		return true, nil
	}
	err := s.features.AllowAccount(ctx, p.OrganizationID, p.AccountID, Feature)
	if _, refused := errors.AsType[*featuresapi.Refusal](err); refused {
		return false, nil
	}
	return err == nil, err //nolint:wrapcheck // the features domain names the read
}

// SharedWith lists the shares p consumes a module through, each with its
// module, by share ID: the shares the read rule admits p through.
func (s *Service) SharedWith(ctx context.Context, p kernel.Principal) ([]port.SharedModule, error) {
	all, err := s.store.SharedWith(ctx, p.AccountID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make([]port.SharedModule, 0, len(all))
	for _, sm := range all {
		ok, err := s.admits(ctx, p, sm.Share)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, sm)
		}
	}
	return out, nil
}
