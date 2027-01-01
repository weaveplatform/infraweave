package scim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
)

// The organization trail's actions on provisioned users and groups, and
// the resource types they affect.
const (
	ActionUserCreate  = audit.SCIMUserCreate
	ActionUserUpdate  = audit.SCIMUserUpdate
	ActionUserDelete  = audit.SCIMUserDelete
	ActionGroupCreate = audit.SCIMGroupCreate
	ActionGroupUpdate = audit.SCIMGroupUpdate
	ActionGroupDelete = audit.SCIMGroupDelete
	ResourceUser      = "SCIM_USER"
	ResourceGroup     = "SCIM_GROUP"
)

// retries is how often a PATCH or PUT that lost a race with another write
// of its resource is tried again, reading the resource afresh each time.
const retries = 5

var (
	// ErrUnauthenticated refuses a caller that is not a live SCIM client.
	ErrUnauthenticated = errors.New("not a SCIM client")
	// ErrForbidden refuses a client whose organization's tier no longer
	// includes Feature.
	ErrForbidden = errors.New("SCIM not in the organization's tier")
)

// Scope is what a request provisions into: its client and the client's
// provider.
type Scope struct {
	Client   Client
	Provider sso.Provider
}

// Store keeps provisioned users and groups, each scoped to sc's provider,
// so another provider's resource is port.ErrNotFound. Each write records e,
// its organization trail entry, in its own transaction. A write given a
// version changes nothing and answers ErrConflict when the resource's
// version is another; every write raises it.
type Store interface {
	SCIMClientByID(ctx context.Context, id kernel.ULID) (Client, error)
	Provider(ctx context.Context, org kernel.OrganizationID, id kernel.ULID) (sso.Provider, error)
	// CreateUser provisions u: the member holding the identity at the
	// provider with u.Subject, when one does and no user of the provider
	// is it, else a new pending member, which its first sign-in makes
	// active; u.Active false deactivates it. A userName or subject
	// another user of the provider holds is ErrUniqueness. It returns the
	// user and the sessions a deactivation revoked.
	CreateSCIMUser(ctx context.Context, sc Scope, u User, e kernel.OrganizationAuditEntry) (User, []kernel.ULID, error)
	SCIMUser(ctx context.Context, sc Scope, id kernel.ULID) (User, error)
	// Users are up to limit of the users f matches, nil for every user,
	// in id order from offset, and how many match.
	SCIMUsers(ctx context.Context, sc Scope, f *Filter, offset, limit int) ([]User, int, error)
	// UpdateUser writes u, moving its identity to u.Subject and the
	// member's name and e-mail; an Active change deactivates the member,
	// as an organization admin's deactivation does, or restores it. It
	// returns the user and the sessions a deactivation revoked.
	UpdateSCIMUser(ctx context.Context, sc Scope, u User, version int64, e kernel.OrganizationAuditEntry) (User, []kernel.ULID, error)
	// DeleteUser deactivates the user's member, removes it from the
	// provider's groups and deletes the user, and returns the sessions the
	// deactivation revoked.
	DeleteSCIMUser(ctx context.Context, sc Scope, id kernel.ULID, e kernel.OrganizationAuditEntry) ([]kernel.ULID, error)
	// CreateGroup inserts g with its members, each a user of the provider
	// by id, else ErrInvalidValue; a displayName another group of the
	// provider holds is ErrUniqueness.
	CreateSCIMGroup(ctx context.Context, sc Scope, g Group, e kernel.OrganizationAuditEntry) (Group, error)
	SCIMGroup(ctx context.Context, sc Scope, id kernel.ULID) (Group, error)
	// Groups are as Users are.
	SCIMGroups(ctx context.Context, sc Scope, f *Filter, offset, limit int) ([]Group, int, error)
	// UpdateGroup writes g and replaces its members, as CreateGroup.
	UpdateSCIMGroup(ctx context.Context, sc Scope, g Group, version int64, e kernel.OrganizationAuditEntry) (Group, error)
	DeleteSCIMGroup(ctx context.Context, sc Scope, id kernel.ULID, e kernel.OrganizationAuditEntry) error
}

// Deps are what the provisioner needs.
type Deps struct {
	Store Store
	// Features checks Feature at each request; nil checks none.
	Features featuresapi.Options
	// Drop drops a revoked session from this replica's cache at once.
	Drop func(kernel.ULID)
	Now  func() time.Time
}

// Provisioner provisions an organization's members and groups for its
// identity provider's SCIM client.
//
// ref: decision 0006 § "Human login"
type Provisioner struct{ d Deps }

// NewProvisioner returns the provisioner on d.
func NewProvisioner(d Deps) *Provisioner { return &Provisioner{d: d} }

