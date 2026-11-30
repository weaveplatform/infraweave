package pg_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/mfa"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// keyOf is a new key of x's member alice named name with the credential
// id.
func keyOf(x seeded, name, id string) mfa.Key {
	return mfa.Key{
		ID: kernel.NewULID(), OrganizationID: x.org, MemberID: x.member, Name: name,
		CredentialID: []byte(id), PublicKey: []byte("cose-" + id), SignCount: 3, BackupEligible: true,
		CreatedAt: time.Now().UTC().Truncate(time.Microsecond),
	}
}

// keyEntry is a trail entry of a key's change.
func keyEntry(x seeded, action string) kernel.OrganizationAuditEntry {
	return kernel.OrganizationAuditEntry{
		OrganizationID: x.org, ActorKind: kernel.PrincipalUser, ActorID: x.member.String(),
		Action: action, EventType: "UPDATE", AffectedResource: kernel.AuditResource{Type: mfa.ResourceKey, ID: "k"},
		Body: []byte(`{}`), CreatedAt: time.Now(),
	}
}

// TestAccSecurityKeys checks the keys' rows: a credential the organization
// holds is a duplicate, a use whose counter moved meanwhile is a clone's,
// a member's last key under enforcement stays, and the organization's
// keys are listed with their members' logins.
//
// ref: decision 0006 § "Human login"
func TestAccSecurityKeys(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "aperture")
	other := seed(t, db, "black-mesa")
	s := x.s

	a := keyOf(x, "YubiKey", "cred-a")
	if err := s.AddKey(ctx, a, keyEntry(x, mfa.ActionKeyCreate)); err != nil {
		t.Fatal(err)
	}
	if err := s.AddKey(ctx, keyOf(x, "again", "cred-a"), keyEntry(x, mfa.ActionKeyCreate)); !errors.Is(err, mfa.ErrDuplicate) {
		t.Errorf("a registered credential = %v", err)
	}
	// Another organization may hold the same credential ID.
	if err := s.AddKey(ctx, keyOf(other, "theirs", "cred-a"), keyEntry(other, mfa.ActionKeyCreate)); err != nil {
		t.Errorf("another organization's = %v", err)
	}
	b := keyOf(x, "Backup", "cred-b")
	b.CreatedAt = a.CreatedAt.Add(time.Second)
	if err := s.AddKey(ctx, b, keyEntry(x, mfa.ActionKeyCreate)); err != nil {
		t.Fatal(err)
	}
	keys, err := s.MemberKeys(ctx, x.org, x.member)
	if err != nil || len(keys) != 2 || keys[0].ID != a.ID || keys[1].ID != b.ID {
		t.Fatalf("MemberKeys = %+v, %v", keys, err)
	}
	if k := keys[0]; k.Owner != "alice" || k.Name != "YubiKey" || !bytes.Equal(k.CredentialID, []byte("cred-a")) ||
		!bytes.Equal(k.PublicKey, []byte("cose-cred-a")) || k.SignCount != 3 || !k.BackupEligible ||
		!k.CreatedAt.Equal(a.CreatedAt) || !k.LastUsedAt.IsZero() {
		t.Errorf("read %+v", k)
	}
	if all, err := s.Keys(ctx, x.org); err != nil || len(all) != 2 {
		t.Errorf("Keys = %d, %v", len(all), err)
	}

	used := a
	used.SignCount = 4
	at := time.Now().UTC().Truncate(time.Microsecond)
	if err := s.UseKey(ctx, used, 3, at); err != nil {
		t.Fatal(err)
	}
	if err := s.UseKey(ctx, used, 3, at); !errors.Is(err, mfa.ErrClone) {
		t.Errorf("a use after the counter moved = %v", err)
	}
	if keys, _ := s.MemberKeys(ctx, x.org, x.member); keys[0].SignCount != 4 || !keys[0].LastUsedAt.Equal(at) {
		t.Errorf("after a use %+v", keys[0])
	}

	if _, err := db.Exec(ctx, `UPDATE organizations SET mfa_enforced = true WHERE id = $1`, x.org); err != nil {
		t.Fatal(err)
	}
	entry := func(k mfa.Key) kernel.OrganizationAuditEntry { return keyEntry(x, mfa.ActionKeyDelete) }
	if _, err := s.DeleteKeys(ctx, x.org, x.member, []kernel.ULID{a.ID, b.ID}, true, entry); !errors.Is(err, mfa.ErrLastKey) {
		t.Errorf("every key under enforcement = %v", err)
	}
	gone, err := s.DeleteKeys(ctx, x.org, x.member, []kernel.ULID{a.ID}, true, entry)
	if err != nil || len(gone) != 1 || gone[0].ID != a.ID {
		t.Errorf("one of two keys = %+v, %v", gone, err)
	}
	// An admin's deletion of another member's last key is not refused.
	if gone, err := s.DeleteKeys(ctx, x.org, x.member, []kernel.ULID{b.ID}, false, entry); err != nil || len(gone) != 1 {
		t.Errorf("an admin's deletion = %+v, %v", gone, err)
	}
	if n := trail(t, x, mfa.ActionKeyDelete); n != 2 {
		t.Errorf("deletions on the trail = %d", n)
	}
	if _, err := s.DeleteKeys(ctx, kernel.NewOrganizationID(), x.member, nil, false, entry); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("no organization = %v", err)
	}
}

