package cloudauth

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"unicode"
)

// Presented is what an identity token a cloud refused says of itself: its
// iss and aud, which the cloud holds against its trust, and Asked, the
// audience the worker asked its identity for, empty for a token it was
// handed. It holds no signature, subject or other claim.
type Presented struct {
	Issuer   string
	Audience string
	Asked    string
}

// presented reads token's iss and aud without verifying it, nil for a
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
		Issuer   string          `json:"iss"`
		Audience json.RawMessage `json:"aud"`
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
	return &Presented{Issuer: oneLine(claims.Issuer), Audience: oneLine(one), Asked: asked}
}

// detailLimit bounds each text of a cloud's or a token's a failure keeps.
const detailLimit = 500

// oneLine is text as one line of at most detailLimit bytes.
func oneLine(text string) string {
	line := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)), " ")
	if len(line) > detailLimit {
		line = strings.ToValidUTF8(line[:detailLimit], "")
	}
	return line
}
