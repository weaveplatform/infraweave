package teamsapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Issuer is who signs what Teams sends to a bot.
const Issuer = "https://api.botframework.com"

// Channel is the ID of Teams among the services a bot can be reached through.
const Channel = "msteams"

// FirstKey is the signing key a new fake has, endorsed for Teams.
const FirstKey = "first"

// Token is what the token of a request holds. Its zero values are right: the
// first key, the fake's own address, and half an hour from now.
type Token struct {
	Key, Issuer, Audience, ServiceURL string
	Expires                           time.Time
	Method                            jwt.SigningMethod
	// Secret signs in place of the key, for a method that is not RSA.
	Secret []byte
}

type key struct {
	id           string
	private      *rsa.PrivateKey
	endorsements []string
	hidden       bool
}

// AddKey publishes a signing key that is endorsed for services.
func (s *Server) AddKey(id string, services ...string) error {
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return fmt.Errorf("make a signing key: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys = append(s.keys, key{id: id, private: private, endorsements: services})
	return nil
}

// HideKey stops publishing the key id, which still signs.
func (s *Server) HideKey(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.keys {
		if s.keys[i].id == id {
			s.keys[i].hidden = true
		}
	}
}

func (s *Server) publish(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, Keys)
	if s.fails(w, Keys) {
		return
	}
	published := []map[string]any{}
	for _, k := range s.keys {
		if k.hidden {
			continue
		}
		published = append(published, map[string]any{
			"kty": "RSA", "use": "sig", "kid": k.id, "x5t": k.id, "endorsements": k.endorsements,
			"n": base64.RawURLEncoding.EncodeToString(k.private.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.private.E)).Bytes()),
		})
	}
	reply(w, http.StatusOK, map[string]any{"keys": published})
}

// Bearer is t as the Authorization header of a request.
func (s *Server) Bearer(t Token) (string, error) {
	if t.Key == "" {
		t.Key = FirstKey
	}
	if t.Issuer == "" {
		t.Issuer = Issuer
	}
	if t.ServiceURL == "" {
		t.ServiceURL = s.ServiceURL()
	}
	if t.Expires.IsZero() {
		t.Expires = time.Now().Add(30 * time.Minute)
	}
	if t.Method == nil {
		t.Method = jwt.SigningMethodRS256
	}
	token := jwt.NewWithClaims(t.Method, jwt.MapClaims{
		"iss": t.Issuer, "aud": t.Audience, "serviceurl": t.ServiceURL, "exp": t.Expires.Unix(), "nbf": t.Expires.Add(-time.Hour).Unix(),
	})
	token.Header["kid"] = t.Key
	s.mu.Lock()
	i := slices.IndexFunc(s.keys, func(k key) bool { return k.id == t.Key })
	var with any
	if i >= 0 {
		with = s.keys[i].private
	}
	s.mu.Unlock()
	if t.Secret != nil {
		with = t.Secret
	}
	signed, err := token.SignedString(with)
	if err != nil {
		return "", fmt.Errorf("sign a token: %w", err)
	}
	return "Bearer " + signed, nil
}

// Signed is a request with the activity to address, with the token t.
func (s *Server) Signed(ctx context.Context, address string, t Token, activity any) (*http.Request, error) {
	body, err := json.Marshal(activity)
	if err != nil {
		return nil, fmt.Errorf("encode an activity: %w", err)
	}
	bearer, err := s.Bearer(t)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("make a request of Microsoft's: %w", err)
	}
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	r.Header.Set("Authorization", bearer)
	return r, nil
}
