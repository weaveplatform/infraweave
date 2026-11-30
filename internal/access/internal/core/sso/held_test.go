package sso_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/organization"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

func TestUnitHoldOf(t *testing.T) {
	on := organization.Organization{MFAEnforced: true}
	for _, c := range []struct {
		org     organization.Organization
		purpose sso.Purpose
		want    sso.Hold
	}{
		{on, sso.PurposeSignIn, sso.HoldAlways},
		{on, sso.PurposeEnable, sso.HoldAlways},
		{organization.Organization{}, sso.PurposeSignIn, sso.HoldNever},
		{organization.Organization{}, sso.PurposeEnable, sso.HoldNever},
		{organization.Organization{}, sso.PurposeReauthenticate, sso.HoldIfKeyed},
		{organization.Organization{}, sso.PurposeLink, sso.HoldIfKeyed},
	} {
		if got := sso.HoldOf(c.org, c.purpose); got != c.want {
			t.Errorf("HoldOf(%t, %s) = %v, want %v", c.org.MFAEnforced, c.purpose, got, c.want)
		}
	}
}

// TestUnitSignInHeld checks a sign-in an organization's MFA enforcement
// holds: the callback answers no session, the held sign-in is the
// browser's, and its completion signs the identity in with the assertion
// recorded, once.
func TestUnitSignInHeld(t *testing.T) {
	ctx := context.Background()
	w := newSignInWorld(t)
	w.st.org.MFAEnforced = true
	w.st.org.SessionMaxAge, w.st.org.SessionIdleTimeout = 2*time.Hour, 30*time.Minute
	q, cookie := w.started(t, sso.Start{ReturnTo: "/stacks"})
	in, err := w.svc.Callback(ctx, sso.Callback{State: q.Get("state"), Code: "c", Cookie: cookie, IP: "192.0.2.1"})
	if err != nil || !in.Held || in.Secret != "" || in.ReturnTo != "/stacks" {
		t.Fatalf("a held callback = %+v, %v", in, err)
	}
	if rec := w.st.recs[0]; rec.Hold != sso.HoldAlways || rec.Request != w.st.reqs[0].ID {
		t.Errorf("held record %+v", rec)
	}
	if _, err := w.svc.Held(ctx, ""); !errors.Is(err, sso.ErrRequest) {
		t.Errorf("no cookie = %v", err)
	}
	if _, err := w.svc.Held(ctx, "other"); !errors.Is(err, sso.ErrRequest) {
		t.Errorf("another browser = %v", err)
	}
	h, err := w.svc.Held(ctx, cookie)
	if err != nil || h.Request != w.st.reqs[0].ID || h.Signed.Identity.Subject != "alice-sub" || h.Signed.IP != "192.0.2.1" {
		t.Fatalf("held = %+v, %v", h, err)
	}
	asserted := t0.Add(time.Minute)
	if _, err := w.svc.Complete(ctx, h.Request, "other", asserted); !errors.Is(err, sso.ErrRequest) {
		t.Errorf("another browser's completion = %v", err)
	}
	done, err := w.svc.Complete(ctx, h.Request, cookie, asserted)
	if err != nil || done.Held || done.Secret == "" || done.ReturnTo != "/stacks" {
		t.Fatalf("completion = %+v, %v", done, err)
	}
	ss := done.Session
	if !ss.MFAAssertedAt.Equal(asserted) || !ss.ReauthenticatedAt.IsZero() || ss.IPAddress != "192.0.2.1" ||
		!ss.ExpiresAt.Equal(t0.Add(2*time.Hour)) || !ss.IdleExpiresAt.Equal(t0.Add(30*time.Minute)) {
		t.Errorf("completed session %+v", ss)
	}
	if rec := w.st.recs[1]; rec.Hold != sso.HoldNever || rec.IDToken != "raw-id-token" {
		t.Errorf("completion's record %+v", rec)
	}
	if _, err := w.svc.Complete(ctx, h.Request, cookie, asserted); !errors.Is(err, sso.ErrRequest) {
		t.Errorf("a second completion = %v", err)
	}
}

