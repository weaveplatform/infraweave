package pg_test

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/apikey"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/group"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/member"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/scim"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// scimClient creates a SCIM client of p and answers its scope.
func scimClient(t *testing.T, x seeded, s *pg.Store, p sso.Provider) scim.Scope {
	t.Helper()
	c := scim.Client{
		OrganizationID: x.org, ID: kernel.NewULID(), ProviderID: p.ID,
		SecretHash: hash("secret"), CreatedAt: time.Now().UTC().Truncate(time.Microsecond),
	}
	if err := s.CreateSCIMClient(t.Context(), c, byAdmin(x, scim.ActionClientCreate)); err != nil {
		t.Fatal(err)
	}
	return scim.Scope{Client: c, Provider: p}
}

// scimSession is a live session of the SCIM client of sc.
func scimSession(sc scim.Scope) session.Session {
	return session.Session{
		ID: kernel.NewULID(), OrganizationID: sc.Client.OrganizationID, Channel: session.ChannelUnknown,
		ActorKind: kernel.PrincipalSCIM, ActorID: sc.Client.ID, Login: sc.Client.ID.String(), Name: "SCIM",
		ExpiresAt: time.Now().Add(time.Hour),
	}
}

func scimUser(name string, active bool) scim.User {
	return scim.User{
		ID: kernel.NewULID(), Subject: name, UserName: name, ExternalID: "ext-" + name,
		Name:  scim.Name{Given: "Given", Family: name, Formatted: "Given " + name},
		Email: name + "@example.com", Active: active,
	}
}

// TestAccSCIMClients checks a provider's one SCIM client: created once,
// read by provider and by ID, and replaced or deleted with its sessions
// revoked on every replica.
//
// ref: decision 0006 § "Human login"
func TestAccSCIMClients(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "pied-piper")
	s := x.s.WithSealer(keyring(t, db))
	p := signInProvider(t, x, s)
	sc := scimClient(t, x, s, p)
	if err := s.CreateSCIMClient(ctx, sc.Client, byAdmin(x, scim.ActionClientCreate)); !errors.Is(err, scim.ErrExists) {
		t.Errorf("a second client = %v", err)
	}
	if c, err := s.SCIMClient(ctx, x.org, p.ID); err != nil || c.ID != sc.Client.ID || len(c.SecretHash) != 32 {
		t.Errorf("SCIMClient = %+v, %v", c, err)
	}
	if c, err := s.SCIMClientByID(ctx, sc.Client.ID); err != nil || c.ProviderID != p.ID {
		t.Errorf("SCIMClientByID = %+v, %v", c, err)
	}
	if _, err := s.SCIMClientByID(ctx, kernel.NewULID()); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("an unknown client = %v", err)
	}
	old := scimSession(sc)
	if err := s.CreateSession(ctx, old); err != nil {
		t.Fatal(err)
	}
	l := listen(t, db)
	next := sc.Client
	next.ID, next.SecretHash = kernel.NewULID(), hash("other")
	ids, err := s.ReplaceSCIMClient(ctx, next, byAdmin(x, scim.ActionClientReset))
	if err != nil || !slices.Equal(ids, []kernel.ULID{old.ID}) {
		t.Fatalf("reset = %v, %v", ids, err)
	}
	if got := messages(t, l); !slices.Contains(got, session.Key(old.ID)) {
		t.Errorf("messages = %v", got)
	}
	if _, err := s.SCIMClientByID(ctx, sc.Client.ID); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("the old client after a reset = %v", err)
	}
	sc.Client = next
	fresh := scimSession(sc)
	if err := s.CreateSession(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	if ids, err := s.DeleteSCIMClient(ctx, x.org, p.ID, byAdmin(x, scim.ActionClientDelete)); err != nil ||
		!slices.Equal(ids, []kernel.ULID{fresh.ID}) {
		t.Errorf("delete = %v, %v", ids, err)
	}
	if _, err := s.DeleteSCIMClient(ctx, x.org, p.ID, byAdmin(x, scim.ActionClientDelete)); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a second delete = %v", err)
	}
	if _, err := s.ReplaceSCIMClient(ctx, next, byAdmin(x, scim.ActionClientReset)); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a reset of no client = %v", err)
	}
	if n := trail(t, x, scim.ActionClientReset); n != 1 {
		t.Errorf("reset trail entries = %d", n)
	}
}

