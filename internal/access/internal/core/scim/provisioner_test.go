package scim_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/scim"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// store keeps the provisioned users and groups in memory. Its next
// conflicts make that many updates refuse with scim.ErrConflict first.
type store struct {
	client    scim.Client
	provider  sso.Provider
	users     map[kernel.ULID]scim.User
	groups    map[kernel.ULID]scim.Group
	conflicts int
	fail      error
	revoked   []kernel.ULID
	trail     []kernel.OrganizationAuditEntry
}

func newStore(subject sso.SCIMSubject) *store {
	p := provider(sso.SAML, true, true)
	p.Settings.SCIMSubject = subject
	return &store{
		client:   scim.Client{OrganizationID: org, ID: kernel.NewULID(), ProviderID: p.ID},
		provider: p,
		users:    map[kernel.ULID]scim.User{},
		groups:   map[kernel.ULID]scim.Group{},
	}
}

func (s *store) SCIMClientByID(_ context.Context, id kernel.ULID) (scim.Client, error) {
	if s.fail != nil {
		return scim.Client{}, s.fail
	}
	if id != s.client.ID {
		return scim.Client{}, port.ErrNotFound
	}
	return s.client, nil
}

func (s *store) Provider(context.Context, kernel.OrganizationID, kernel.ULID) (sso.Provider, error) {
	return s.provider, nil
}

func (s *store) CreateSCIMUser(_ context.Context, _ scim.Scope, u scim.User, e kernel.OrganizationAuditEntry) (scim.User, []kernel.ULID, error) {
	u.MemberID, u.Version = kernel.NewMemberID(), 1
	s.users[u.ID] = u
	s.trail = append(s.trail, e)
	return u, s.revoked, nil
}

func (s *store) SCIMUser(_ context.Context, _ scim.Scope, id kernel.ULID) (scim.User, error) {
	u, ok := s.users[id]
	if !ok {
		return scim.User{}, port.ErrNotFound
	}
	return u, nil
}

func (s *store) SCIMUsers(_ context.Context, _ scim.Scope, _ *scim.Filter, offset, limit int) ([]scim.User, int, error) {
	out := make([]scim.User, 0, len(s.users))
	for _, u := range s.users {
		out = append(out, u)
	}
	return out[min(offset, len(out)):min(offset+limit, len(out))], len(out), nil
}

func (s *store) UpdateSCIMUser(_ context.Context, _ scim.Scope, u scim.User, version int64, e kernel.OrganizationAuditEntry) (scim.User, []kernel.ULID, error) {
	if s.conflicts > 0 {
		s.conflicts--
		return scim.User{}, nil, scim.ErrConflict
	}
	if s.users[u.ID].Version != version {
		return scim.User{}, nil, scim.ErrConflict
	}
	u.Version = version + 1
	s.users[u.ID] = u
	s.trail = append(s.trail, e)
	return u, s.revoked, nil
}

func (s *store) DeleteSCIMUser(_ context.Context, _ scim.Scope, id kernel.ULID, _ kernel.OrganizationAuditEntry) ([]kernel.ULID, error) {
	if _, ok := s.users[id]; !ok {
		return nil, port.ErrNotFound
	}
	delete(s.users, id)
	return s.revoked, nil
}

func (s *store) CreateSCIMGroup(_ context.Context, _ scim.Scope, g scim.Group, _ kernel.OrganizationAuditEntry) (scim.Group, error) {
	g.Version = 1
	s.groups[g.ID] = g
	return g, nil
}

func (s *store) SCIMGroup(_ context.Context, _ scim.Scope, id kernel.ULID) (scim.Group, error) {
	g, ok := s.groups[id]
	if !ok {
		return scim.Group{}, port.ErrNotFound
	}
	return g, nil
}

func (s *store) SCIMGroups(context.Context, scim.Scope, *scim.Filter, int, int) ([]scim.Group, int, error) {
	out := make([]scim.Group, 0, len(s.groups))
	for _, g := range s.groups {
		out = append(out, g)
	}
	return out, len(out), nil
}

func (s *store) UpdateSCIMGroup(_ context.Context, _ scim.Scope, g scim.Group, version int64, _ kernel.OrganizationAuditEntry) (scim.Group, error) {
	if s.conflicts > 0 {
		s.conflicts--
		return scim.Group{}, scim.ErrConflict
	}
	g.Version = version + 1
	s.groups[g.ID] = g
	return g, nil
}

func (s *store) DeleteSCIMGroup(_ context.Context, _ scim.Scope, id kernel.ULID, _ kernel.OrganizationAuditEntry) error {
	if _, ok := s.groups[id]; !ok {
		return port.ErrNotFound
	}
	delete(s.groups, id)
	return nil
}

