package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// scimSteps play an identity provider's provisioning client: they keep the
// SCIM clients the SSO tag answers, trade their credentials at the token
// endpoint for the scenario's named tokens, and check the SCIM errors the
// service provider answers.
type scimSteps struct {
	w       *harness.World
	clients map[string]scimClient
	// status and body are the token endpoint's last answer, challenge its
	// WWW-Authenticate.
	status    int
	body      map[string]any
	challenge string
}

// scimClient is a SCIM client's credentials, as its create or reset
// answered them.
type scimClient struct{ id, secret string }

// scimMedia is SCIM's media type, RFC 7644 § 3.1.
const scimMedia = "application/scim+json"

func (s *scimSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^token "(\w+)" sends "POST ([^"]+)" under the idempotency key "([^"]+)" through ([AB])$`, s.keyed)
	sc.Step(`^the answer is the SCIM client "(\w+)", with its secret$`, s.keep)
	sc.Step(`^the answer is the SCIM client "(\w+)", without its secret$`, s.withoutSecret)
	sc.Step(`^the SCIM client "(\w+)" is granted token "(\w+)" through ([AB])(?: with (Basic|the form) credentials)?$`,
		s.grant)
	harness.ProcessOnly(sc, `^the SCIM client "(\w+)" asking for a token through ([AB]) with (Basic|the form|both) credentials is refused with "([a-z_]+)"$`,
		s.refused)
	sc.Step(`^token "(\w+)" is the SCIM client "(\w+)"'s, for an hour, to the SCIM base URL$`, s.isSCIMToken)
	sc.Step(`^it answers a (\d+) SCIM error(?: "(\w+)")?$`, s.scimError)
	sc.Step(`^it answers (\d+) as SCIM$`, s.scimAnswer)
	harness.ProcessOnly(sc, `^no member "([^"]+)" exists$`, s.noMember)
	harness.ProcessOnly(sc, `^the identity provider "(\w+)"'s ID is "(\w+)"$`, s.nameProvider)
	sc.Step(`^scim2-tester's compliance checks of /scim/v2 pass through ([AB]) with token "(\w+)"$`, s.compliance)
}

// keyed sends a POST with no body under an Idempotency-Key, leaving its
// answer, which may be a problem, for the steps that follow.
func (s *scimSteps) keyed(ctx context.Context, tok, path, key, replica string) error {
	r, err := s.w.Do(ctx, replica, tok, http.MethodPost, s.w.Resolve(path), nil,
		sdk.Header{Name: sdk.IdempotencyKeyHeader, Value: key})
	if err != nil && r.Status == 0 {
		return err
	}
	return nil
}

// view is the last answer as a SCIM client's view.
func (s *scimSteps) view() (map[string]any, error) {
	r := s.w.Last()
	var v map[string]any
	if json.Unmarshal(r.Body, &v) != nil || v["clientID"] == nil || v["clientID"] == "" {
		return nil, fmt.Errorf("%w: the answer is no SCIM client: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	if v["accessTokenEndpoint"] != harness.PublicURL+"/oauth/token" ||
		v["connnectorBaseURL"] != harness.PublicURL+"/scim/v2" {
		return nil, fmt.Errorf("%w: the client's endpoints are %v and %v", harness.ErrStep,
			v["accessTokenEndpoint"], v["connnectorBaseURL"])
	}
	return v, nil
}

// keep keeps the answered client under name; its secret must differ from
// every secret kept before.
func (s *scimSteps) keep(name string) error {
	v, err := s.view()
	if err != nil {
		return err
	}
	secret, _ := v["clientSecret"].(string)
	if secret == "" {
		return fmt.Errorf("%w: the client has no secret: %v", harness.ErrStep, v)
	}
	for n, c := range s.clients {
		if c.secret == secret {
			return fmt.Errorf("%w: the secret is the client %s's", harness.ErrStep, n)
		}
	}
	id, _ := v["clientID"].(string)
	s.clients[name] = scimClient{id: id, secret: secret}
	return nil
}

func (s *scimSteps) withoutSecret(name string) error {
	v, err := s.view()
	if err != nil {
		return err
	}
	c, ok := s.clients[name]
	if !ok || v["clientID"] != c.id || v["clientSecret"] != nil {
		return fmt.Errorf("%w: the answer is %v, want the client %s without its secret", harness.ErrStep, v, name)
	}
	if strings.Contains(string(s.w.Last().Body), c.secret) {
		return fmt.Errorf("%w: the answer names the secret", harness.ErrStep)
	}
	return nil
}

func (s *scimSteps) client(name string) (scimClient, error) {
	c, ok := s.clients[name]
	if !ok {
		return scimClient{}, fmt.Errorf("%w: no SCIM client %q", harness.ErrStep, name)
	}
	return c, nil
}

// token asks the token endpoint for a client credentials grant with c's
// credentials sent as how says: HTTP Basic, form-encoded as RFC 6749
// § 2.3.1 has it, the form's client_id and client_secret, or both.
func (s *scimSteps) token(ctx context.Context, replica string, c scimClient, how string) error {
	form := url.Values{"grant_type": {"client_credentials"}}
	if how == "the form" || how == "both" {
		form.Set("client_id", c.id)
		form.Set("client_secret", c.secret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.w.Base(replica)+"/oauth/token",
		strings.NewReader(form.Encode()))
	if err != nil {
		return err //nolint:wrapcheck // a constant request
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if how != "the form" {
		req.SetBasicAuth(url.QueryEscape(c.id), url.QueryEscape(c.secret))
	}
	resp, err := noRedirects.Do(req)
	if err != nil {
		return fmt.Errorf("POST /oauth/token: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read the answer: %w", err)
	}
	s.status, s.body, s.challenge = resp.StatusCode, nil, resp.Header.Get("WWW-Authenticate")
	if err := json.Unmarshal(raw, &s.body); err != nil {
		return fmt.Errorf("%w: %d %s: %w", harness.ErrStep, resp.StatusCode, raw, err)
	}
	return nil
}

// grant keeps the access token the client's credentials are granted as
// tok; with no credentials named, it sends them by Basic.
func (s *scimSteps) grant(ctx context.Context, name, tok, replica, how string) error {
	c, err := s.client(name)
	if err != nil {
		return err
	}
	if how == "" {
		how = "Basic"
	}
	if err := s.token(ctx, replica, c, how); err != nil {
		return err
	}
	access, _ := s.body["access_token"].(string)
	if s.status != http.StatusOK || access == "" || s.body["token_type"] != "Bearer" ||
		s.body["expires_in"] != 3600.0 || s.body["refresh_token"] != nil {
		return fmt.Errorf("%w: the token endpoint answered %d %v", harness.ErrStep, s.status, s.body)
	}
	s.w.Tokens[tok] = access
	return nil
}

func (s *scimSteps) refused(ctx context.Context, name, replica, how, code string) error {
	c, err := s.client(name)
	if err != nil {
		return err
	}
	if err := s.token(ctx, replica, c, how); err != nil {
		return err
	}
	want := http.StatusBadRequest
	if code == "invalid_client" {
		want = http.StatusUnauthorized
	}
	if s.status != want || s.body["error"] != code || s.body["access_token"] != nil {
		return fmt.Errorf("%w: the token endpoint answered %d %v, want %d %s", harness.ErrStep,
			s.status, s.body, want, code)
	}
	if code == "invalid_client" && how == "Basic" && !strings.HasPrefix(s.challenge, "Basic ") {
		return fmt.Errorf("%w: invalid_client after Basic challenged %q", harness.ErrStep, s.challenge)
	}
	return nil
}

// isSCIMToken checks the claims of the token tok, a JWT: a SCIM client's,
// its sub naming the client, its aud the SCIM base URL, for an hour.
func (s *scimSteps) isSCIMToken(tok, name string) error {
	c, err := s.client(name)
	if err != nil {
		return err
	}
	parts := strings.Split(s.w.Tokens[tok], ".")
	if len(parts) != 3 {
		return fmt.Errorf("%w: token %s is not a JWT", harness.ErrStep, tok)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Sub  string `json:"sub"`
		Aud  any    `json:"aud"`
		Kind string `json:"iw_kind"` //nolint:tagliatelle // the claim is named iw_kind on the wire
		Iat  int64  `json:"iat"`
		Exp  int64  `json:"exp"`
	}
	if err != nil || json.Unmarshal(raw, &claims) != nil {
		return fmt.Errorf("%w: token %s's payload: %w", harness.ErrStep, tok, err)
	}
	aud := fmt.Sprint(claims.Aud)
	if list, ok := claims.Aud.([]any); ok && len(list) == 1 {
		aud = fmt.Sprint(list[0])
	}
	if claims.Kind != "scim" || claims.Sub != "scim::"+c.id || aud != harness.PublicURL+"/scim/v2" ||
		claims.Exp-claims.Iat != 3600 {
		return fmt.Errorf("%w: token %s's claims are %s", harness.ErrStep, tok, raw)
	}
	return nil
}

// scimError checks the last answer is a SCIM error of RFC 7644 § 3.12:
// its status, its scimType when one is named, in SCIM's media type.
func (s *scimSteps) scimError(status int, scimType string) error {
	r := s.w.Last()
	var e struct {
		Schemas  []string `json:"schemas"`
		Status   string   `json:"status"`
		ScimType string   `json:"scimType"`
	}
	if r.Status != status || !strings.HasPrefix(r.Header.Get("Content-Type"), scimMedia) ||
		json.Unmarshal(r.Body, &e) != nil || fmt.Sprint(status) != e.Status || e.ScimType != scimType ||
		!slices.Equal(e.Schemas, []string{"urn:ietf:params:scim:api:messages:2.0:Error"}) {
		return fmt.Errorf("%w: answered %d %q %s, want a %d SCIM error %q", harness.ErrStep,
			r.Status, r.Header.Get("Content-Type"), r.Body, status, scimType)
	}
	return nil
}

func (s *scimSteps) scimAnswer(status int) error {
	r := s.w.Last()
	if r.Status != status || (len(r.Body) > 0 && !strings.HasPrefix(r.Header.Get("Content-Type"), scimMedia)) {
		return fmt.Errorf("%w: answered %d %q %s, want %d", harness.ErrStep,
			r.Status, r.Header.Get("Content-Type"), r.Body, status)
	}
	return nil
}

func (s *scimSteps) noMember(ctx context.Context, login string) error {
	n, err := s.w.Number(ctx, fmt.Sprintf(`SELECT count(*) FROM members WHERE organization_id = '%s' AND login = %s`,
		harness.UUIDOf(harness.AccountAdmin.Org), harness.Literal(login)))
	if err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if n != 0 {
		return fmt.Errorf("%w: %d members are %s", harness.ErrStep, n, login)
	}
	return nil
}

// nameProvider names the accountAdmin organization's identity provider as
// {name}, for the identity provider operations.
func (s *scimSteps) nameProvider(ctx context.Context, provider, name string) error {
	var id kernel.ULID
	if err := s.w.Row(ctx, `SELECT id FROM identity_providers WHERE organization_id = $1 AND name = $2`,
		[]any{harness.UUIDOf(harness.AccountAdmin.Org), provider}, &id); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	s.w.IDs[name] = id.String()
	return nil
}