// TestAccSCIMUsers checks provisioning: a new user is a pending member
// with its identity, an identity a member holds is adopted, active false
// deactivates as an organization admin does and true restores, a stale
// version is refused, a subject change moves the identity, filters and
// paging read users, and a deletion deactivates the member and keeps its
// identity, so its sign-in is refused.
//
// ref: decision 0006 § "Members and identity providers"
func TestAccSCIMUsers(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "hooli-scim")
	s := x.s.WithSealer(keyring(t, db))
	p := signInProvider(t, x, s)
	ss, err := s.SignInIdentity(ctx, signInRecord(x, p, "frank", "frank"))
	if err != nil {
		t.Fatal(err)
	}
	sc := scimClient(t, x, s, p)

	dana, _, err := s.CreateSCIMUser(ctx, sc, scimUser("dana", true), byAdmin(x, scim.ActionUserCreate))
	if err != nil {
		t.Fatal(err)
	}
	m, status, _ := memberStatus(t, x, "dana")
	if dana.MemberID != m || status != "pending" || dana.Version != 1 || dana.Email != "dana@example.com" {
		t.Errorf("dana = %+v, member %s %s", dana, m, status)
	}
	if _, _, err := s.CreateSCIMUser(ctx, sc, scimUser("DANA", true), byAdmin(x, scim.ActionUserCreate)); !errors.Is(err, scim.ErrUniqueness) {
		t.Errorf("a userName in another case = %v", err)
	}
	off, _, err := s.CreateSCIMUser(ctx, sc, scimUser("erin", false), byAdmin(x, scim.ActionUserCreate))
	if _, status, _ := memberStatus(t, x, "erin"); err != nil || status != "deactivated" || off.Active {
		t.Errorf("an inactive user = %+v %s, %v", off, status, err)
	}

	// The one member invited under a userName is adopted; two leave the
	// choice to the member's sign-in.
	invited := kernel.NewMemberID()
	if _, err := db.Exec(ctx, `INSERT INTO members (organization_id, id, login, name, email, status)
		VALUES ($1, $2, 'gail', 'Gail', 'g@example.com', 'pending'),
			($1, gen_random_uuid(), 'hal', 'Hal', 'h@example.com', 'pending'),
			($1, gen_random_uuid(), 'hal', 'Hal', 'h@example.com', 'pending')`, x.org, invited); err != nil {
		t.Fatal(err)
	}
	gail, _, err := s.CreateSCIMUser(ctx, sc, scimUser("gail", true), byAdmin(x, scim.ActionUserCreate))
	if err != nil || gail.MemberID != invited {
		t.Errorf("an invited member = %+v, %v", gail, err)
	}
	hal, _, err := s.CreateSCIMUser(ctx, sc, scimUser("hal", true), byAdmin(x, scim.ActionUserCreate))
	var n int
	if qerr := db.QueryRow(ctx, `SELECT count(*) FROM members WHERE login = 'hal'`).Scan(&n); qerr != nil || err != nil || n != 3 || hal.MemberID.IsZero() {
		t.Errorf("two invited members = %+v %d, %v", hal, n, err)
	}

	// A member signed in through the provider before its client was made
	// is adopted, and its sessions end when it is provisioned inactive.
	h, _ := apikey.Hash(apikey.NewSecret())
	key := kernel.NewULID()
	if _, err := db.Exec(ctx, `INSERT INTO api_keys (account_id, id, name, type, secret_hash,
		creator, is_personal, owner_user_id) VALUES ($1, $2, 'mine', 'SECRET', $3, 'frank', true, $4)`,
		x.acct, key, h, ss.MemberID); err != nil {
		t.Fatal(err)
	}
	frank, ids, err := s.CreateSCIMUser(ctx, sc, scimUser("frank", false), byAdmin(x, scim.ActionUserCreate))
	if err != nil || frank.MemberID != ss.MemberID || !slices.Contains(ids, ss.ID) {
		t.Fatalf("adopt = %+v %v, %v", frank, ids, err)
	}
	if k, err := s.APIKey(ctx, key); err != nil || k.DisabledReason != "DEPROVISIONED" {
		t.Errorf("frank's key = %+v, %v", k, err)
	}
	frank.Active = true
	if frank, _, err = s.UpdateSCIMUser(ctx, sc, frank, frank.Version, byAdmin(x, scim.ActionUserUpdate)); err != nil {
		t.Fatal(err)
	}
	if mm, err := s.Member(ctx, x.org, ss.MemberID); err != nil || mm.Status != member.Active {
		t.Errorf("reactivated frank = %+v, %v", mm, err)
	}
	if _, _, err := s.UpdateSCIMUser(ctx, sc, frank, frank.Version-1, byAdmin(x, scim.ActionUserUpdate)); !errors.Is(err, scim.ErrConflict) {
		t.Errorf("a stale version = %v", err)
	}

	// A subject change moves the identity, and another member's subject is
	// refused.
	dana.Subject, dana.UserName, dana.Name.Given = "dana-2", "dana-2", "Dana"
	if dana, _, err = s.UpdateSCIMUser(ctx, sc, dana, dana.Version, byAdmin(x, scim.ActionUserUpdate)); err != nil ||
		dana.Version != 2 || dana.UserName != "dana-2" {
		t.Fatalf("rename = %+v, %v", dana, err)
	}
	dana.Subject = "frank"
	if _, _, err := s.UpdateSCIMUser(ctx, sc, dana, dana.Version, byAdmin(x, scim.ActionUserUpdate)); !errors.Is(err, scim.ErrUniqueness) {
		t.Errorf("frank's subject = %v", err)
	}
	dana.Subject = "dana-2"
	dana.UserName = "frank"
	if _, _, err := s.UpdateSCIMUser(ctx, sc, dana, dana.Version, byAdmin(x, scim.ActionUserUpdate)); !errors.Is(err, scim.ErrUniqueness) {
		t.Errorf("frank's userName = %v", err)
	}
	if _, _, err := s.UpdateSCIMUser(ctx, sc, scimUser("ghost", true), 1, byAdmin(x, scim.ActionUserUpdate)); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("an unknown user = %v", err)
	}

	for _, c := range []struct {
		f    *scim.Filter
		want int
	}{
		{nil, 5},
		{&scim.Filter{Attr: scim.FilterUserName, Value: "FRANK"}, 1},
		{&scim.Filter{Attr: scim.FilterExternalID, Value: "ext-erin"}, 1},
		{&scim.Filter{Attr: scim.FilterDisplayName, Value: "nobody"}, 0},
		{&scim.Filter{Attr: scim.FilterID, Value: frank.ID.String()}, 1},
		{&scim.Filter{Attr: scim.FilterID, Value: "not-an-id"}, 0},
	} {
		us, total, err := s.SCIMUsers(ctx, sc, c.f, 0, 10)
		if err != nil || total != c.want || len(us) != c.want {
			t.Errorf("SCIMUsers(%+v) = %d of %d, %v", c.f, len(us), total, err)
		}
	}
	if us, total, err := s.SCIMUsers(ctx, sc, nil, 1, 1); err != nil || total != 5 || len(us) != 1 {
		t.Errorf("a page = %d of %d, %v", len(us), total, err)
	}
	if _, _, err := s.SCIMUsers(ctx, sc, &scim.Filter{Attr: "title", Value: "x"}, 0, 1); !errors.Is(err, scim.ErrInvalidFilter) {
		t.Errorf("an unknown filter = %v", err)
	}
	if got, err := s.SCIMUser(ctx, sc, frank.ID); err != nil || got.UserName != "frank" {
		t.Errorf("SCIMUser = %+v, %v", got, err)
	}
	if _, err := s.SCIMUser(ctx, sc, kernel.NewULID()); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("an unknown user = %v", err)
	}

	// A deletion deactivates the member; its identity stays, so its
	// sign-in is refused, and nothing creates a member again.
	if _, err := s.DeleteSCIMUser(ctx, sc, frank.ID, byAdmin(x, scim.ActionUserDelete)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteSCIMUser(ctx, sc, frank.ID, byAdmin(x, scim.ActionUserDelete)); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a second delete = %v", err)
	}
	if _, err := s.SignInIdentity(ctx, signInRecord(x, p, "frank", "frank")); !errors.Is(err, sso.ErrDeactivated) {
		t.Errorf("a deleted user's sign-in = %v", err)
	}
	if n := trail(t, x, scim.ActionUserCreate); n != 5 {
		t.Errorf("create trail entries = %d", n)
	}
}