// userSession is a member's live browser session of x.
func userSession(t *testing.T, x seeded, s *pg.Store, actor kernel.PrincipalKind) session.Session {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	_, h := session.NewSecret()
	ss := session.Session{
		ID: kernel.NewULID(), OrganizationID: x.org, Channel: session.ChannelWeb, ActorKind: actor,
		ActorID: x.member.ULID, MemberID: x.member, Login: "member", CreatedAt: now,
		ExpiresAt: now.Add(time.Hour), IdleExpiresAt: now.Add(time.Hour), SecretHash: h,
		ReauthenticatedAt: now,
	}
	if actor == kernel.PrincipalBreakGlass {
		ss.ActorID, ss.MemberID = x.org.ULID, kernel.MemberID{}
	}
	if err := s.CreateSession(t.Context(), ss); err != nil {
		t.Fatal(err)
	}
	return ss
}

// TestAccSecurityKeyChallenges checks a ceremony's challenge: consumed
// once, never after it expired, and deleted once it has ended; and a
// session's recorded assertion.
func TestAccSecurityKeyChallenges(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "umbrella-keys")
	s := x.s
	ss := userSession(t, x, s, kernel.PrincipalUser)
	now := time.Now().UTC().Truncate(time.Microsecond)
	c := mfa.Challenge{
		ID: kernel.NewULID(), OrganizationID: x.org, MemberID: x.member, SessionID: ss.ID,
		Purpose: mfa.PurposeRegistration, Challenge: "challenge-1", CreatedAt: now, ExpiresAt: now.Add(mfa.ChallengeTTL),
	}
	if err := s.CreateChallenge(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsumeChallenge(ctx, kernel.NewOrganizationID(), c.ID); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("another organization's = %v", err)
	}
	got, err := s.ConsumeChallenge(ctx, x.org, c.ID)
	if err != nil || got.Challenge != "challenge-1" || got.SessionID != ss.ID || !got.SignInID.IsZero() ||
		got.Purpose != mfa.PurposeRegistration || got.MemberID != x.member {
		t.Fatalf("consumed %+v, %v", got, err)
	}
	if _, err := s.ConsumeChallenge(ctx, x.org, c.ID); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a second consumption = %v", err)
	}
	expired := c
	expired.ID, expired.ExpiresAt = kernel.NewULID(), now.Add(-time.Second)
	if err := s.CreateChallenge(ctx, expired); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsumeChallenge(ctx, x.org, expired.ID); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("an expired challenge = %v", err)
	}
	if n, err := s.ExpireSignIns(ctx, now.Add(time.Minute)); err != nil || n != 2 {
		t.Errorf("ExpireSignIns = %d, %v; want the two ended challenges", n, err)
	}

	if err := s.AssertSession(ctx, ss.ID, now); err != nil {
		t.Fatal(err)
	}
	if read, err := s.Session(ctx, ss.ID); err != nil || !read.MFAAssertedAt.Equal(now) ||
		!read.ReauthenticatedAt.Equal(ss.ReauthenticatedAt) {
		t.Errorf("an asserted session %+v, %v", read, err)
	}
}