// Scope is what the SCIM client p provisions into. A principal that is
// not a SCIM client, or whose client is gone, is ErrUnauthenticated; an
// organization whose tier no longer includes Feature is ErrForbidden.
func (s *Provisioner) Scope(ctx context.Context, p kernel.Principal) (Scope, error) {
	if p.Kind != kernel.PrincipalSCIM {
		return Scope{}, ErrUnauthenticated
	}
	c, err := s.d.Store.SCIMClientByID(ctx, p.ActorID)
	switch {
	case errors.Is(err, port.ErrNotFound) || err == nil && c.OrganizationID != p.OrganizationID:
		return Scope{}, ErrUnauthenticated
	case err != nil:
		return Scope{}, err //nolint:wrapcheck // the store names the read
	}
	if s.d.Features != nil {
		if err := s.d.Features.AllowAccount(ctx, c.OrganizationID, kernel.AccountID{}, Feature); err != nil {
			if _, refused := errors.AsType[*featuresapi.Refusal](err); refused {
				return Scope{}, fmt.Errorf("%w: %w", ErrForbidden, err)
			}
			return Scope{}, err //nolint:wrapcheck // the features domain names the read
		}
	}
	prov, err := s.d.Store.Provider(ctx, c.OrganizationID, c.ProviderID)
	if err != nil {
		return Scope{}, err //nolint:wrapcheck // the store names the read
	}
	return Scope{Client: c, Provider: prov}, nil
}

// subject sets u's subject from the provider's SCIM subject attribute; a
// provider whose subject is the externalId needs one.
func subject(sc Scope, u User) (User, error) {
	u.Subject = u.UserName
	if sc.Provider.Settings.SubjectAttribute() == sso.SCIMExternalID {
		if u.ExternalID == "" {
			return User{}, fmt.Errorf("%w: externalId is required, as it is the identity provider's subject", ErrInvalidValue)
		}
		u.Subject = u.ExternalID
	}
	return u, nil
}

// CreateUser provisions a user from a POST body's attributes.
func (s *Provisioner) CreateUser(ctx context.Context, sc Scope, attrs map[string]any) (User, error) {
	u, err := UserFromAttributes(attrs)
	if err != nil {
		return User{}, err
	}
	if u, err = subject(sc, u); err != nil {
		return User{}, err
	}
	u.ID = kernel.NewULID()
	out, ids, err := s.d.Store.CreateSCIMUser(ctx, sc, u, s.entry(sc, ActionUserCreate, "CREATE", ResourceUser, u.ID, u.UserName))
	s.drop(ids)
	return out, err //nolint:wrapcheck // the store names the write
}

// User reads the user id names.
func (s *Provisioner) User(ctx context.Context, sc Scope, id string) (User, error) {
	u, err := parseID(id, "user")
	if err != nil {
		return User{}, err
	}
	return s.d.Store.SCIMUser(ctx, sc, u) //nolint:wrapcheck // the store names the read
}

// Users are the users f matches, nil for every user, from the 1-based
// start, at most count of them, and how many match.
func (s *Provisioner) Users(ctx context.Context, sc Scope, f *Filter, start, count int) ([]User, int, error) {
	//nolint:wrapcheck // the store names the read
	return s.d.Store.SCIMUsers(ctx, sc, f, max(start, 1)-1, max(count, 0))
}

// ReplaceUser replaces the user id names with a PUT body's attributes.
func (s *Provisioner) ReplaceUser(ctx context.Context, sc Scope, id string, attrs map[string]any) (User, error) {
	next, err := UserFromAttributes(attrs)
	if err != nil {
		return User{}, err
	}
	return s.updateUser(ctx, sc, id, func(User) (User, error) { return next, nil })
}

// PatchUser applies ops to the user id names.
func (s *Provisioner) PatchUser(ctx context.Context, sc Scope, id string, ops []Operation) (User, error) {
	return s.updateUser(ctx, sc, id, func(u User) (User, error) { return u.Patch(ops) })
}

// updateUser writes change of the user id names, reading it afresh and
// trying again when another write changed it meanwhile.
func (s *Provisioner) updateUser(ctx context.Context, sc Scope, id string, change func(User) (User, error)) (User, error) {
	uid, err := parseID(id, "user")
	if err != nil {
		return User{}, err
	}
	for range retries {
		cur, err := s.d.Store.SCIMUser(ctx, sc, uid)
		if err != nil {
			return User{}, err //nolint:wrapcheck // the store names the read
		}
		next, err := change(cur)
		if err != nil {
			return User{}, err
		}
		if next, err = subject(sc, next); err != nil {
			return User{}, err
		}
		next.ID, next.MemberID, next.ProvisionedAt = cur.ID, cur.MemberID, cur.ProvisionedAt
		out, ids, err := s.d.Store.UpdateSCIMUser(ctx, sc, next, cur.Version,
			s.entry(sc, ActionUserUpdate, "UPDATE", ResourceUser, cur.ID, next.UserName))
		s.drop(ids)
		if !errors.Is(err, ErrConflict) {
			return out, err //nolint:wrapcheck // the store names the write
		}
	}
	return User{}, fmt.Errorf("%w: user %s", ErrConflict, id)
}

