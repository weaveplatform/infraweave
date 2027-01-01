package session

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

var t0 = time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)

func TestUnitLive(t *testing.T) {
	s := Session{ExpiresAt: t0.Add(time.Hour)}
	if !s.Live(t0) || s.Live(t0.Add(time.Hour)) {
		t.Error("the absolute end is wrong")
	}
	s.IdleExpiresAt = t0.Add(time.Minute)
	if s.Live(t0.Add(time.Minute)) {
		t.Error("an idle session is live")
	}
	s.IdleExpiresAt, s.RevokedAt = time.Time{}, t0
	if s.Live(t0) {
		t.Error("a revoked session is live")
	}
}

func TestUnitPrincipal(t *testing.T) {
	s := Session{
		ID:        kernel.NewULID(),
		ActorKind: kernel.PrincipalAPIKey,
		ActorID:   kernel.NewULID(),
		AccountID: kernel.NewAccountID(),
		Channel:   ChannelUnknown,
		Login:     "k",
		Teams:     []string{"ops"},
	}
	p := s.Principal()
	if p.SessionID != s.ID || p.Kind != kernel.PrincipalAPIKey || p.ActorID != s.ActorID ||
		p.AccountID != s.AccountID || p.Channel != "UNKNOWN" || p.Login != "k" || p.Teams[0] != "ops" {
		t.Errorf("Principal = %+v", p)
	}
}

func TestUnitKey(t *testing.T) {
	id := kernel.NewULID()
	if got, ok := ParseKey(Key(id)); !ok || got != id {
		t.Errorf("ParseKey(Key) = %v, %v", got, ok)
	}
	for _, m := range []string{"api_disabled_callers", "session:nope", ""} {
		if _, ok := ParseKey(m); ok {
			t.Errorf("ParseKey(%q) succeeded", m)
		}
	}
}

// clock is virtual time.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func TestUnitCache(t *testing.T) {
	c := &clock{t: t0}
	id := kernel.NewULID()
	reads, revoked := 0, false
	errDown := errors.New("down")
	var fail bool
	cache := NewCache(func(_ context.Context, got kernel.ULID) (Session, error) {
		reads++
		if fail {
			return Session{}, errDown
		}
		s := Session{ID: got, ExpiresAt: t0.Add(24 * time.Hour)}
		if revoked {
			s.RevokedAt = c.t
		}
		return s, nil
	}, c.now)
	ctx := context.Background()
	get := func() Session {
		t.Helper()
		s, err := cache.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	get()
	get()
	if reads != 1 {
		t.Fatalf("%d reads, want 1", reads)
	}
	// A revocation whose message is lost shows within CacheTTL.
	revoked = true
	c.t = c.t.Add(CacheTTL - time.Second)
	if !get().Live(c.t) {
		t.Error("the cache reread before CacheTTL")
	}
	c.t = c.t.Add(time.Second)
	if get().Live(c.t) {
		t.Error("a revoked session is live after CacheTTL")
	}

	// A message drops the session at once.
	revoked = false
	get()
	n := reads
	cache.Drop(id)
	get()
	if reads != n+1 {
		t.Error("Drop did not force a read")
	}
	cache.Flush()
	get()
	if reads != n+2 {
		t.Error("Flush did not force a read")
	}

	// A failed read is not cached.
	cache.Flush()
	fail = true
	if _, err := cache.Get(ctx, id); !errors.Is(err, errDown) {
		t.Fatalf("Get = %v", err)
	}
	fail = false
	get()
}

func TestUnitCacheSweep(t *testing.T) {
	c := &clock{t: t0}
	cache := NewCache(func(_ context.Context, id kernel.ULID) (Session, error) {
		return Session{ID: id}, nil
	}, c.now)
	for range sweepAt {
		if _, err := cache.Get(context.Background(), kernel.NewULID()); err != nil {
			t.Fatal(err)
		}
	}
	c.t = c.t.Add(CacheTTL)
	if _, err := cache.Get(context.Background(), kernel.NewULID()); err != nil {
		t.Fatal(err)
	}
	if n := len(cache.entries); n != 1 {
		t.Errorf("%d entries after the sweep, want 1", n)
	}
}

func TestUnitSecret(t *testing.T) {
	a, ha := NewSecret()
	b, _ := NewSecret()
	if len(a) != 43 || a == b || strings.ContainsAny(a, "+/=") {
		t.Errorf("secrets %q and %q, want 32 random bytes in unpadded base64url", a, b)
	}
	if want := sha256.Sum256([]byte(a)); string(ha) != string(want[:]) ||
		string(HashSecret(a)) != string(ha) {
		t.Errorf("hash = %x, want the secret's SHA-256", ha)
	}
}

func TestUnitSessionIdle(t *testing.T) {
	if got := (Session{}).Idle(time.Hour); got != time.Hour {
		t.Errorf("no organization limit = %v", got)
	}
	if got := (Session{OrganizationIdle: 10 * time.Minute}).Idle(time.Hour); got != 10*time.Minute {
		t.Errorf("a shorter organization limit = %v", got)
	}
	if got := (Session{OrganizationIdle: 2 * time.Hour}).Idle(time.Hour); got != time.Hour {
		t.Errorf("a longer organization limit = %v", got)
	}
}

func TestUnitPrincipalNamesItsSource(t *testing.T) {
	id := kernel.NewULID()
	for _, tc := range []struct {
		s    Session
		want string
	}{
		{Session{ActorKind: kernel.PrincipalUser, Login: "octo", IdentitySource: "github"}, "github::octo"},
		{Session{ActorKind: kernel.PrincipalAPIKey, ActorID: id, Login: "ci"}, "api::" + id.String()},
		{Session{ActorKind: kernel.PrincipalOrganization, Login: "key"}, "organization::key"},
		{Session{ActorKind: kernel.PrincipalBreakGlass, Login: "root"}, "break-glass::root"},
		{Session{ActorKind: kernel.PrincipalOperator, Login: "ops"}, "operator::ops"},
		{Session{ActorKind: kernel.PrincipalSCIM, Login: "client"}, "scim::client"},
		{Session{ActorKind: kernel.PrincipalRun, ActorID: id, Login: "run"}, "::"},
	} {
		if p := tc.s.Principal(); p.Source+"::"+p.Identity != tc.want {
			t.Errorf("a %s is %s::%s, want %s", p.Kind, p.Source, p.Identity, tc.want)
		}
	}
}
