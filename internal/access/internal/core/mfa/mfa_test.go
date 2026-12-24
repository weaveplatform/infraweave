package mfa_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/descope/virtualwebauthn"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/mfa"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/orgadmin"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/organization"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

var (
	t0      = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	errDown = errors.New("store down")
)

// store keeps one organization's keys, challenges and enforcement.
type store struct {
	org        organization.Organization
	keys       []mfa.Key
	challenges map[kernel.ULID]mfa.Challenge
	trail      []kernel.OrganizationAuditEntry
	asserted   map[kernel.ULID]time.Time
	revoked    []kernel.ULID
	sso        bool
	keep       kernel.ULID
	clone      bool
	fail       string
}

func (s *store) down(op string) error {
	if s.fail == op {
		return errDown
	}
	return nil
}

func (s *store) Organization(context.Context, kernel.OrganizationID) (organization.Organization, error) {
	return s.org, s.down("Organization")
}

func (s *store) CreateChallenge(_ context.Context, c mfa.Challenge) error {
	if err := s.down("CreateChallenge"); err != nil {
		return err
	}
	s.challenges[c.ID] = c
	return nil
}

func (s *store) ConsumeChallenge(_ context.Context, _ kernel.OrganizationID, id kernel.ULID) (mfa.Challenge, error) {
	if err := s.down("ConsumeChallenge"); err != nil {
		return mfa.Challenge{}, err
	}
	c, ok := s.challenges[id]
	if !ok {
		return mfa.Challenge{}, port.ErrNotFound
	}
	delete(s.challenges, id)
	return c, nil
}

func (s *store) MemberKeys(_ context.Context, _ kernel.OrganizationID, m kernel.MemberID) ([]mfa.Key, error) {
	var out []mfa.Key
	for _, k := range s.keys {
		if k.MemberID == m {
			out = append(out, k)
		}
	}
	return out, s.down("MemberKeys")
}

func (s *store) Keys(context.Context, kernel.OrganizationID) ([]mfa.Key, error) {
	return slices.Clone(s.keys), s.down("Keys")
}

func (s *store) AddKey(_ context.Context, k mfa.Key, e kernel.OrganizationAuditEntry) error {
	if err := s.down("AddKey"); err != nil {
		return err
	}
	for _, o := range s.keys {
		if string(o.CredentialID) == string(k.CredentialID) {
			return mfa.ErrDuplicate
		}
	}
	s.keys = append(s.keys, k)
	s.trail = append(s.trail, e)
	return nil
}

func (s *store) UseKey(_ context.Context, k mfa.Key, was uint32, at time.Time) error {
	if s.clone {
		return mfa.ErrClone
	}
	for i := range s.keys {
		if s.keys[i].ID == k.ID && s.keys[i].SignCount == was {
			s.keys[i].SignCount, s.keys[i].LastUsedAt = k.SignCount, at
			return nil
		}
	}
	return mfa.ErrClone
}

func (s *store) DeleteKeys(
	_ context.Context,
	_ kernel.OrganizationID,
	m kernel.MemberID,
	ids []kernel.ULID,
	last bool,
	e func(mfa.Key) kernel.OrganizationAuditEntry,
) ([]mfa.Key, error) {
	if err := s.down("DeleteKeys"); err != nil {
		return nil, err
	}
	var gone, kept []mfa.Key
	left := false
	for _, k := range s.keys {
		if slices.Contains(ids, k.ID) {
			gone = append(gone, k)
			continue
		}
		kept = append(kept, k)
		left = left || k.MemberID == m
	}
	if last && s.org.MFAEnforced && !left {
		return nil, mfa.ErrLastKey
	}
	s.keys = kept
	for _, k := range gone {
		s.trail = append(s.trail, e(k))
	}
	return gone, nil
}

func (s *store) AssertSession(_ context.Context, id kernel.ULID, at time.Time) error {
	if err := s.down("AssertSession"); err != nil {
		return err
	}
	s.asserted[id] = at
	return nil
}