// TestAccSCIMSignIn checks a provider with a SCIM client: an identity it
// has not provisioned is refused and creates no member, a provisioned
// pending member becomes active at its first sign-in after the seat
// check, and once the client is deleted sign-in creates members again.
//
// ref: decision 0006 § "Members and identity providers"
func TestAccSCIMSignIn(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "initrode")
	f := &seats{}
	s := x.s.WithSealer(keyring(t, db)).WithFeatures(f)
	p := signInProvider(t, x, s)
	sc := scimClient(t, x, s, p)
	if _, err := s.SignInIdentity(ctx, signInRecord(x, p, "mallory", "mallory")); !errors.Is(err, sso.ErrNotProvisioned) {
		t.Errorf("an unprovisioned sign-in = %v", err)
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM members WHERE login = 'mallory'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("members = %d, %v", n, err)
	}
	if _, _, err := s.CreateSCIMUser(ctx, sc, scimUser("gina", true), byAdmin(x, scim.ActionUserCreate)); err != nil {
		t.Fatal(err)
	}
	f.refuse = &featuresapi.LimitError{Limit: featuresapi.Seats, Scope: featuresapi.ScopeOrganization}
	if _, err := s.SignInIdentity(ctx, signInRecord(x, p, "gina", "gina")); !errors.As(err, new(*featuresapi.LimitError)) || f.calls != 1 {
		t.Errorf("a sign-in past the seats = %v, %d calls", err, f.calls)
	}
	f.refuse = nil
	ss, err := s.SignInIdentity(ctx, signInRecord(x, p, "gina", "gina"))
	if _, status, _ := memberStatus(t, x, "gina"); err != nil || status != "active" {
		t.Errorf("gina = %s, %+v, %v", status, ss, err)
	}
	if _, err := s.DeleteSCIMClient(ctx, x.org, p.ID, byAdmin(x, scim.ActionClientDelete)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SignInIdentity(ctx, signInRecord(x, p, "mallory", "mallory")); err != nil {
		t.Errorf("a sign-in without a client = %v", err)
	}
}