// TestAccSetEnforced checks enforcing MFA: it needs an enabled OIDC or
// SAML provider, and ends every person's session of the organization but
// the caller's, telling each replica.
func TestAccSetEnforced(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "initrode")
	s := x.s.WithSealer(keyring(t, db))
	caller := userSession(t, x, s, kernel.PrincipalUser)
	bob := x
	bob.member = addMember(t, x, "bob", "active")
	member := userSession(t, bob, s, kernel.PrincipalUser)
	breakGlass := userSession(t, x, s, kernel.PrincipalBreakGlass)
	key := x.keySession(time.Now().Add(time.Hour))
	if err := s.CreateSession(ctx, key); err != nil {
		t.Fatal(err)
	}
	e := keyEntry(x, mfa.ActionEnforce)
	if _, err := s.SetEnforced(ctx, x.org, true, caller.ID, e); !errors.Is(err, mfa.ErrNoSSO) {
		t.Errorf("without single sign-on = %v", err)
	}
	signInProvider(t, x, s)
	l := listen(t, db)
	ids, err := s.SetEnforced(ctx, x.org, true, caller.ID, e)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(ids, func(a, b kernel.ULID) int { return bytes.Compare(a[:], b[:]) })
	want := []kernel.ULID{member.ID, breakGlass.ID}
	slices.SortFunc(want, func(a, b kernel.ULID) int { return bytes.Compare(a[:], b[:]) })
	if !slices.Equal(ids, want) {
		t.Errorf("revoked %v, want %v", ids, want)
	}
	for id, live := range map[kernel.ULID]bool{caller.ID: true, member.ID: false, breakGlass.ID: false, key.ID: true} {
		if ss, err := s.Session(ctx, id); err != nil || ss.RevokedAt.IsZero() != live {
			t.Errorf("session %s live = %t, want %t (%v)", id, ss.RevokedAt.IsZero(), live, err)
		}
	}
	if got := messages(t, l); !slices.Contains(got, session.Key(member.ID)) {
		t.Errorf("messages = %v", got)
	}
	if o, err := s.Organization(ctx, x.org); err != nil || !o.MFAEnforced {
		t.Errorf("enforced = %+v, %v", o, err)
	}
	if ids, err := s.SetEnforced(ctx, x.org, false, caller.ID, e); err != nil || len(ids) != 0 {
		t.Errorf("disabling = %v, %v", ids, err)
	}
	if n := trail(t, x, mfa.ActionEnforce); n != 2 {
		t.Errorf("changes on the trail = %d", n)
	}
}

