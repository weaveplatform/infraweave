package authn_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/authn"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/federation"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/token"
)

// assertionSigner records the platform assertions it signs and answers a
// fixed token, or err.
type assertionSigner struct {
	claims []federation.Assertion
	err    error
}

func (s *assertionSigner) Sign(_ context.Context, claims any) (string, error) {
	s.claims = append(s.claims, claims.(federation.Assertion))
	return "asserted", s.err
}

// TestUnitPlatformAssertion checks that the server's own assertion
// carries the platform's issuer, the platform's subject, the audience
// asked for and a fresh jti, and that a missing signer, an empty
// audience and a failed signing are refused.
func TestUnitPlatformAssertion(t *testing.T) {
	ctx := t.Context()
	sg := &assertionSigner{}
	f := newWorld(t).f
	s := authn.New(authn.Deps{
		Sessions: f, Tokens: f, Accounts: f, Federation: sg,
		FederationIssuer: "https://infraweave.example.com", Now: func() time.Time { return t0 },
	})
	tok, err := s.PlatformAssertion(ctx, "api://AzureADTokenExchange")
	if err != nil || tok.Raw != "asserted" || !tok.Expires.Equal(t0.Add(federation.PlatformTTL)) {
		t.Fatalf("assertion = %+v, %v", tok, err)
	}
	if _, err := s.PlatformAssertion(ctx, "api://AzureADTokenExchange"); err != nil {
		t.Fatal(err)
	}
	c := sg.claims[0]
	if c.Issuer != "https://infraweave.example.com" || c.Subject != federation.PlatformSubject ||
		c.Audience != "api://AzureADTokenExchange" || c.ID == "" || c.ID == sg.claims[1].ID {
		t.Fatalf("claims = %+v", sg.claims)
	}
	if _, err := s.PlatformAssertion(ctx, ""); !errors.Is(err, token.ErrRequest) {
		t.Errorf("empty audience = %v", err)
	}
	sg.err = errors.New("kms down")
	if _, err := s.PlatformAssertion(ctx, "api://AzureADTokenExchange"); !errors.Is(err, sg.err) {
		t.Errorf("failed signing = %v", err)
	}
	if _, err := newWorld(t).s.PlatformAssertion(ctx, "api://AzureADTokenExchange"); err == nil {
		t.Error("a service with no signer signed a platform assertion")
	}
}
