package federation

import (
	"fmt"
	"strings"
	"time"
)

// PlatformSubject is the sub of the server's own assertion. It holds a
// ".", which no run's subject can: a template's own characters are
// letters, digits and "-_:/|", and its placeholders render slugs, ULIDs,
// run types and scopes, none of which holds one. So a relying party that
// trusts the platform's issuer with this subject admits no run's token,
// even one whose stack adds the assertion's audience, and a trust of a
// run's subject admits no assertion of the server's.
const PlatformSubject = "infraweave.server"

// PlatformTTL is how long the server's own assertion lives: one sign-in
// presents it at once, and Entra ID refuses an assertion past its exp.
const PlatformTTL = 5 * time.Minute

// Assertion is the claim set of the server's own assertion: the
// platform's issuer, PlatformSubject, the one audience a relying party
// names, and a jti, with NumericDates in whole seconds.
type Assertion struct {
	Issuer    string `json:"iss"`
	Subject   string `json:"sub"`
	Audience  string `json:"aud"`
	Expiry    int64  `json:"exp"`
	IssuedAt  int64  `json:"iat"`
	NotBefore int64  `json:"nbf"`
	ID        string `json:"jti"`
}

// Expires is the assertion's exp as a time.
func (a Assertion) Expires() time.Time { return time.Unix(a.Expiry, 0).UTC() }

// NewAssertion is the server's own assertion for audience, issued by
// issuer at now with the jti id. An empty issuer, audience or id is
// ErrNoToken, as is an audience with a space, which a relying party
// could read as more than one.
func NewAssertion(issuer, audience, id string, now time.Time) (Assertion, error) {
	if issuer == "" || audience == "" || id == "" || strings.ContainsAny(audience, " \t\n") {
		return Assertion{}, fmt.Errorf("%w: a platform assertion needs an issuer, one audience and a jti", ErrNoToken)
	}
	return Assertion{
		Issuer: issuer, Subject: PlatformSubject, Audience: audience, ID: id,
		IssuedAt: now.Unix(), NotBefore: now.Unix(), Expiry: now.Add(PlatformTTL).Unix(),
	}, nil
}