// DeleteUser deactivates the user's member and deletes the user.
func (s *Provisioner) DeleteUser(ctx context.Context, sc Scope, id string) error {
	uid, err := parseID(id, "user")
	if err != nil {
		return err
	}
	ids, err := s.d.Store.DeleteSCIMUser(ctx, sc, uid, s.entry(sc, ActionUserDelete, "DELETE", ResourceUser, uid, ""))
	s.drop(ids)
	return err //nolint:wrapcheck // the store names the write
}

// CreateGroup provisions a group from a POST body's attributes.
func (s *Provisioner) CreateGroup(ctx context.Context, sc Scope, attrs map[string]any) (Group, error) {
	g, err := GroupFromAttributes(attrs)
	if err != nil {
		return Group{}, err
	}
	g.ID = kernel.NewULID()
	//nolint:wrapcheck // the store names the write
	return s.d.Store.CreateSCIMGroup(ctx, sc, g, s.entry(sc, ActionGroupCreate, "CREATE", ResourceGroup, g.ID, g.DisplayName))
}

// Group reads the group id names.
func (s *Provisioner) Group(ctx context.Context, sc Scope, id string) (Group, error) {
	g, err := parseID(id, "group")
	if err != nil {
		return Group{}, err
	}
	return s.d.Store.SCIMGroup(ctx, sc, g) //nolint:wrapcheck // the store names the read
}

// Groups are as Users are.
func (s *Provisioner) Groups(ctx context.Context, sc Scope, f *Filter, start, count int) ([]Group, int, error) {
	//nolint:wrapcheck // the store names the read
	return s.d.Store.SCIMGroups(ctx, sc, f, max(start, 1)-1, max(count, 0))
}

// ReplaceGroup replaces the group id names with a PUT body's attributes.
func (s *Provisioner) ReplaceGroup(ctx context.Context, sc Scope, id string, attrs map[string]any) (Group, error) {
	next, err := GroupFromAttributes(attrs)
	if err != nil {
		return Group{}, err
	}
	return s.updateGroup(ctx, sc, id, func(Group) (Group, error) { return next, nil })
}

// PatchGroup applies ops to the group id names.
func (s *Provisioner) PatchGroup(ctx context.Context, sc Scope, id string, ops []Operation) (Group, error) {
	return s.updateGroup(ctx, sc, id, func(g Group) (Group, error) { return g.Patch(ops) })
}

func (s *Provisioner) updateGroup(ctx context.Context, sc Scope, id string, change func(Group) (Group, error)) (Group, error) {
	gid, err := parseID(id, "group")
	if err != nil {
		return Group{}, err
	}
	for range retries {
		cur, err := s.d.Store.SCIMGroup(ctx, sc, gid)
		if err != nil {
			return Group{}, err //nolint:wrapcheck // the store names the read
		}
		next, err := change(cur)
		if err != nil {
			return Group{}, err
		}
		next.ID, next.CreatedAt = cur.ID, cur.CreatedAt
		out, err := s.d.Store.UpdateSCIMGroup(ctx, sc, next, cur.Version,
			s.entry(sc, ActionGroupUpdate, "UPDATE", ResourceGroup, cur.ID, next.DisplayName))
		if !errors.Is(err, ErrConflict) {
			return out, err //nolint:wrapcheck // the store names the write
		}
	}
	return Group{}, fmt.Errorf("%w: group %s", ErrConflict, id)
}

// DeleteGroup deletes the group id names.
func (s *Provisioner) DeleteGroup(ctx context.Context, sc Scope, id string) error {
	gid, err := parseID(id, "group")
	if err != nil {
		return err
	}
	//nolint:wrapcheck // the store names the write
	return s.d.Store.DeleteSCIMGroup(ctx, sc, gid, s.entry(sc, ActionGroupDelete, "DELETE", ResourceGroup, gid, ""))
}

func (s *Provisioner) drop(ids []kernel.ULID) {
	for _, id := range ids {
		s.d.Drop(id)
	}
}

// parseID parses a resource's id; one that cannot be an id names no
// resource.
func parseID(id, what string) (kernel.ULID, error) {
	u, err := kernel.ParseULID(id)
	if err != nil {
		return kernel.ULID{}, fmt.Errorf("%w: %s %q", port.ErrNotFound, what, id)
	}
	return u, nil
}

// entry is the trail entry of the client's change to the resource id of
// type typ, whose name, when there is one, is its body.
func (s *Provisioner) entry(sc Scope, action, eventType, typ string, id kernel.ULID, name string) kernel.OrganizationAuditEntry {
	var b json.RawMessage
	if name != "" {
		b, _ = json.Marshal(map[string]string{"name": name}) //nolint:errchkjson // a string map
	}
	return kernel.OrganizationAuditEntry{
		OrganizationID:   sc.Client.OrganizationID,
		ActorKind:        kernel.PrincipalSCIM,
		ActorID:          sc.Client.ID.String(),
		Action:           action,
		EventType:        eventType,
		AffectedResource: kernel.AuditResource{Type: typ, ID: id.String()},
		Body:             b,
		CreatedAt:        s.d.Now(),
	}
}