// TestAccHeldSignIn checks a sign-in held for its member's assertion: the
// member and identity are recorded but no session is created, the hold is
// found by its browser alone, completes once, and outlives its request's
// consumption until it expires.
//
// ref: decision 0006 § "Human login"
func TestAccHeldSignIn(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "vandelay")
	s := x.s.WithSealer(keyring(t, db))
	p := signInProvider(t, x, s)
	soon := time.Now().Add(sso.RequestTTL)
	r := signInRequest(x, p, "state-held", "browser-held", soon)
	if err := s.CreateSignInRequest(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsumeSignInRequest(ctx, hash("state-held"), hash("browser-held")); err != nil {
		t.Fatal(err)
	}
	rec := signInRecord(x, p, "dana", "dana-sub")
	rec.Hold, rec.Request = sso.HoldAlways, r.ID
	rec.Session.IPAddress = "192.0.2.7"
	ss, err := s.SignInIdentity(ctx, rec)
	if err != nil || !ss.ID.IsZero() {
		t.Fatalf("a held sign-in = %+v, %v", ss, err)
	}
	dana, status, _ := memberStatus(t, x, "dana")
	if status != "active" {
		t.Errorf("the held member is %s", status)
	}
	if _, err := s.Session(ctx, rec.Session.ID); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a held sign-in created its session: %v", err)
	}
	var sealed []byte
	if err := db.QueryRow(ctx, `SELECT held_id_token_sealed FROM sso_requests WHERE id = $1`, r.ID).
		Scan(&sealed); err != nil || bytes.Contains(sealed, []byte("raw-id-token")) {
		t.Errorf("held_id_token_sealed = %q, %v", sealed, err)
	}
	// The consumed request is held, not ended.
	if _, err := s.ExpireSignIns(ctx, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.HeldSignIn(ctx, hash("other")); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("another browser's = %v", err)
	}
	h, err := s.HeldSignIn(ctx, hash("browser-held"))
	if err != nil || h.Request != r.ID || h.MemberID != dana || h.ProviderID != p.ID || h.ReturnTo != "/stacks" ||
		h.Purpose != sso.PurposeSignIn || h.Signed.Identity.Subject != "dana-sub" || h.Signed.IP != "192.0.2.7" ||
		h.IDToken != "raw-id-token-dana-sub" {
		t.Fatalf("held %+v, %v", h, err)
	}
	if _, err := s.CompleteHeldSignIn(ctx, r.ID, hash("other")); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("another browser's completion = %v", err)
	}
	if done, err := s.CompleteHeldSignIn(ctx, r.ID, hash("browser-held")); err != nil || done.MemberID != dana {
		t.Errorf("completion = %+v, %v", done, err)
	}
	if _, err := s.CompleteHeldSignIn(ctx, r.ID, hash("browser-held")); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a second completion = %v", err)
	}
	// The completing sign-in resolves to the held member.
	if ss, err := s.SignInIdentity(ctx, signInRecord(x, p, "dana", "dana-sub")); err != nil || ss.MemberID != dana {
		t.Errorf("the completing sign-in = %+v, %v", ss, err)
	}

	// A re-authentication holds only for a member with a key.
	again := signInRecord(x, p, "dana", "dana-sub")
	again.Hold, again.Member = sso.HoldIfKeyed, dana
	if ss, err := s.SignInIdentity(ctx, again); err != nil || ss.ID.IsZero() {
		t.Errorf("an unkeyed re-authentication = %+v, %v", ss, err)
	}
	k := keyOf(x, "dana's", "cred-dana")
	k.MemberID = dana
	if err := s.AddKey(ctx, k, keyEntry(x, mfa.ActionKeyCreate)); err != nil {
		t.Fatal(err)
	}
	r2 := signInRequest(x, p, "state-2", "browser-2", soon)
	if err := s.CreateSignInRequest(ctx, r2); err != nil {
		t.Fatal(err)
	}
	again = signInRecord(x, p, "dana", "dana-sub")
	again.Hold, again.Member, again.Request = sso.HoldIfKeyed, dana, r2.ID
	if ss, err := s.SignInIdentity(ctx, again); err != nil || !ss.ID.IsZero() {
		t.Errorf("a keyed re-authentication = %+v, %v", ss, err)
	}
	if h, err := s.HeldSignIn(ctx, hash("browser-2")); err != nil || h.Signed.Member != dana {
		t.Errorf("the held re-authentication = %+v, %v", h, err)
	}
	// A new identity's hold through a link that names no member of it is
	// not held; a hold on a gone request is refused.
	gone := signInRecord(x, p, "erin", "erin-sub")
	gone.Hold, gone.Request = sso.HoldAlways, kernel.NewULID()
	if _, err := s.SignInIdentity(ctx, gone); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a hold on no request = %v", err)
	}
	if n, err := s.ExpireSignIns(ctx, soon.Add(time.Minute)); err != nil || n < 1 {
		t.Errorf("an expired hold = %d, %v", n, err)
	}
	if _, err := s.HeldSignIn(ctx, hash("browser-2")); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("after it expired = %v", err)
	}
}

// TestAccOrganizationSessionLimits checks a session reads its
// organization's idle limit, and a sign-in's markers.
func TestAccOrganizationSessionLimits(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "soylent")
	s := x.s
	if _, err := db.Exec(ctx, `UPDATE organizations SET session_idle_timeout = interval '15 minutes',
		session_max_age = interval '2 hours' WHERE id = $1`, x.org); err != nil {
		t.Fatal(err)
	}
	ss := userSession(t, x, s, kernel.PrincipalUser)
	read, err := s.Session(ctx, ss.ID)
	if err != nil || read.OrganizationIdle != 15*time.Minute || !read.ReauthenticatedAt.Equal(ss.ReauthenticatedAt) ||
		!read.MFAAssertedAt.IsZero() {
		t.Errorf("read %+v, %v", read, err)
	}
	if o, err := s.Organization(ctx, x.org); err != nil || o.SessionMaxAge != 2*time.Hour || o.SessionIdleTimeout != 15*time.Minute {
		t.Errorf("organization %+v, %v", o, err)
	}
	if _, err := db.Exec(ctx, `UPDATE organizations SET session_max_age = interval '0' WHERE id = $1`, x.org); err == nil {
		t.Error("a zero limit was stored")
	}
}