func (s *store) SetEnforced(_ context.Context, _ kernel.OrganizationID, on bool, keep kernel.ULID, e kernel.OrganizationAuditEntry) ([]kernel.ULID, error) {
	if err := s.down("SetEnforced"); err != nil {
		return nil, err
	}
	if on && !s.sso {
		return nil, mfa.ErrNoSSO
	}
	s.org.MFAEnforced, s.keep = on, keep
	s.trail = append(s.trail, e)
	if on {
		return s.revoked, nil
	}
	return nil, nil
}

// sessions answers each session's re-authentication.
type sessions map[kernel.ULID]session.Session

func (s sessions) Session(_ context.Context, id kernel.ULID) (session.Session, error) {
	ss, ok := s[id]
	if !ok {
		return session.Session{}, port.ErrNotFound
	}
	return ss, nil
}

// admins admits the organization admins, the break-glass admin among them.
type admins map[kernel.MemberID]bool

func (a admins) Admit(_ context.Context, by orgadmin.Actor) error {
	if by.Principal.Kind == kernel.PrincipalBreakGlass || a[by.Principal.MemberID] {
		return nil
	}
	return orgadmin.ErrForbidden
}

type world struct {
	st         *store
	svc        *mfa.Service
	sessions   sessions
	dropped    []kernel.ULID
	alice, bob mfa.Member
	auth       virtualwebauthn.Authenticator
	now        time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	org := organization.Organization{ID: kernel.NewOrganizationID(), Slug: "acme", Name: "Acme"}
	w := &world{
		st: &store{
			org: org, challenges: map[kernel.ULID]mfa.Challenge{}, asserted: map[kernel.ULID]time.Time{},
			sso: true,
		},
		sessions: sessions{},
		alice:    mfa.Member{ID: kernel.NewMemberID(), Login: "alice", Name: "Alice"},
		bob:      mfa.Member{ID: kernel.NewMemberID(), Login: "bob", Name: "Bob"},
		auth:     virtualwebauthn.NewAuthenticator(),
		now:      t0,
	}
	w.svc = mfa.NewService(mfa.Deps{
		Store: w.st, Party: newParty(t), Sessions: w.sessions, Admins: admins{w.alice.ID: true},
		Drop: func(id kernel.ULID) { w.dropped = append(w.dropped, id) },
		Now:  func() time.Time { return w.now },
	})
	return w
}

// session is m's browser session holder.
func (w *world) session(m mfa.Member) mfa.Holder {
	return mfa.Holder{OrganizationID: w.st.org.ID, Member: m, SessionID: kernel.NewULID()}
}

// actor is m acting through its session.
func (w *world) actor(m mfa.Member, sess kernel.ULID) orgadmin.Actor {
	return orgadmin.Actor{Principal: kernel.Principal{
		Kind: kernel.PrincipalUser, OrganizationID: w.st.org.ID, MemberID: m.ID, ActorID: m.ID.ULID, SessionID: sess,
	}, RemoteIP: "192.0.2.1"}
}