// TestUnitSignInHeldFresh checks that a re-authentication holds only for
// a member with a key, keeps the member it re-authenticates through the
// hold, and marks its session re-authenticated.
func TestUnitSignInHeldFresh(t *testing.T) {
	ctx := context.Background()
	w := newSignInWorld(t)
	member := w.principal(kernel.PrincipalUser, kernel.NewMemberID())
	q, cookie := w.started(t, sso.Start{Purpose: "reauthenticate", By: member})
	in, err := w.svc.Callback(ctx, sso.Callback{State: q.Get("state"), Cookie: cookie, By: member})
	if err != nil || in.Held || !in.Session.ReauthenticatedAt.Equal(t0) || !in.Session.MFAAssertedAt.IsZero() {
		t.Fatalf("an unkeyed re-authentication = %+v, %v", in, err)
	}
	w.st.keyed = true
	q, cookie = w.started(t, sso.Start{Purpose: "reauthenticate", By: member})
	in, err = w.svc.Callback(ctx, sso.Callback{State: q.Get("state"), Cookie: cookie, By: member})
	if err != nil || !in.Held {
		t.Fatalf("a keyed re-authentication = %+v, %v", in, err)
	}
	h, err := w.svc.Held(ctx, cookie)
	if err != nil || h.Signed.Member != member.MemberID || h.Purpose != sso.PurposeReauthenticate {
		t.Fatalf("held = %+v, %v", h, err)
	}
	done, err := w.svc.Complete(ctx, h.Request, cookie, t0)
	if err != nil || !done.Session.ReauthenticatedAt.Equal(t0) || !done.Session.MFAAssertedAt.Equal(t0) {
		t.Fatalf("completion = %+v, %v", done, err)
	}
	if rec := w.st.recs[len(w.st.recs)-1]; rec.Member != member.MemberID {
		t.Errorf("completion re-authenticates %s, want %s", rec.Member, member.MemberID)
	}

	link := kernel.NewULID()
	q, cookie = w.started(t, sso.Start{Purpose: "link", Link: link})
	if in, err := w.svc.Callback(ctx, sso.Callback{State: q.Get("state"), Cookie: cookie, By: member}); err != nil || !in.Held {
		t.Fatalf("a keyed link = %+v, %v", in, err)
	}
	h, _ = w.svc.Held(ctx, cookie)
	if _, err := w.svc.Complete(ctx, h.Request, cookie, t0); err != nil {
		t.Fatal(err)
	}
	if rec := w.st.recs[len(w.st.recs)-1]; rec.Link != link || rec.Prover != member.MemberID {
		t.Errorf("a link's completion = %+v", rec)
	}
}

func TestUnitSignInHeldRefusals(t *testing.T) {
	ctx := context.Background()
	w := newSignInWorld(t)
	w.st.org.MFAEnforced = true
	q, cookie := w.started(t, sso.Start{})
	if _, err := w.svc.Callback(ctx, sso.Callback{State: q.Get("state"), Cookie: cookie}); err != nil {
		t.Fatal(err)
	}
	h, err := w.svc.Held(ctx, cookie)
	if err != nil {
		t.Fatal(err)
	}
	w.st.fail = "HeldSignIn"
	if _, err := w.svc.Held(ctx, cookie); !errors.Is(err, errDown) {
		t.Errorf("an unreadable hold = %v", err)
	}
	w.st.fail = "CompleteHeldSignIn"
	if _, err := w.svc.Complete(ctx, h.Request, cookie, t0); !errors.Is(err, errDown) {
		t.Errorf("an unwritable completion = %v", err)
	}
	w.st.fail = "Organization"
	if _, err := w.svc.Complete(ctx, h.Request, cookie, t0); !errors.Is(err, errDown) {
		t.Errorf("an unreadable organization = %v", err)
	}
	w.st.fail = ""

	q, cookie = w.started(t, sso.Start{})
	if _, err := w.svc.Callback(ctx, sso.Callback{State: q.Get("state"), Cookie: cookie}); err != nil {
		t.Fatal(err)
	}
	h, _ = w.svc.Held(ctx, cookie)
	w.st.ps = nil
	if _, err := w.svc.Complete(ctx, h.Request, cookie, t0); !errors.Is(err, sso.ErrNotOffered) {
		t.Errorf("a gone provider = %v", err)
	}

	w = newSignInWorld(t)
	w.st.fail = "Organization"
	q, cookie = w.started(t, sso.Start{})
	if _, err := w.svc.Callback(ctx, sso.Callback{State: q.Get("state"), Cookie: cookie}); !errors.Is(err, errDown) {
		t.Errorf("a callback's unreadable organization = %v", err)
	}
}
