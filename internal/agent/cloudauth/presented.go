package cloudauth

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Presented is what an identity token a cloud refused says of itself: its
// iss, aud and azp, which the cloud holds against its trust, its ver, which
// decides the claims Entra ID gives it, and Asked, the
// audience the worker asked its identity for, empty for a token it was
// handed. It holds no signature, subject or other claim.
type Presented struct {
	Issuer   string
	Audience string
	// AuthorizedParty is the client the token was issued to, empty for a
	// token without an azp. AWS STS matches it instead of the audience.
	AuthorizedParty string
	Version         string
	Asked           string
}

// presented reads token's claims without verifying it, nil for a
// token that is no JWT, as an identity that answers opaque tokens gives.
func presented(token, asked string) *Presented {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims struct {
		Issuer          string          `json:"iss"`
		Audience        json.RawMessage `json:"aud"`
		AuthorizedParty string          `json:"azp"`
		Version         string          `json:"ver"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return nil
	}
	// RFC 7519 lets aud be one string or a list of them.
	var one string
	var many []string
	if json.Unmarshal(claims.Audience, &one) != nil && json.Unmarshal(claims.Audience, &many) == nil {
		one = strings.Join(many, " ")
	}
	return &Presented{
		Issuer: kernel.Refusal("", claims.Issuer), Audience: kernel.Refusal("", one),
		AuthorizedParty: kernel.Refusal("", claims.AuthorizedParty), Version: kernel.Refusal("", claims.Version), Asked: asked,
	}
}