func TestAccSecurityKeysUnavailable(t *testing.T) {
	p := pool(t)
	s := pg.New(p)
	p.Close()
	ctx := context.Background()
	org, m, id := kernel.NewOrganizationID(), kernel.NewMemberID(), kernel.NewULID()
	for name, call := range map[string]func() error{
		"member keys": func() error { _, err := s.MemberKeys(ctx, org, m); return err },
		"keys":        func() error { _, err := s.Keys(ctx, org); return err },
		"add":         func() error { return s.AddKey(ctx, mfa.Key{OrganizationID: org}, kernel.OrganizationAuditEntry{}) },
		"use":         func() error { return s.UseKey(ctx, mfa.Key{OrganizationID: org}, 0, time.Now()) },
		"delete": func() error {
			_, err := s.DeleteKeys(ctx, org, m, nil, false, nil)
			return err
		},
		"create challenge":  func() error { return s.CreateChallenge(ctx, mfa.Challenge{}) },
		"consume challenge": func() error { _, err := s.ConsumeChallenge(ctx, org, id); return err },
		"assert session":    func() error { return s.AssertSession(ctx, id, time.Now()) },
		"set enforced": func() error {
			_, err := s.SetEnforced(ctx, org, true, id, kernel.OrganizationAuditEntry{})
			return err
		},
		"held":     func() error { _, err := s.HeldSignIn(ctx, []byte("x")); return err },
		"complete": func() error { _, err := s.CompleteHeldSignIn(ctx, id, []byte("x")); return err },
	} {
		if err := call(); err == nil || errors.Is(err, port.ErrNotFound) {
			t.Errorf("%s on a closed pool = %v", name, err)
		}
	}
}

// TestAccSecurityKeysFailInTransaction checks that a statement failing
// after its transaction has begun aborts the change with an error, for
// each store method that writes keys or enforcement. Renaming a table in
// the test's own database makes each statement on it fail.
func TestAccSecurityKeysFailInTransaction(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "initech")
	signInProvider(t, x, x.s.WithSealer(keyring(t, db)))
	rename := func(from, to string) {
		t.Helper()
		if _, err := db.Exec(ctx, `ALTER TABLE `+from+` RENAME TO `+to); err != nil {
			t.Fatal(err)
		}
	}
	e := keyEntry(x, mfa.ActionEnforce)
	enforce := func(on bool) error { _, err := x.s.SetEnforced(ctx, x.org, on, kernel.NewULID(), e); return err }
	failed := func(name string, err error) {
		t.Helper()
		if err == nil || errors.Is(err, port.ErrNotFound) || errors.Is(err, mfa.ErrNoSSO) {
			t.Errorf("%s with its table gone = %v", name, err)
		}
	}
	rename("security_keys", "security_keys_gone")
	rename("identity_providers", "identity_providers_gone")
	for name, call := range map[string]func() error{
		"add": func() error {
			return x.s.AddKey(ctx, mfa.Key{ID: kernel.NewULID(), OrganizationID: x.org, MemberID: x.member}, e)
		},
		"delete": func() error {
			_, err := x.s.DeleteKeys(ctx, x.org, x.member, []kernel.ULID{kernel.NewULID()}, true,
				func(mfa.Key) kernel.OrganizationAuditEntry { return e })
			return err
		},
		"enforce": func() error { return enforce(true) },
	} {
		failed(name, call())
	}
	rename("identity_providers_gone", "identity_providers")
	rename("sessions", "sessions_gone")
	failed("enforce revoking sessions", enforce(true))
	if o, err := x.s.Organization(ctx, x.org); err != nil || o.MFAEnforced {
		t.Errorf("a failed enforcement changed the organization: %+v, %v", o, err)
	}
	rename("organizations", "organizations_gone")
	failed("enforce locking the organization", enforce(false))
}