// TestAccSCIMGroups checks provisioned groups: their members by user,
// filters, a stale version, an unknown member refused, the managed user
// and group projections, and the provider's deletion removing the
// client, users and groups with the client's sessions.
func TestAccSCIMGroups(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "vandelay")
	s := x.s.WithSealer(keyring(t, db))
	p := signInProvider(t, x, s)
	sc := scimClient(t, x, s, p)
	hank, _, err := s.CreateSCIMUser(ctx, sc, scimUser("hank", true), byAdmin(x, scim.ActionUserCreate))
	if err != nil {
		t.Fatal(err)
	}
	ivy, _, err := s.CreateSCIMUser(ctx, sc, scimUser("ivy", true), byAdmin(x, scim.ActionUserCreate))
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.CreateSCIMGroup(ctx, sc, scim.Group{
		ID: kernel.NewULID(), DisplayName: "ops", ExternalID: "ext-ops",
		Members: []scim.GroupMember{{Value: hank.ID.String()}, {Value: hank.ID.String()}},
	}, byAdmin(x, scim.ActionGroupCreate))
	if err != nil || len(g.Members) != 1 || g.Members[0].Display != "hank" {
		t.Fatalf("create = %+v, %v", g, err)
	}
	if _, err := s.CreateSCIMGroup(ctx, sc, scim.Group{ID: kernel.NewULID(), DisplayName: "ops"},
		byAdmin(x, scim.ActionGroupCreate)); !errors.Is(err, scim.ErrUniqueness) {
		t.Errorf("a second ops = %v", err)
	}
	for _, v := range []string{"not-an-id", kernel.NewULID().String()} {
		bad := scim.Group{ID: kernel.NewULID(), DisplayName: "bad", Members: []scim.GroupMember{{Value: v}}}
		if _, err := s.CreateSCIMGroup(ctx, sc, bad, byAdmin(x, scim.ActionGroupCreate)); !errors.Is(err, scim.ErrInvalidValue) {
			t.Errorf("member %s = %v", v, err)
		}
	}
	g.Members = append(g.Members, scim.GroupMember{Value: ivy.ID.String()})
	if g, err = s.UpdateSCIMGroup(ctx, sc, g, g.Version, byAdmin(x, scim.ActionGroupUpdate)); err != nil || len(g.Members) != 2 {
		t.Fatalf("update = %+v, %v", g, err)
	}
	if _, err := s.UpdateSCIMGroup(ctx, sc, g, g.Version-1, byAdmin(x, scim.ActionGroupUpdate)); !errors.Is(err, scim.ErrConflict) {
		t.Errorf("a stale version = %v", err)
	}
	for _, c := range []struct {
		f    *scim.Filter
		want int
	}{
		{nil, 1},
		{&scim.Filter{Attr: scim.FilterDisplayName, Value: "ops"}, 1},
		{&scim.Filter{Attr: scim.FilterExternalID, Value: "ext-ops"}, 1},
		{&scim.Filter{Attr: scim.FilterMember, Value: ivy.ID.String()}, 1},
		{&scim.Filter{Attr: scim.FilterMember, Value: kernel.NewULID().String()}, 0},
		{&scim.Filter{Attr: scim.FilterID, Value: g.ID.String()}, 1},
	} {
		gs, total, err := s.SCIMGroups(ctx, sc, c.f, 0, 10)
		if err != nil || total != c.want || len(gs) != c.want {
			t.Errorf("SCIMGroups(%+v) = %d of %d, %v", c.f, len(gs), total, err)
		}
	}
	if _, _, err := s.SCIMGroups(ctx, sc, &scim.Filter{Attr: scim.FilterUserName, Value: "x"}, 0, 1); !errors.Is(err, scim.ErrInvalidFilter) {
		t.Errorf("a user filter on groups = %v", err)
	}

	// The managed user and group reads project the provisioning.
	admit(t, x, hank.MemberID, "ops")
	mg, err := s.CreateGroup(ctx, group.Group{
		AccountID: x.acct, ID: kernel.NewULID(), Name: "ops",
		CreatedAt: time.Now(),
	}, onTrail(x, group.ActionCreate))
	if err != nil || mg.SCIMExternalID == nil || *mg.SCIMExternalID != "ext-ops" {
		t.Errorf("managed group = %+v, %v", mg, err)
	}
	u, err := s.User(ctx, x.acct, hank.MemberID)
	if err != nil || u.SCIM == nil || u.SCIM.ExternalID != "ext-hank" || !slices.Equal(u.SCIMGroups, []string{"ops"}) {
		t.Errorf("managed user = %+v, %v", u, err)
	}
	if u, err := s.User(ctx, x.acct, x.member); err == nil && (u.SCIM != nil || len(u.SCIMGroups) != 0) {
		t.Errorf("an unprovisioned managed user = %+v", u)
	}

	// Deleting a user removes it from the groups.
	if _, err := s.DeleteSCIMUser(ctx, sc, ivy.ID, byAdmin(x, scim.ActionUserDelete)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SCIMGroup(ctx, sc, g.ID); err != nil || len(got.Members) != 1 {
		t.Errorf("after ivy's deletion = %+v, %v", got, err)
	}
	if err := s.DeleteSCIMGroup(ctx, sc, g.ID, byAdmin(x, scim.ActionGroupDelete)); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSCIMGroup(ctx, sc, g.ID, byAdmin(x, scim.ActionGroupDelete)); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a second delete = %v", err)
	}
	if _, err := s.SCIMGroup(ctx, sc, g.ID); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a deleted group = %v", err)
	}

	// Deleting the provider removes its SCIM client, users and groups and
	// ends the client's sessions.
	if _, err := s.CreateSCIMGroup(ctx, sc, scim.Group{
		ID: kernel.NewULID(), DisplayName: "dev",
		Members: []scim.GroupMember{{Value: hank.ID.String()}},
	}, byAdmin(x, scim.ActionGroupCreate)); err != nil {
		t.Fatal(err)
	}
	ss := scimSession(sc)
	if err := s.CreateSession(ctx, ss); err != nil {
		t.Fatal(err)
	}
	_, ids, err := s.DeleteProvider(ctx, x.org, p.ID, byAdmin(x, sso.ActionDelete))
	if err != nil || !slices.Contains(ids, ss.ID) {
		t.Fatalf("delete the provider = %v, %v", ids, err)
	}
	for _, table := range []string{"scim_clients", "scim_users", "scim_groups"} {
		var n int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE organization_id = $1`, x.org).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s = %d, %v", table, n, err)
		}
	}
}

// TestAccSCIMConcurrentProvisioning checks that replicas provisioning one
// identity at once create one member.
func TestAccSCIMConcurrentProvisioning(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "kramerica")
	s := x.s.WithSealer(keyring(t, db))
	p := signInProvider(t, x, s)
	sc := scimClient(t, x, s, p)
	var wg sync.WaitGroup
	var mu sync.Mutex
	created := 0
	for range 6 {
		wg.Go(func() {
			_, _, err := pg.New(db).CreateSCIMUser(ctx, sc, scimUser("jo", true), byAdmin(x, scim.ActionUserCreate))
			switch {
			case err == nil:
				mu.Lock()
				created++
				mu.Unlock()
			case !errors.Is(err, scim.ErrUniqueness):
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM members WHERE organization_id = $1 AND login = 'jo'`,
		x.org).Scan(&n); err != nil || n != 1 || created != 1 {
		t.Errorf("members = %d, %d created, %v", n, created, err)
	}
}