// register registers cred for h's member as name.
func (w *world) register(t *testing.T, h mfa.Holder, cred virtualwebauthn.Credential, name string) mfa.Key {
	t.Helper()
	opts, id, err := w.svc.Begin(t.Context(), h, mfa.PurposeRegistration)
	if err != nil {
		t.Fatal(err)
	}
	k, err := w.svc.Register(t.Context(), h, id.String(), name, attest(t, w.auth, cred, opts))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// assertion begins an assertion for h and answers the browser's
// assertion with cred and the challenge's ID.
func (w *world) assertion(t *testing.T, h mfa.Holder, cred virtualwebauthn.Credential) ([]byte, string) {
	t.Helper()
	opts, id, err := w.svc.Begin(t.Context(), h, mfa.PurposeAssertion)
	if err != nil {
		t.Fatal(err)
	}
	return assert(t, w.auth, cred, opts), id.String()
}

func TestUnitCeremonies(t *testing.T) {
	ctx := t.Context()
	w := newWorld(t)
	h := w.session(w.alice)
	if ok, err := w.svc.Registered(ctx, h); err != nil || ok {
		t.Errorf("a member without a key = %t, %v", ok, err)
	}
	cred := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
	k := w.register(t, h, cred, "YubiKey")
	if k.Name != "YubiKey" || k.Owner != "alice" || k.MemberID != w.alice.ID || !k.CreatedAt.Equal(t0) ||
		k.OrganizationID != w.st.org.ID {
		t.Errorf("registered %+v", k)
	}
	if e := w.st.trail[0]; e.Action != mfa.ActionKeyCreate || e.AffectedResource.ID != k.ID.String() ||
		e.ActorID != w.alice.ID.String() || string(e.Body) != `{"name":"YubiKey","owner":"alice"}` {
		t.Errorf("entry %+v", e)
	}
	if ok, _ := w.svc.Registered(ctx, h); !ok {
		t.Error("the member's key is not registered")
	}

	cred.Counter = 1
	raw, id := w.assertion(t, h, cred)
	w.now = t0.Add(time.Minute)
	used, err := w.svc.Assert(ctx, h, id, raw)
	if err != nil || used.ID != k.ID || used.SignCount != 1 || !used.LastUsedAt.Equal(w.now) {
		t.Fatalf("asserted %+v, %v", used, err)
	}
	if !w.st.asserted[h.SessionID].Equal(w.now) || !slices.Equal(w.dropped, []kernel.ULID{h.SessionID}) {
		t.Errorf("the session's assertion %v, dropped %v", w.st.asserted, w.dropped)
	}
	if _, err := w.svc.Assert(ctx, h, id, raw); !errors.Is(err, mfa.ErrChallenge) {
		t.Errorf("a replayed challenge = %v", err)
	}

	// A held sign-in asserts without a session, and registers only a
	// member's first key.
	held := mfa.Holder{OrganizationID: w.st.org.ID, Member: w.alice, SignInID: kernel.NewULID()}
	cred.Counter = 2
	raw, id = w.assertion(t, held, cred)
	if _, err := w.svc.Assert(ctx, held, id, raw); err != nil {
		t.Fatal(err)
	}
	if len(w.st.asserted) != 1 {
		t.Errorf("a held sign-in's assertion asserted a session: %v", w.st.asserted)
	}
	if _, _, err := w.svc.Begin(ctx, held, mfa.PurposeRegistration); !errors.Is(err, mfa.ErrRegistered) {
		t.Errorf("a held sign-in's second key = %v", err)
	}
	second := w.register(t, h, virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeRSA), "Backup")
	if second.ID == k.ID {
		t.Error("a second key reused the first's ID")
	}

	// A held sign-in's registration that a session's meanwhile made the
	// member's second is refused at its finish.
	bobHeld := mfa.Holder{OrganizationID: w.st.org.ID, Member: w.bob, SignInID: kernel.NewULID()}
	opts, rid, err := w.svc.Begin(ctx, bobHeld, mfa.PurposeRegistration)
	if err != nil {
		t.Fatal(err)
	}
	w.register(t, w.session(w.bob), virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2), "Bob's")
	if _, err := w.svc.Register(ctx, bobHeld, rid.String(), "x",
		attest(t, w.auth, virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2), opts)); !errors.Is(err, mfa.ErrRegistered) {
		t.Errorf("a held sign-in's registration after a key = %v", err)
	}
}

