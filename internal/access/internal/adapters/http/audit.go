package http

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/apikey"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/binding"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/role"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/space"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
)

// recorded runs write and records, in the same transaction, that p did
// action to each resource of names in what write answers.
func recorded[T any](ctx context.Context, s Server, p kernel.Principal, action string, of func(T) []kernel.AuditResource, write func(context.Context) (T, error)) (T, error) {
	var out T
	err := s.atomic(ctx, func(ctx context.Context) error {
		var err error
		if out, err = write(ctx); err != nil {
			return err
		}
		for _, r := range of(out) {
			if err := audit.Change(ctx, p, action, r); err != nil {
				return err //nolint:wrapcheck // the trail names the write
			}
		}
		return nil
	})
	return out, err
}

// accountOf names p's account, which a change of its settings affects.
func accountOf[T any](p kernel.Principal) func(T) []kernel.AuditResource {
	return func(T) []kernel.AuditResource {
		return []kernel.AuditResource{audit.Resource("", p.AccountID.ULID, "", "")}
	}
}

func auditKey(k apikey.Key) []kernel.AuditResource {
	return []kernel.AuditResource{audit.Resource("", k.ID, "", k.Name)}
}

func auditRole(r role.Role) []kernel.AuditResource {
	return []kernel.AuditResource{audit.Resource("", r.ID, r.Slug, r.Name)}
}

func auditSpace(sp space.Space) []kernel.AuditResource {
	return []kernel.AuditResource{audit.Resource("", sp.ID, sp.Slug, sp.Name)}
}

func auditSessions(ss []session.Session) []kernel.AuditResource {
	out := make([]kernel.AuditResource, len(ss))
	for i, s := range ss {
		out[i] = audit.Resource("", s.ID, "", "")
	}
	return out
}

func auditBindings(ls []binding.Listed) []kernel.AuditResource {
	out := make([]kernel.AuditResource, len(ls))
	for i, l := range ls {
		about := map[string]string{"id": l.ID.String(), "roleULID": l.RoleID.String()}
		switch l.ActorKind {
		case binding.ActorUser:
			about["spaceID"], about["username"] = l.Space, l.ActorName
		case binding.ActorGroup:
			about["spaceID"], about["userGroupID"], about["userGroupName"] = l.Space, l.ActorID.String(), l.ActorName
		default:
			about["spaceULID"], about["apiKeyULID"] = l.SpaceID.String(), l.ActorID.String()
		}
		out[i] = audit.Described("", l.ID, about)
	}
	return out
}

func auditBinding(l binding.Listed) []kernel.AuditResource { return auditBindings([]binding.Listed{l}) }
