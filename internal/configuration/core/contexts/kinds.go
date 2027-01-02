package contexts

import (
	"context"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// kinds are the actions that write or delete a config element of each
// kind, by whether it is secret, which a write-only element is.
type kinds struct{ plaintext, secret accessapi.Action }

var (
	addToStack = kinds{
		accessapi.ActionStackAddPlaintextConfig, accessapi.ActionStackAddSecretConfig,
	}
	deleteFromStack = kinds{
		accessapi.ActionStackDeletePlaintextConfig, accessapi.ActionStackDeleteSecretConfig,
	}
	addToContext = kinds{
		accessapi.ActionContextAddPlaintextConfig, accessapi.ActionContextAddSecretConfig,
	}
	deleteFromContext = kinds{
		accessapi.ActionContextDeletePlaintextConfig, accessapi.ActionContextDeleteSecretConfig,
	}
	createContext = kinds{
		accessapi.ActionContextCreatePlaintext, accessapi.ActionContextCreate,
	}
)

// permit refuses an element of one kind, secret or not, that the caller
// may not write or delete, as a *Denied.
type permit func(ctx context.Context, secret bool) error

// permit is p's permit under k in space. The action that covers both of
// k's kinds admits each.
func (s *Service) permit(p kernel.Principal, k kinds, space kernel.ULID) permit {
	return func(ctx context.Context, secret bool) error {
		if secret {
			return s.require(ctx, p, k.secret, space)
		}
		return s.require(ctx, p, k.plaintext, space)
	}
}

// replace permits writing now over old, which is zero for a new element.
// A write that changes an element's kind takes both kinds' actions, since
// it discards a value of the one and stores a value of the other.
func (m permit) replace(ctx context.Context, old, now Element) error {
	if err := m(ctx, now.WriteOnly); err != nil {
		return err
	}
	if old.ID.IsZero() || old.WriteOnly == now.WriteOnly {
		return nil
	}
	return m(ctx, old.WriteOnly)
}