func TestUnitCeremonyRefusals(t *testing.T) {
	ctx := t.Context()
	w := newWorld(t)
	h := w.session(w.alice)
	if _, _, err := w.svc.Begin(ctx, h, mfa.PurposeAssertion); !errors.Is(err, mfa.ErrNoKey) {
		t.Errorf("an assertion without a key = %v", err)
	}
	cred := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
	opts, id, err := w.svc.Begin(ctx, h, mfa.PurposeRegistration)
	if err != nil {
		t.Fatal(err)
	}
	raw := attest(t, w.auth, cred, opts)
	for name, c := range map[string]struct {
		h         mfa.Holder
		challenge string
		name      string
		want      error
	}{
		"a blank name":          {h, id.String(), " ", organization.ErrInvalid},
		"a long name":           {h, id.String(), strings.Repeat("k", mfa.MaxName+1), organization.ErrInvalid},
		"a malformed challenge": {h, "x", "k", mfa.ErrChallenge},
		"an unknown challenge":  {h, kernel.NewULID().String(), "k", mfa.ErrChallenge},
		"another session's":     {w.session(w.alice), id.String(), "k", mfa.ErrChallenge},
	} {
		if _, err := w.svc.Register(ctx, c.h, c.challenge, c.name, raw); !errors.Is(err, c.want) {
			t.Errorf("%s = %v, want %v", name, err, c.want)
		}
	}
	// The other session consumed the challenge.
	_, id, _ = w.svc.Begin(ctx, h, mfa.PurposeRegistration)
	if _, err := w.svc.Register(ctx, h, id.String(), "k", []byte(`{}`)); !errors.Is(err, mfa.ErrCeremony) {
		t.Errorf("not a credential = %v", err)
	}
	_, id, _ = w.svc.Begin(ctx, h, mfa.PurposeAssertion)
	if _, err := w.svc.Register(ctx, h, id.String(), "k", raw); !errors.Is(err, mfa.ErrChallenge) {
		t.Errorf("an assertion's challenge = %v", err)
	}
	k := w.register(t, h, cred, "k")
	opts, id, _ = w.svc.Begin(ctx, h, mfa.PurposeRegistration)
	if _, err := w.svc.Register(ctx, h, id.String(), "again", attest(t, w.auth, cred, opts)); !errors.Is(err, mfa.ErrDuplicate) {
		t.Errorf("a registered credential = %v", err)
	}

	raw, aid := w.assertion(t, h, cred)
	// An authenticator without a counter sends 0 each time, which WebAuthn admits.
	if _, err := w.svc.Assert(ctx, h, aid, raw); err != nil {
		t.Errorf("a counter of 0 after 0 = %v", err)
	}
	w.st.keys[0].SignCount = 0
	cred.Counter = 5
	raw, aid = w.assertion(t, h, cred)
	w.st.clone = true
	if _, err := w.svc.Assert(ctx, h, aid, raw); !errors.Is(err, mfa.ErrClone) {
		t.Errorf("a counter moved meanwhile = %v", err)
	}
	w.st.clone = false
	raw, aid = w.assertion(t, h, cred)
	if _, err := w.svc.Assert(ctx, h, aid, []byte(`{}`)); !errors.Is(err, mfa.ErrCeremony) {
		t.Errorf("not an assertion = %v", err)
	}
	_ = raw
	cred.Counter = 6
	raw, aid = w.assertion(t, h, cred)
	w.st.fail = "AssertSession"
	if _, err := w.svc.Assert(ctx, h, aid, raw); !errors.Is(err, errDown) {
		t.Errorf("an unwritable session = %v", err)
	}
	for _, op := range []string{"MemberKeys", "CreateChallenge"} {
		w.st.fail = op
		if _, _, err := w.svc.Begin(ctx, h, mfa.PurposeRegistration); !errors.Is(err, errDown) {
			t.Errorf("Begin with %s down = %v", op, err)
		}
	}
	w.st.fail = ""
	_, id, _ = w.svc.Begin(ctx, h, mfa.PurposeRegistration)
	_, ab, _ := w.svc.Begin(ctx, h, mfa.PurposeAssertion)
	aid = ab.String()
	w.st.fail = "ConsumeChallenge"
	if _, err := w.svc.Register(ctx, h, id.String(), "k", nil); !errors.Is(err, errDown) {
		t.Errorf("an unwritable challenge = %v", err)
	}
	w.st.fail = "MemberKeys"
	if _, err := w.svc.Register(ctx, h, id.String(), "k", nil); !errors.Is(err, errDown) {
		t.Errorf("unreadable keys at a registration = %v", err)
	}
	if _, err := w.svc.Assert(ctx, h, aid, nil); !errors.Is(err, errDown) {
		t.Errorf("unreadable keys at an assertion = %v", err)
	}
	w.st.fail = ""
	_ = k

	none := mfa.NewService(mfa.Deps{Store: w.st, Now: func() time.Time { return t0 }})
	for _, purpose := range []mfa.Purpose{mfa.PurposeRegistration, mfa.PurposeAssertion} {
		if _, _, err := none.Begin(ctx, h, purpose); !errors.Is(err, mfa.ErrNoRelyingParty) {
			t.Errorf("a %s without a relying party = %v", purpose, err)
		}
	}
}

