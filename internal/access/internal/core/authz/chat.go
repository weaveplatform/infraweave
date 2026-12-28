package authz

import (
	"context"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/binding"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Scheme is the account's source of authorization.
func (s *Snapshot) Scheme() accessapi.AuthorizationScheme {
	if s.scheme == "" {
		return accessapi.ManagedUsers
	}
	return s.scheme
}

// ChannelBindings are the bindings of a chat channel's grant.
func (s *Snapshot) ChannelBindings(grant kernel.ULID) []binding.Binding {
	return s.bindings[actor{binding.ActorChatChannel, grant}]
}

// Covers reports whether one of bs gives action in space, which is the
// binding's own or below it. A person's binding also lets them read the
// spaces above an inheriting one; everybody in a channel gets no more than
// the spaces the grant names.
func (s *Snapshot) Covers(bs []binding.Binding, action accessapi.Action, space kernel.ULID) bool {
	for _, b := range bs {
		if b.SpaceID != space && !s.ancestor(b.SpaceID, space) {
			continue
		}
		if s.holds(space) && s.roles[b.RoleID].actions[action] {
			return true
		}
	}
	return false
}

// Current is acct's snapshot at the version the store has now.
func (s *Service) Current(ctx context.Context, acct kernel.AccountID) (*Snapshot, error) {
	snap, err := s.Snapshot(ctx, acct)
	if err != nil {
		return nil, err
	}
	snap, _, err = s.recheck(ctx, acct, snap)
	return snap, err
}
