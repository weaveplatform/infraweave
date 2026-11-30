package oauth_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/oauth"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/scim"
)

var errGrant = errors.New("store down")

// confidential is a SCIM client's grant: "c1" with "s1" earns "tok".
type confidential struct{ ip string }

func (c *confidential) Grant(_ context.Context, id, secret, ip string) (string, time.Duration, error) {
	c.ip = ip
	switch {
	case id == "down":
		return "", 0, errGrant
	case id != "c1" || secret != "s1":
		return "", 0, scim.ErrInvalidClient
	}
	return "tok", time.Hour, nil
}

// TestUnitOAuthClientCredentials checks the client-credentials grant: a
// SCIM client's ID and secret earn its token with no refresh token, a
// missing or wrong credential is invalid_client, a server with no SCIM
// clients does not support the grant, and the metadata advertises it and
// the confidential client methods only when it is served.
func TestUnitOAuthClientCredentials(t *testing.T) {
	ctx := t.Context()
	c := &confidential{}
	svc := oauth.NewService(oauth.Deps{Confidential: c, PublicURL: public, Now: time.Now})
	m := svc.Metadata()
	if !slices.Contains(m.GrantTypesSupported, oauth.GrantClientCredentials) ||
		!slices.Equal(m.TokenEndpointAuthMethodsSupported, []string{"none", "client_secret_basic", "client_secret_post"}) {
		t.Errorf("metadata = %+v", m)
	}
	tok, err := svc.Token(ctx, oauth.TokenParams{
		GrantType: oauth.GrantClientCredentials, ClientID: "c1", ClientSecret: "s1",
	}, "192.0.2.9")
	if err != nil || tok.AccessToken != "tok" || tok.TokenType != "Bearer" || tok.ExpiresIn != 3600 ||
		tok.RefreshToken != "" || c.ip != "192.0.2.9" {
		t.Errorf("Token = %+v, %v", tok, err)
	}
	for name, p := range map[string]oauth.TokenParams{
		"no secret":    {ClientID: "c1"},
		"no client":    {ClientSecret: "s1"},
		"wrong secret": {ClientID: "c1", ClientSecret: "s2"},
	} {
		p.GrantType = oauth.GrantClientCredentials
		_, err := svc.Token(ctx, p, "")
		isCode(t, name, err, oauth.CodeInvalidClient)
	}
	if _, err := svc.Token(ctx, oauth.TokenParams{
		GrantType: oauth.GrantClientCredentials, ClientID: "down", ClientSecret: "s1",
	}, ""); !errors.Is(err, errGrant) {
		t.Errorf("a failing grant: %v", err)
	}
	public := oauth.NewService(oauth.Deps{PublicURL: public, Now: time.Now})
	_, err = public.Token(ctx, oauth.TokenParams{
		GrantType: oauth.GrantClientCredentials, ClientID: "c1", ClientSecret: "s1",
	}, "")
	isCode(t, "no SCIM clients", err, oauth.CodeUnsupportedGrantType)
	if m := public.Metadata(); slices.Contains(m.GrantTypesSupported, oauth.GrantClientCredentials) {
		t.Errorf("metadata without SCIM clients = %+v", m)
	}
}