// TestUnitEnforcementWithoutRelyingParty checks that a server without a
// relying party refuses to enable enforcement, which no member could then
// satisfy, and still disables it.
func TestUnitEnforcementWithoutRelyingParty(t *testing.T) {
	ctx := t.Context()
	w := newWorld(t)
	none := mfa.NewService(mfa.Deps{
		Store: w.st, Sessions: w.sessions, Admins: admins{w.alice.ID: true},
		Drop: func(kernel.ULID) {}, Now: func() time.Time { return t0 },
	})
	breakGlass := orgadmin.Actor{Principal: kernel.Principal{
		Kind: kernel.PrincipalBreakGlass, OrganizationID: w.st.org.ID, ActorID: w.st.org.ID.ULID,
		SessionID: kernel.NewULID(),
	}}
	if on, err := none.Toggle(ctx, breakGlass); on || !errors.Is(err, mfa.ErrNoRelyingParty) || w.st.org.MFAEnforced {
		t.Errorf("enabling without a relying party = %t, %v", on, err)
	}
	w.st.org.MFAEnforced = true
	if on, err := none.Toggle(ctx, breakGlass); on || err != nil || w.st.org.MFAEnforced {
		t.Errorf("disabling without a relying party = %t, %v", on, err)
	}
}

func TestUnitKeys(t *testing.T) {
	ctx := t.Context()
	w := newWorld(t)
	ka := w.register(t, w.session(w.alice), virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2), "a")
	kb := w.register(t, w.session(w.bob), virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2), "b")
	admin, member := w.actor(w.alice, kernel.NewULID()), w.actor(w.bob, kernel.NewULID())
	breakGlass := orgadmin.Actor{Principal: kernel.Principal{Kind: kernel.PrincipalBreakGlass, OrganizationID: w.st.org.ID}}
	ids := func(keys []mfa.Key) []kernel.ULID {
		out := make([]kernel.ULID, 0, len(keys))
		for _, k := range keys {
			out = append(out, k.ID)
		}
		return out
	}
	for name, c := range map[string]struct {
		by   orgadmin.Actor
		want []kernel.ULID
	}{
		"an organization admin": {admin, []kernel.ULID{ka.ID, kb.ID}},
		"the break-glass admin": {breakGlass, []kernel.ULID{ka.ID, kb.ID}},
		"a member":              {member, []kernel.ULID{kb.ID}},
	} {
		keys, err := w.svc.Keys(ctx, c.by)
		if err != nil || !slices.Equal(ids(keys), c.want) {
			t.Errorf("%s lists %v, %v", name, ids(keys), err)
		}
	}
	if own, err := w.svc.Own(ctx, admin.Principal); err != nil || !slices.Equal(ids(own), []kernel.ULID{ka.ID}) {
		t.Errorf("an organization admin's own = %v, %v", ids(own), err)
	}
	if own, err := w.svc.Own(ctx, breakGlass.Principal); err != nil || len(own) != 0 {
		t.Errorf("no member's own = %v, %v", ids(own), err)
	}
	token := orgadmin.Actor{Principal: kernel.Principal{Kind: kernel.PrincipalOrganization, OrganizationID: w.st.org.ID}}
	if _, err := w.svc.Keys(ctx, token); !errors.Is(err, mfa.ErrNoMember) {
		t.Errorf("no member = %v", err)
	}

	for name, raw := range map[string]string{"malformed": "x", "unknown": kernel.NewULID().String(), "another member's": ka.ID.String()} {
		if _, err := w.svc.Delete(ctx, member, raw); !errors.Is(err, port.ErrNotFound) {
			t.Errorf("a member's delete of %s = %v", name, err)
		}
	}
	if _, err := w.svc.Delete(ctx, token, kb.ID.String()); !errors.Is(err, mfa.ErrNoMember) {
		t.Errorf("no member's delete = %v", err)
	}
	w.st.org.MFAEnforced = true
	if _, err := w.svc.Delete(ctx, member, kb.ID.String()); !errors.Is(err, mfa.ErrLastKey) {
		t.Errorf("a member's last key under enforcement = %v", err)
	}
	if _, err := w.svc.DeleteAll(ctx, member); !errors.Is(err, mfa.ErrLastKey) {
		t.Errorf("every key under enforcement = %v", err)
	}
	// An admin may delete another member's last key: it is the way back
	// in for a member who lost theirs.
	k, err := w.svc.Delete(ctx, admin, kb.ID.String())
	if err != nil || k.ID != kb.ID {
		t.Fatalf("an admin's delete = %+v, %v", k, err)
	}
	if e := w.st.trail[len(w.st.trail)-1]; e.Action != mfa.ActionKeyDelete || e.ActorID != w.alice.ID.String() ||
		e.AffectedResource.ID != kb.ID.String() || e.RemoteIP != "192.0.2.1" {
		t.Errorf("entry %+v", e)
	}
	w.st.org.MFAEnforced = false
	gone, err := w.svc.DeleteAll(ctx, admin)
	if err != nil || !slices.Equal(ids(gone), []kernel.ULID{ka.ID}) || len(w.st.keys) != 0 {
		t.Errorf("DeleteAll = %v, %v; left %v", ids(gone), err, w.st.keys)
	}
	if _, err := w.svc.DeleteAll(ctx, breakGlass); !errors.Is(err, mfa.ErrNoMember) {
		t.Errorf("the break-glass admin's DeleteAll = %v", err)
	}
	for _, op := range []string{"Keys", "MemberKeys"} {
		w.st.fail = op
		if _, err := w.svc.Delete(ctx, admin, kb.ID.String()); op == "Keys" && !errors.Is(err, errDown) {
			t.Errorf("Delete with %s down = %v", op, err)
		}
		if _, err := w.svc.DeleteAll(ctx, member); op == "MemberKeys" && !errors.Is(err, errDown) {
			t.Errorf("DeleteAll with %s down = %v", op, err)
		}
	}
	w.st.fail = ""
	kc := w.register(t, w.session(w.bob), virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2), "c")
	w.st.fail = "DeleteKeys"
	if _, err := w.svc.Delete(ctx, member, kc.ID.String()); !errors.Is(err, errDown) {
		t.Errorf("an unwritable delete = %v", err)
	}
	w.st.fail = ""
	if _, err := w.svc.Keys(ctx, orgadmin.Actor{Principal: kernel.Principal{
		Kind: kernel.PrincipalUser, OrganizationID: w.st.org.ID, MemberID: w.bob.ID,
	}}); err != nil {
		t.Error(err)
	}
}

