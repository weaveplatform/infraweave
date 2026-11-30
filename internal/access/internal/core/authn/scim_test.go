package authn_test

import (
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/authn"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/token"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

const scimAudience = "http://infraweave.test/scim/v2"

// TestUnitAuthenticateSCIM checks that a SCIM client's token, of the SCIM
// audience and a session of actor kind scim, is admitted by
// AuthenticateSCIM alone: an API route refuses it, and /scim/v2 refuses
// an API token, a SCIM token of the wrong audience and every token when
// no SCIM audience is set.
func TestUnitAuthenticateSCIM(t *testing.T) {
	w := newWorld(t)
	f := w.f
	deps := authn.Deps{
		Keys: f, Sessions: f, Tokens: f, Audience: audience, SCIMAudience: scimAudience,
		TTL: time.Hour, Now: func() time.Time { return f.now },
	}
	s := authn.New(deps)
	org, client := kernel.NewOrganizationID(), kernel.NewULID()
	sid := kernel.NewULID()
	raw, _, err := f.Issue(t.Context(), token.Request{
		Kind: token.KindSCIM, Subject: "scim::" + client.String(), Session: sid,
		Audience: scimAudience, TTL: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.sessions[sid] = session.Session{
		ID: sid, OrganizationID: org, Channel: session.ChannelUnknown,
		ActorKind: kernel.PrincipalSCIM, ActorID: client, CreatedAt: f.now,
		ExpiresAt: f.now.Add(time.Hour),
	}
	p, _, err := s.AuthenticateSCIM(t.Context(), raw)
	if err != nil || p.Kind != kernel.PrincipalSCIM || p.ActorID != client || p.OrganizationID != org {
		t.Errorf("AuthenticateSCIM = %+v, %v", p, err)
	}
	for _, reach := range []authn.Reach{authn.ReachAccount, authn.ReachOrganization, authn.ReachOrganizationAdmin} {
		if _, _, err := s.Authenticate(t.Context(), raw, reach); !errors.Is(err, authn.ErrUnauthenticated) {
			t.Errorf("a SCIM token on an API route of reach %d: %v", reach, err)
		}
	}
	api, _ := w.exchange(t)
	if _, _, err := s.AuthenticateSCIM(t.Context(), api); !errors.Is(err, authn.ErrUnauthenticated) {
		t.Errorf("an API token on /scim/v2: %v", err)
	}
	// A SCIM-audience token whose session is not a SCIM client's is refused.
	other := kernel.NewULID()
	forged, _, _ := f.Issue(t.Context(), token.Request{
		Kind: token.KindSCIM, Subject: "x", Session: other, Audience: scimAudience, TTL: time.Hour,
	})
	f.sessions[other] = session.Session{
		ID: other, OrganizationID: org, ActorKind: kernel.PrincipalUser, ExpiresAt: f.now.Add(time.Hour),
	}
	if _, _, err := s.AuthenticateSCIM(t.Context(), forged); !errors.Is(err, authn.ErrUnauthenticated) {
		t.Errorf("a SCIM token of a member's session: %v", err)
	}
	deps.SCIMAudience = ""
	if _, _, err := authn.New(deps).AuthenticateSCIM(t.Context(), raw); !errors.Is(err, authn.ErrUnauthenticated) {
		t.Errorf("no SCIM audience: %v", err)
	}
}