func provisioner(st *store, f options, dropped *[]kernel.ULID) *scim.Provisioner {
	return scim.NewProvisioner(scim.Deps{
		Store: st, Features: f, Now: time.Now,
		Drop: func(id kernel.ULID) { *dropped = append(*dropped, id) },
	})
}

func TestUnitScope(t *testing.T) {
	ctx := t.Context()
	st := newStore("")
	var dropped []kernel.ULID
	p := provisioner(st, options{}, &dropped)
	client := kernel.Principal{Kind: kernel.PrincipalSCIM, OrganizationID: org, ActorID: st.client.ID}
	sc, err := p.Scope(ctx, client)
	if err != nil || sc.Client.ID != st.client.ID || sc.Provider.ID != st.provider.ID {
		t.Errorf("Scope = %+v, %v", sc, err)
	}
	other := client
	other.OrganizationID = kernel.NewOrganizationID()
	gone := client
	gone.ActorID = kernel.NewULID()
	for name, c := range map[string]struct {
		p    *scim.Provisioner
		who  kernel.Principal
		want error
	}{
		"a member":          {p, kernel.Principal{Kind: kernel.PrincipalUser, OrganizationID: org}, scim.ErrUnauthenticated},
		"another org":       {p, other, scim.ErrUnauthenticated},
		"a deleted client":  {p, gone, scim.ErrUnauthenticated},
		"not in the tier":   {provisioner(st, options{refuse: true}, &dropped), client, scim.ErrForbidden},
		"features failing":  {provisioner(st, options{err: errStore}, &dropped), client, errStore},
		"the store failing": {provisioner(&store{fail: errStore}, options{}, &dropped), client, errStore},
	} {
		if _, err := c.p.Scope(ctx, c.who); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestUnitProvisionUsers checks the user operations: a POST's subject is
// the userName, or the externalId the provider names, a PATCH and a PUT
// retry a write another changed meanwhile, and an id that cannot be one
// names no user.
func TestUnitProvisionUsers(t *testing.T) {
	ctx := t.Context()
	st := newStore("")
	st.revoked = []kernel.ULID{kernel.NewULID()}
	var dropped []kernel.ULID
	p := provisioner(st, options{}, &dropped)
	sc := scim.Scope{Client: st.client, Provider: st.provider}
	u, err := p.CreateUser(ctx, sc, map[string]any{"userName": "kim", "externalId": "e-kim"})
	if err != nil || u.Subject != "kim" || !u.Active || len(dropped) != 1 || st.trail[0].ActorKind != kernel.PrincipalSCIM {
		t.Fatalf("CreateUser = %+v, %v", u, err)
	}
	if _, err := p.CreateUser(ctx, sc, map[string]any{"displayName": "no name"}); !errors.Is(err, scim.ErrInvalidValue) {
		t.Errorf("a user without userName = %v", err)
	}
	id := u.ID.String()
	if got, err := p.User(ctx, sc, id); err != nil || got.UserName != "kim" {
		t.Errorf("User = %+v, %v", got, err)
	}
	if _, err := p.User(ctx, sc, "nope"); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a bad id = %v", err)
	}
	if us, total, err := p.Users(ctx, sc, nil, 0, 10); err != nil || total != 1 || len(us) != 1 {
		t.Errorf("Users = %v %d, %v", us, total, err)
	}
	st.conflicts = 2
	u, err = p.PatchUser(ctx, sc, id, []scim.Operation{{Op: scim.OpReplace, Path: scim.Path{Attr: "active"}, Value: false}})
	if err != nil || u.Active || u.Version != 2 {
		t.Errorf("PatchUser after conflicts = %+v, %v", u, err)
	}
	st.conflicts = 5
	if _, err := p.PatchUser(ctx, sc, id, nil); !errors.Is(err, scim.ErrConflict) {
		t.Errorf("PatchUser always conflicting = %v", err)
	}
	st.conflicts = 0
	u, err = p.ReplaceUser(ctx, sc, id, map[string]any{"userName": "kim2"})
	if err != nil || u.Subject != "kim2" || !u.Active || u.MemberID != st.users[u.ID].MemberID {
		t.Errorf("ReplaceUser = %+v, %v", u, err)
	}
	for name, err := range map[string]error{
		"replace without userName": func() error { _, err := p.ReplaceUser(ctx, sc, id, map[string]any{}); return err }(),
		"patch removing active": func() error {
			_, err := p.PatchUser(ctx, sc, id, []scim.Operation{{Op: scim.OpRemove, Path: scim.Path{Attr: "active"}}})
			return err
		}(),
	} {
		if !errors.Is(err, scim.ErrInvalidValue) {
			t.Errorf("%s = %v", name, err)
		}
	}
	for name, err := range map[string]error{
		"patch a bad id":  func() error { _, err := p.PatchUser(ctx, sc, "nope", nil); return err }(),
		"patch no user":   func() error { _, err := p.PatchUser(ctx, sc, kernel.NewULID().String(), nil); return err }(),
		"delete a bad id": p.DeleteUser(ctx, sc, "nope"),
	} {
		if !errors.Is(err, port.ErrNotFound) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if err := p.DeleteUser(ctx, sc, id); err != nil || len(st.users) != 0 {
		t.Errorf("DeleteUser = %v", err)
	}

	ext := newStore(sso.SCIMExternalID)
	pe := provisioner(ext, options{}, &dropped)
	se := scim.Scope{Client: ext.client, Provider: ext.provider}
	if _, err := pe.CreateUser(ctx, se, map[string]any{"userName": "lee"}); !errors.Is(err, scim.ErrInvalidValue) {
		t.Errorf("an externalId provider's user without one = %v", err)
	}
	lee, err := pe.CreateUser(ctx, se, map[string]any{"userName": "lee", "externalId": "e-lee"})
	if err != nil || lee.Subject != "e-lee" {
		t.Errorf("an externalId provider's user = %+v, %v", lee, err)
	}
	if _, err := pe.PatchUser(ctx, se, lee.ID.String(), []scim.Operation{{Op: scim.OpRemove, Path: scim.Path{Attr: "externalId"}}}); !errors.Is(err, scim.ErrInvalidValue) {
		t.Errorf("removing the subject's externalId = %v", err)
	}
}

func TestUnitProvisionGroups(t *testing.T) {
	ctx := t.Context()
	st := newStore("")
	var dropped []kernel.ULID
	p := provisioner(st, options{}, &dropped)
	sc := scim.Scope{Client: st.client, Provider: st.provider}
	g, err := p.CreateGroup(ctx, sc, map[string]any{"displayName": "ops", "members": []any{map[string]any{"value": "u1"}}})
	if err != nil || len(g.Members) != 1 {
		t.Fatalf("CreateGroup = %+v, %v", g, err)
	}
	if _, err := p.CreateGroup(ctx, sc, map[string]any{}); !errors.Is(err, scim.ErrInvalidValue) {
		t.Errorf("a group without displayName = %v", err)
	}
	id := g.ID.String()
	if got, err := p.Group(ctx, sc, id); err != nil || got.DisplayName != "ops" {
		t.Errorf("Group = %+v, %v", got, err)
	}
	if gs, total, err := p.Groups(ctx, sc, nil, 1, 10); err != nil || total != 1 || len(gs) != 1 {
		t.Errorf("Groups = %v %d, %v", gs, total, err)
	}
	st.conflicts = 1
	g, err = p.PatchGroup(ctx, sc, id, []scim.Operation{{
		Op: scim.OpAdd, Path: scim.Path{Attr: "members"},
		Value: []any{map[string]any{"value": "u2"}},
	}})
	if err != nil || len(g.Members) != 2 || g.Version != 2 {
		t.Errorf("PatchGroup = %+v, %v", g, err)
	}
	st.conflicts = 5
	if _, err := p.PatchGroup(ctx, sc, id, nil); !errors.Is(err, scim.ErrConflict) {
		t.Errorf("always conflicting = %v", err)
	}
	st.conflicts = 0
	if g, err = p.ReplaceGroup(ctx, sc, id, map[string]any{"displayName": "dev"}); err != nil || g.DisplayName != "dev" || len(g.Members) != 0 {
		t.Errorf("ReplaceGroup = %+v, %v", g, err)
	}
	if _, err := p.ReplaceGroup(ctx, sc, id, map[string]any{}); !errors.Is(err, scim.ErrInvalidValue) {
		t.Errorf("replace without displayName = %v", err)
	}
	if _, err := p.PatchGroup(ctx, sc, id, []scim.Operation{{Op: scim.OpRemove, Path: scim.Path{Attr: "displayName"}}}); !errors.Is(err, scim.ErrInvalidValue) {
		t.Errorf("removing displayName = %v", err)
	}
	for name, err := range map[string]error{
		"get a bad id":    func() error { _, err := p.Group(ctx, sc, "nope"); return err }(),
		"patch a bad id":  func() error { _, err := p.PatchGroup(ctx, sc, "nope", nil); return err }(),
		"patch no group":  func() error { _, err := p.PatchGroup(ctx, sc, kernel.NewULID().String(), nil); return err }(),
		"delete a bad id": p.DeleteGroup(ctx, sc, "nope"),
	} {
		if !errors.Is(err, port.ErrNotFound) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if err := p.DeleteGroup(ctx, sc, id); err != nil || len(st.groups) != 0 {
		t.Errorf("DeleteGroup = %v", err)
	}
}