// failingAdmins fails every decision.
type failingAdmins struct{}

func (failingAdmins) Admit(context.Context, orgadmin.Actor) error { return errDown }

func TestUnitEnforcement(t *testing.T) {
	ctx := t.Context()
	w := newWorld(t)
	sess := kernel.NewULID()
	admin, member := w.actor(w.alice, sess), w.actor(w.bob, kernel.NewULID())
	breakGlass := orgadmin.Actor{Principal: kernel.Principal{
		Kind: kernel.PrincipalBreakGlass, OrganizationID: w.st.org.ID, ActorID: w.st.org.ID.ULID,
		SessionID: kernel.NewULID(),
	}}
	if on, err := w.svc.Enforced(ctx, admin); err != nil || on {
		t.Errorf("Enforced = %t, %v", on, err)
	}
	if _, err := w.svc.Enforced(ctx, member); !errors.Is(err, orgadmin.ErrForbidden) {
		t.Errorf("a member's read = %v", err)
	}
	if _, err := w.svc.Toggle(ctx, member); !errors.Is(err, orgadmin.ErrForbidden) {
		t.Errorf("a member's toggle = %v", err)
	}
	if _, err := w.svc.Toggle(ctx, admin); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("an admin's toggle without its session = %v", err)
	}
	w.sessions[sess] = session.Session{ID: sess}
	if _, err := w.svc.Toggle(ctx, admin); !errors.Is(err, mfa.ErrReauthenticate) {
		t.Errorf("a toggle without a re-authentication = %v", err)
	}
	w.sessions[sess] = session.Session{ID: sess, ReauthenticatedAt: t0.Add(-mfa.ReauthenticationTTL - time.Second)}
	if _, err := w.svc.Toggle(ctx, admin); !errors.Is(err, mfa.ErrReauthenticate) {
		t.Errorf("a toggle after a stale re-authentication = %v", err)
	}
	w.sessions[sess] = session.Session{ID: sess, ReauthenticatedAt: t0.Add(-mfa.ReauthenticationTTL)}
	w.st.sso = false
	if _, err := w.svc.Toggle(ctx, admin); !errors.Is(err, mfa.ErrNoSSO) {
		t.Errorf("enforcing without single sign-on = %v", err)
	}
	w.st.sso = true
	other := kernel.NewULID()
	w.st.revoked = []kernel.ULID{other}
	on, err := w.svc.Toggle(ctx, admin)
	if err != nil || !on || !w.st.org.MFAEnforced || w.st.keep != sess || !slices.Equal(w.dropped, []kernel.ULID{other}) {
		t.Fatalf("enabling = %t, %v; kept %v, dropped %v", on, err, w.st.keep, w.dropped)
	}
	e := w.st.trail[0]
	if e.Action != mfa.ActionEnforce || string(e.Body) != `{"mfaEnforced":true}` || e.AffectedResource.ID != "acme" ||
		e.ActorID != w.alice.ID.String() {
		t.Errorf("entry %+v", e)
	}
	if on, _ := w.svc.Enforced(ctx, admin); !on {
		t.Error("enforcement did not stick")
	}
	// The break-glass admin needs no re-authentication.
	if on, err := w.svc.Toggle(ctx, breakGlass); err != nil || on {
		t.Errorf("break-glass disabling = %t, %v", on, err)
	}
	for _, op := range []string{"Organization", "SetEnforced"} {
		w.st.fail = op
		if _, err := w.svc.Toggle(ctx, breakGlass); !errors.Is(err, errDown) {
			t.Errorf("Toggle with %s down = %v", op, err)
		}
	}
	w.st.fail = "Organization"
	if _, err := w.svc.Enforced(ctx, admin); !errors.Is(err, errDown) {
		t.Errorf("an unreadable organization = %v", err)
	}
	w.st.fail = ""

	down := mfa.NewService(mfa.Deps{Store: w.st, Admins: failingAdmins{}, Now: func() time.Time { return t0 }})
	if _, err := down.Keys(ctx, admin); !errors.Is(err, errDown) {
		t.Errorf("an undecidable role = %v", err)
	}
}
