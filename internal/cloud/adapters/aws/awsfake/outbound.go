package awsfake

import (
	"cmp"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	jose "github.com/go-jose/go-jose/v4"
)

// The bounds STS puts on a web identity token it issues: its lifetime,
// from a minute to an hour and five minutes when the request names
// none, and its audiences, at least one and at most ten.
const (
	minWebToken     = time.Minute
	maxWebToken     = time.Hour
	defaultWebToken = 5 * time.Minute
	maxAudiences    = 10
)

// outboundPrefix is the path the fake serves each account's outbound
// issuer under, outboundPrefix/<account>.
const outboundPrefix = "/outbound/"

// outboundClaims is the namespace of the claims STS adds about the
// principal a web identity token names.
const outboundClaims = "https://sts.amazonaws.com/"

// outboundKeys are the keys an account's issuer signs with, one per
// algorithm GetWebIdentityToken takes: RS256 and ES384.
type outboundKeys struct {
	rsa *rsa.PrivateKey
	ec  *ecdsa.PrivateKey
}

func newOutboundKeys() outboundKeys {
	r, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err) // crypto/rand does not fail
	}
	e, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		panic(err) // as above
	}
	return outboundKeys{rsa: r, ec: e}
}

// key is the private key alg signs with, and its kid.
func (k outboundKeys) key(alg string) (crypto.Signer, string) {
	if alg == string(jose.ES384) {
		return k.ec, "es384"
	}
	return k.rsa, "rs256"
}

// EnableOutboundFederation turns on account's outbound identity
// federation, as iam:EnableOutboundWebIdentityFederation does, under the
// issuer base/outbound/<account>, where base is the URL the fake is
// served at, and answers that issuer. Its first call makes the fake's
// signing keys.
func (f *Fake) EnableOutboundFederation(account, base string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.outboundKeys.rsa == nil {
		f.outboundKeys = newOutboundKeys()
	}
	issuer := strings.TrimSuffix(base, "/") + outboundPrefix + account
	f.outbound[account] = issuer
	return issuer
}

// outboundIssuer is account's issuer, or "" while its federation is off.
func (f *Fake) outboundIssuer(account string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.outbound[account]
}

// outboundRoutes serves each enabled account's discovery document and
// JWKS, and 404 for any other account.
func (f *Fake) outboundRoutes(r chi.Router) {
	r.Get(outboundPrefix+"{account}/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		iss := f.outboundIssuer(chi.URLParam(r, "account"))
		if iss == "" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{
			"issuer": iss, "jwks_uri": iss + "/jwks", "response_types_supported": []string{"id_token"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{string(jose.RS256), string(jose.ES384)},
		})
	})
	r.Get(outboundPrefix+"{account}/jwks", func(w http.ResponseWriter, r *http.Request) {
		if f.outboundIssuer(chi.URLParam(r, "account")) == "" {
			http.NotFound(w, r)
			return
		}
		f.mu.Lock()
		keys := f.outboundKeys
		f.mu.Unlock()
		set := jose.JSONWebKeySet{}
		for _, alg := range []jose.SignatureAlgorithm{jose.RS256, jose.ES384} {
			k, kid := keys.key(string(alg))
			set.Keys = append(set.Keys, jose.JSONWebKey{Key: k.Public(), KeyID: kid, Algorithm: string(alg), Use: "sig"})
		}
		writeJSON(w, set)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v) // the client gone mid-answer is its own failure
}

// audiences are the request's Audience.member.N, in order.
func audiences(r *http.Request) []string {
	var out []string
	for i := 1; r.Form.Has("Audience.member." + strconv.Itoa(i)); i++ {
		out = append(out, r.Form.Get("Audience.member."+strconv.Itoa(i)))
	}
	return out
}

// getWebIdentityToken answers GetWebIdentityToken as STS does: a JWT of
// the signed caller, whose sub is its role's ARN for a role's session
// and its own ARN otherwise, under its account's outbound issuer, with
// the audiences, algorithm and lifetime the request names.
func (f *Fake) getWebIdentityToken(w http.ResponseWriter, r *http.Request, c *Call) (int, string) {
	f.mu.Lock()
	who, known := f.callers[c.AccessKeyID]
	f.mu.Unlock()
	if !known {
		return invalidToken(w)
	}
	c.Audiences = audiences(r)
	alg := r.Form.Get("SigningAlgorithm")
	lifetime := defaultWebToken
	if r.Form.Has("DurationSeconds") {
		lifetime = c.Duration
	}
	var msg string
	switch {
	case len(c.Audiences) == 0 || len(c.Audiences) > maxAudiences:
		msg = "1 validation error detected: Value at 'audience' failed to satisfy constraint: " +
			"Member must have length between 1 and 10"
	case alg != string(jose.RS256) && alg != string(jose.ES384):
		msg = "1 validation error detected: Value '" + alg + "' at 'signingAlgorithm' failed to satisfy constraint: " +
			"Member must satisfy enum value set: [RS256, ES384]"
	case lifetime < minWebToken || lifetime > maxWebToken:
		msg = "1 validation error detected: Value at 'durationSeconds' failed to satisfy constraint: " +
			"Member must have value between 60 and 3600"
	}
	if msg != "" {
		writeError(w, http.StatusBadRequest, "ValidationError", msg)
		return http.StatusBadRequest, "ValidationError"
	}
	issuer := f.outboundIssuer(who.account)
	if issuer == "" {
		const code = "OutboundWebIdentityFederationDisabledException"
		writeError(w, http.StatusForbidden, code, "Outbound web identity federation is not enabled for this account.")
		return http.StatusForbidden, code
	}
	sub := cmp.Or(who.role, who.arn)
	now := time.Now().UTC()
	claims := map[string]any{
		"iss": issuer, "sub": sub, "iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(lifetime).Unix(),
		"jti": requestID(),
		outboundClaims: map[string]any{
			"aws_account": who.account, "principal_id": sub, "source_region": cmp.Or(c.Region, "us-east-1"),
		},
	}
	if len(c.Audiences) == 1 {
		claims["aud"] = c.Audiences[0]
	} else {
		claims["aud"] = slices.Clone(c.Audiences)
	}
	f.mu.Lock()
	key, kid := f.outboundKeys.key(alg)
	f.mu.Unlock()
	c.Issued.WebIdentityToken = sign(key, kid, jose.SignatureAlgorithm(alg), claims)
	writeResult(w, "GetWebIdentityToken", element("WebIdentityToken", c.Issued.WebIdentityToken)+
		element("Expiration", now.Add(lifetime).Format(time.RFC3339)))
	return http.StatusOK, ""
}

// sign is claims signed with key by alg, as kid.
func sign(key crypto.Signer, kid string, alg jose.SignatureAlgorithm, claims map[string]any) string {
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", kid))
	if err != nil {
		panic(err) // each key matches its algorithm
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		panic(err) // strings and numbers always encode
	}
	jws, err := s.Sign(payload)
	if err != nil {
		panic(err) // signing with an in-memory key does not fail
	}
	out, err := jws.CompactSerialize()
	if err != nil {
		panic(err) // a JWS of one signature always serializes compactly
	}
	return out
}
