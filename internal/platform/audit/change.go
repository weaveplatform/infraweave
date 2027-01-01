package audit

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// effect is what an action does: the resource type it acts on and the event
// type of its entry.
type effect struct{ resource, event string }

// Resource is a resource as an entry names it, with the ID and name the API
// gives it, either left out when empty. Change fills in an empty typ with what its action acts on.
func Resource(typ string, id kernel.ULID, slug, name string) kernel.AuditResource {
	return Described(typ, id, map[string]string{"id": slug, "name": name})
}

// Described is Resource with the fields the API's metadata of typ has, such
// as a role binding's role.
func Described(typ string, id kernel.ULID, known map[string]string) kernel.AuditResource {
	r := kernel.AuditResource{Type: typ, ID: id.String()}
	maps.DeleteFunc(known, func(_, v string) bool { return v == "" })
	if len(known) > 0 {
		// A map of strings always marshals.
		r.Metadata, _ = json.Marshal(known)
	}
	return r
}

// Change records, in the transaction on ctx, that p did action, one of the
// API's operations, to on, through the first of through when there is one.
// The entry's body and address are those of the request on ctx.
func Change(ctx context.Context, p kernel.Principal, action string, on kernel.AuditResource, through ...kernel.AuditResource) error {
	_, err := Enter(ctx, p, action, on, through...)
	return err
}

// Enter is Change that answers the entry it recorded.
func Enter(ctx context.Context, p kernel.Principal, action string, on kernel.AuditResource, through ...kernel.AuditResource) (kernel.AuditEntry, error) {
	e, err := entry(p, action, on, through)
	if err != nil {
		return e, err
	}
	return Record(ctx, e)
}

// Draft is the entry Enter would record, with an ID of its own, for a
// receiver that is shown it before the change is made. Nothing is recorded.
func Draft(ctx context.Context, p kernel.Principal, action string, on kernel.AuditResource) (kernel.AuditEntry, error) {
	e, err := entry(p, action, on, nil)
	if err != nil {
		return e, err
	}
	if err := validate(e); err != nil {
		return kernel.AuditEntry{}, err
	}
	return ready(ctx, e)
}

func entry(p kernel.Principal, action string, on kernel.AuditResource, through []kernel.AuditResource) (kernel.AuditEntry, error) {
	is, ok := effects[action]
	if !ok {
		return kernel.AuditEntry{}, fmt.Errorf("%w: no operation does %q", ErrEntry, action)
	}
	on.Type = cmp.Or(on.Type, is.resource)
	e := kernel.AuditEntry{
		AccountID: p.AccountID.ULID, Actor: ActorOf(p), Action: action, EventType: is.event,
		AffectedResource: on, IdentityULID: p.MemberID.ULID,
	}
	if len(through) > 0 {
		e.RelatedResource = &through[0]
	}
	return e, nil
}
