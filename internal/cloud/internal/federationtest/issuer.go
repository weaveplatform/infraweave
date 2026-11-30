package federationtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/go-chi/chi/v5"
	jose "github.com/go-jose/go-jose/v4"
)

// Issuer is an OpenID Provider that publishes one ES256 key, served on a
// loopback port: URL is its issuer identifier.
type Issuer struct {
	URL string

	key *ecdsa.PrivateKey
	srv *httptest.Server
}

// NewIssuer starts an issuer with a fresh key; Close stops it.
func NewIssuer() *Issuer {
	is := &Issuer{key: NewKey()}
	r := chi.NewRouter()
	r.Get("/.well-known/openid-configuration", is.discovery)
	r.Get("/jwks", is.jwks)
	is.srv = httptest.NewServer(r)
	is.URL = is.srv.URL
	return is
}

// NewKey is a fresh P-256 key, for an issuer or a token it did not sign.
func NewKey() *ecdsa.PrivateKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err) // crypto/rand does not fail
	}
	return k
}

// Close stops the issuer.
func (is *Issuer) Close() { is.srv.Close() }

func (is *Issuer) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{
		"issuer": is.URL, "jwks_uri": is.URL + "/jwks", "response_types_supported": []string{"id_token"},
		"subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": []string{"ES256"},
	})
}

func (is *Issuer) jwks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
		Key: is.key.Public(), KeyID: "issuer", Algorithm: "ES256", Use: "sig",
	}}})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v) // the client gone mid-answer is its own failure
}

// Token is claims with the issuer's iss and an hour's iat, nbf and exp
// around now; claims overrides each of them.
func (is *Issuer) Token(claims map[string]any) map[string]any {
	now := time.Now().Unix()
	out := map[string]any{"iss": is.URL, "iat": now, "nbf": now, "exp": now + 3600}
	for k, v := range claims {
		out[k] = v
	}
	return out
}

// Sign is claims signed ES256 with the issuer's key.
func (is *Issuer) Sign(claims map[string]any) string { return SignWith(is.key, claims) }

// SignWith is claims signed ES256 with key, as kid "issuer".
func SignWith(key *ecdsa.PrivateKey, claims map[string]any) string {
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "issuer"))
	if err != nil {
		panic(err) // a P-256 key always makes an ES256 signer
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		panic(err) // a test's claims are JSON values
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
