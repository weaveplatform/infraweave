package federationtest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

// The classes of a token a Verifier refuses.
var (
	// ErrMalformed is a token that is not a compact JWS of a JSON object.
	ErrMalformed = errors.New("the token is not a JWT")
	// ErrUnknown is a token whose issuer could not be discovered.
	ErrUnknown = errors.New("the issuer could not be discovered")
	// ErrUnverified is a token whose signature, alg, iss or nbf fails.
	ErrUnverified = errors.New("the token failed verification")
	// ErrExpired is a token whose exp has passed.
	ErrExpired = errors.New("the token has expired")
)

// Claims are a token's claims as JSON decodes them; Audiences reads aud,
// which a token carries as a string or a list.
type Claims map[string]any

// String is the claim name when it is a string, and "" otherwise.
func (c Claims) String(name string) string {
	s, _ := c[name].(string)
	return s
}

// Audiences is the aud claim as a list.
func (c Claims) Audiences() []string {
	switch v := c["aud"].(type) {
	case string:
		return []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, a := range v {
			if s, ok := a.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// Expiry is the exp claim, the zero time when the token carries none.
func (c Claims) Expiry() time.Time {
	if f, ok := c["exp"].(float64); ok {
		return time.Unix(int64(f), 0).UTC()
	}
	return time.Time{}
}

// Unverified reads raw's claims without verifying anything, as a token
// service does to find the issuer and the trust that apply to it before
// verifying it, and to attribute a refusal to its run.
func Unverified(raw string) (Claims, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, ErrMalformed
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrMalformed
	}
	var c Claims
	if err := json.Unmarshal(payload, &c); err != nil || c == nil {
		return nil, ErrMalformed
	}
	return c, nil
}

// Verifier verifies tokens against their issuers' discovery documents and
// JWKS, read through Client.
type Verifier struct {
	mu        sync.Mutex
	client    *http.Client
	now       func() time.Time
	providers map[string]*oidc.Provider
}

// NewVerifier returns a verifier that reaches issuers through
// http.DefaultClient and reads the time from time.Now.
func NewVerifier() *Verifier {
	return &Verifier{client: http.DefaultClient, now: time.Now, providers: map[string]*oidc.Provider{}}
}

// SetClient makes the verifier reach issuers through c, forgetting the
// providers it discovered through the client before.
func (v *Verifier) SetClient(c *http.Client) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.client = c
	clear(v.providers)
}

// SetClock makes the verifier read the time from now, which decides exp
// and nbf.
func (v *Verifier) SetClock(now func() time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.now = now
}

// Now is the verifier's time.
func (v *Verifier) Now() time.Time {
	v.mu.Lock()
	now := v.now
	v.mu.Unlock()
	return now()
}

// provider discovers issuer once; a failed discovery is not kept, so an
// issuer that starts later is discovered on the next token.
func (v *Verifier) provider(ctx context.Context, issuer string) (*oidc.Provider, error) {
	v.mu.Lock()
	p, ok := v.providers[issuer]
	client := v.client
	v.mu.Unlock()
	if ok {
		return p, nil
	}
	// The provider fetches the JWKS with the context it was discovered
	// with, so that context must outlive this request.
	p, err := oidc.NewProvider(oidc.ClientContext(context.WithoutCancel(ctx), client), issuer)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrUnknown, issuer, err)
	}
	v.mu.Lock()
	v.providers[issuer] = p
	v.mu.Unlock()
	return p, nil
}

// Verify verifies raw as a token of issuer: its signature against the
// issuer's JWKS, its alg among the discovery document's
// id_token_signing_alg_values_supported, its iss, and its exp and nbf at
// the verifier's time. It answers the token's claims; the audience and
// every other claim are the caller's to match.
func (v *Verifier) Verify(ctx context.Context, issuer, raw string) (Claims, error) {
	if _, err := Unverified(raw); err != nil {
		return nil, err
	}
	p, err := v.provider(ctx, issuer)
	if err != nil {
		return nil, err
	}
	tok, err := p.Verifier(&oidc.Config{SkipClientIDCheck: true, Now: v.Now}).Verify(ctx, raw)
	var expired *oidc.TokenExpiredError
	switch {
	case errors.As(err, &expired):
		return nil, fmt.Errorf("%w: it expired at %s", ErrExpired, expired.Expiry.UTC().Format(time.RFC3339))
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrUnverified, err)
	}
	var c Claims
	if err := tok.Claims(&c); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	return c, nil
}

// Contains reports whether the token's audiences hold one of want.
func (c Claims) Contains(want []string) bool {
	return slices.ContainsFunc(c.Audiences(), func(a string) bool { return slices.Contains(want, a) })
}
