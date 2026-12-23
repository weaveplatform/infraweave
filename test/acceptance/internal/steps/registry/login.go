package registry

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// The CLI's side of Terraform's login protocol: the authorization request
// terraform login opens in the browser, with its listener's redirect URI
// on the first port of its range, and the token request it posts.
//
// ref: decision 0014 § "Routes and packages"
const (
	loginPath     = "/terraform-login"
	loginToken    = "/terraform/token" //nolint:gosec // a route, not a credential
	loginClient   = "terraform-cli"
	loginListener = "http://localhost:10000/login"
	loginState    = "s1"
)

// loginSteps speak Terraform's login protocol as the CLI does, through the
// scenario's browser, and check each answer against
// api/registry.openapi.yaml.
type loginSteps struct {
	w *harness.World
	// verifier is the PKCE verifier of the last authorization request,
	// request its path and query, code the code its answer carried, and
	// codes every code a login issued, by token name once redeemed.
	verifier, request, code string
}

func (s *loginSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the browser opens the CLI's Terraform login through ([AB])(?: with (.+))?$`, s.open)
	sc.Step(`^the browser opens the same Terraform login again through ([AB])$`, s.again)
	sc.Step(`^the browser is sent to the CLI's listener with the state "(\w+)" and a code$`, s.sentToListener)
	sc.Step(`^the browser is sent to sign in, returning to the Terraform login$`, s.sentToSignIn)
	sc.Step(`^the Terraform login refuses it in place with "([a-z_]+)"(?:, described as "([^"]+)")?$`,
		s.refusedInPlace)
	sc.Step(`^the CLI redeems the code through ([AB]) as token "(\w+)"$`, s.redeemAs)
	sc.Step(`^the CLI redeems the code (with another verifier|with another redirect URI|again|once it has expired|that no login issued) through ([AB])$`,
		s.redeemOtherwise)
	sc.Step(`^the token endpoint answers a Terraform CLI token living (\d+) seconds$`, s.tokenAnswer)
	sc.Step(`^the token endpoint refuses the code with "([a-z_]+)"$`, s.tokenRefused)
	harness.ProcessOnly(sc, `^the Terraform CLI session of token "(\w+)" expires$`, s.sessionExpires)
	harness.ProcessOnly(sc, `^the accountAdmin account's member signs in again in the browser$`, s.signInAgain)
	harness.ProcessOnly(sc, `^another member of the accountAdmin account, "(\w+)", signs in in the browser$`, s.otherMember)
	sc.Step(`^the Terraform login code expires (\d+) seconds after its creation$`, s.lifetime)
	sc.Step(`^token "(\w+)" reads (\d+) sessions? of channel TERRAFORM_CLI through ([AB])$`, s.channelSessions)
}

// open sends the authorization request terraform login opens, with a new
// verifier's S256 challenge, changed by change: key=value sets a
// parameter and "no key" leaves it out. It keeps the request as the
// scenario's IDs terraform-login and, query-escaped, terraform-login-return.
func (s *loginSteps) open(ctx context.Context, replica, change string) error {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // crypto/rand never fails
	s.verifier = base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(s.verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {loginClient},
		"state":                 {loginState},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"redirect_uri":          {loginListener},
	}
	switch k, v, ok := strings.Cut(change, "="); {
	case ok:
		q.Set(k, v)
	case strings.HasPrefix(change, "no "):
		q.Del(strings.TrimPrefix(change, "no "))
	case change != "":
		return fmt.Errorf("%w: no change %q", harness.ErrStep, change)
	}
	s.request = loginPath + "?" + q.Encode()
	s.w.IDs["terraform-login"] = s.request
	s.w.IDs["terraform-login-return"] = url.QueryEscape(s.request)
	return s.browse(ctx, replica)
}

func (s *loginSteps) again(ctx context.Context, replica string) error {
	if s.request == "" {
		return fmt.Errorf("%w: no Terraform login opened", harness.ErrStep)
	}
	return s.browse(ctx, replica)
}

// browse sends the kept authorization request through the browser,
// following no redirect, keeps the answer and checks it against the
// registry document.
func (s *loginSteps) browse(ctx context.Context, replica string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.w.Base(replica)+s.request, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	resp, err := s.w.Jar.Do(req)
	if err != nil {
		return fmt.Errorf("%w: GET %s: %w", harness.ErrStep, loginPath, err)
	}
	return s.keep(ctx, req, resp)
}

// keep reads resp, keeps it as the scenario's last answer and checks it
// against the registry document.
func (s *loginSteps) keep(ctx context.Context, req *http.Request, resp *http.Response) error {
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%w: %s %s: %w", harness.ErrStep, req.Method, req.URL.Path, err)
	}
	s.w.Sent = append(s.w.Sent, harness.Response{Status: resp.StatusCode, Header: resp.Header, Body: body})
	return described(ctx, req, resp, body)
}

// sentToListener checks that the last answer sends the browser to the
// CLI's listener with state and a code and nothing else, and keeps the
// code.
func (s *loginSteps) sentToListener(state string) error {
	r := s.w.Last()
	loc, err := url.Parse(r.Header.Get("Location"))
	if r.Status != http.StatusFound || err != nil {
		return fmt.Errorf("%w: answered %d to %q: %s", harness.ErrStep, r.Status, r.Header.Get("Location"), r.Body)
	}
	q := loc.Query()
	at := *loc
	at.RawQuery = ""
	if at.String() != loginListener || q.Get("state") != state || q.Get("code") == "" ||
		!slices.Equal(slices.Sorted(maps.Keys(q)), []string{"code", "state"}) {
		return fmt.Errorf("%w: sent to %s, want %s with the state %q and a code", harness.ErrStep, loc, loginListener, state)
	}
	s.code = q.Get("code")
	return nil
}

// sentToSignIn checks that the last answer sends the browser to sign in
// with return_to the kept authorization request.
func (s *loginSteps) sentToSignIn() error {
	r := s.w.Last()
	want := "/auth/login?" + url.Values{"return_to": {s.request}}.Encode()
	if r.Status != http.StatusFound || r.Header.Get("Location") != want {
		return fmt.Errorf("%w: answered %d to %q, want %q: %s", harness.ErrStep, r.Status,
			r.Header.Get("Location"), want, r.Body)
	}
	return nil
}

// refusedInPlace checks that the last answer is OAuth's JSON error code,
// 400 with no Location, with a description, which contains described when
// it is given.
func (s *loginSteps) refusedInPlace(code, described string) error {
	r := s.w.Last()
	var body struct {
		Error       string `json:"error"`
		Description string `json:"error_description"` //nolint:tagliatelle // RFC 6749's name
	}
	if r.Status != http.StatusBadRequest || r.Header.Get("Location") != "" ||
		r.Header.Get("Content-Type") != "application/json" || json.Unmarshal(r.Body, &body) != nil ||
		body.Error != code || body.Description == "" || !strings.Contains(body.Description, described) {
		return fmt.Errorf("%w: answered %d %s to %q: %s, want 400 %s %q", harness.ErrStep, r.Status,
			r.Header.Get("Content-Type"), r.Header.Get("Location"), r.Body, code, described)
	}
	return nil
}

// redeem posts the token request terraform login sends for code, with
// verifier and redirectURI, through replica, keeps the answer and checks
// it against the registry document.
func (s *loginSteps) redeem(ctx context.Context, replica, code, verifier, redirectURI string) error {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {loginClient},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {redirectURI},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.w.Base(replica)+loginToken,
		strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w: POST %s: %w", harness.ErrStep, loginToken, err)
	}
	return s.keep(ctx, req, resp)
}

// redeemAs redeems the kept code as the CLI does and keeps its access
// token as the token name.
func (s *loginSteps) redeemAs(ctx context.Context, replica, name string) error {
	if err := s.redeem(ctx, replica, s.code, s.verifier, loginListener); err != nil {
		return err
	}
	r := s.w.Last()
	var body struct {
		AccessToken string `json:"access_token"` //nolint:tagliatelle // RFC 6749's name
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &body) != nil || body.AccessToken == "" {
		return fmt.Errorf("%w: the token endpoint answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	s.w.Tokens[name] = body.AccessToken
	return nil
}

// redeemOtherwise redeems the kept code as the CLI would not: with a
// verifier other than the challenge's, a redirect URI on another path,
// again, or a code no login issued.
func (s *loginSteps) redeemOtherwise(ctx context.Context, how, replica string) error {
	code, verifier, redirectURI := s.code, s.verifier, loginListener
	switch how {
	case "with another verifier":
		verifier = strings.Repeat("v", 43)
	case "with another redirect URI":
		redirectURI = "http://localhost:10000/elsewhere"
	case "that no login issued":
		code = strings.Repeat("c", 43)
	case "once it has expired":
		if err := s.expire(ctx); err != nil {
			return err
		}
	}
	return s.redeem(ctx, replica, code, verifier, redirectURI)
}

// tokenAnswer checks that the last answer is the token endpoint's 200,
// never cached, with exactly access_token, token_type bearer and
// expires_in seconds, whose access token's exp is seconds after its iat.
//
// ref: decision 0006 § "Token kinds"
func (s *loginSteps) tokenAnswer(seconds int64) error {
	r := s.w.Last()
	var body map[string]json.RawMessage
	if r.Status != http.StatusOK || r.Header.Get("Content-Type") != "application/json" ||
		r.Header.Get("Cache-Control") != "no-store" || json.Unmarshal(r.Body, &body) != nil {
		return fmt.Errorf("%w: the token endpoint answered %d %s %q: %s", harness.ErrStep, r.Status,
			r.Header.Get("Content-Type"), r.Header.Get("Cache-Control"), r.Body)
	}
	if err := members(body, "access_token", "expires_in", "token_type"); err != nil {
		return err
	}
	var tok, typ string
	var expiresIn int64
	_ = json.Unmarshal(body["access_token"], &tok)
	_ = json.Unmarshal(body["token_type"], &typ)
	_ = json.Unmarshal(body["expires_in"], &expiresIn)
	if typ != "bearer" || expiresIn != seconds {
		return fmt.Errorf("%w: token_type %q and expires_in %d, want bearer and %d", harness.ErrStep,
			typ, expiresIn, seconds)
	}
	claims, err := jwtClaims(tok)
	if err != nil {
		return err
	}
	if claims.Exp-claims.Iat != seconds {
		return fmt.Errorf("%w: the token lives %d seconds, want %d", harness.ErrStep, claims.Exp-claims.Iat, seconds)
	}
	return nil
}

// claims are the members of a token's claims the steps read.
type claims struct {
	Exp int64  `json:"exp"`
	Iat int64  `json:"iat"`
	Jti string `json:"jti"`
}

// jwtClaims decodes a JWT's claims without verifying it: the server that
// issued it verifies it.
func jwtClaims(tok string) (claims, error) {
	var c claims
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return c, fmt.Errorf("%w: %q is no JWT", harness.ErrStep, tok)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(raw, &c) != nil {
		return c, fmt.Errorf("%w: the JWT's claims do not decode", harness.ErrStep)
	}
	return c, nil
}

// tokenRefused checks that the last answer is the token endpoint's 400
// OAuth error code.
func (s *loginSteps) tokenRefused(code string) error {
	r := s.w.Last()
	var body struct {
		Error string `json:"error"`
	}
	if r.Status != http.StatusBadRequest || r.Header.Get("Content-Type") != "application/json" ||
		json.Unmarshal(r.Body, &body) != nil || body.Error != code {
		return fmt.Errorf("%w: the token endpoint answered %d %s, want 400 %s", harness.ErrStep,
			r.Status, r.Body, code)
	}
	return nil
}

// channelSessions checks that the account's live sessions, which token
// reads through replica, hold want of channel TERRAFORM_CLI.
func (s *loginSteps) channelSessions(ctx context.Context, token string, want int, replica string) error {
	r, err := s.w.Do(ctx, replica, token, http.MethodGet, "/api/v1/sessions?limit=50", nil)
	if err != nil && r.Status == 0 {
		return err //nolint:wrapcheck // the harness names the request
	}
	var page struct {
		Items []struct {
			Channel string `json:"channel"`
		} `json:"items"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &page) != nil {
		return fmt.Errorf("%w: sessions answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	n := 0
	for _, it := range page.Items {
		if it.Channel == "TERRAFORM_CLI" {
			n++
		}
	}
	if n != want {
		return fmt.Errorf("%w: %d sessions of channel TERRAFORM_CLI, want %d: %s", harness.ErrStep, n, want, r.Body)
	}
	return nil
}

// codeHash is the SHA-256 of the kept code, as its row is keyed.
func (s *loginSteps) codeHash() []byte {
	sum := sha256.Sum256([]byte(s.code))
	return sum[:]
}

// expire moves the kept code's end back past now, as a code's end comes:
// a real server's clock cannot be moved.
func (s *loginSteps) expire(ctx context.Context) error {
	var n int
	if err := s.w.Row(ctx, `WITH c AS (UPDATE terraform_login_codes
			SET expires_at = now() - interval '1 second' WHERE code_hash = $1 RETURNING 1)
		SELECT count(*) FROM c`, []any{s.codeHash()}, &n); err != nil {
		return err //nolint:wrapcheck // the harness names the query
	}
	if n != 1 {
		return fmt.Errorf("%w: %d codes to expire", harness.ErrStep, n)
	}
	return nil
}

// lifetime checks that the kept code's row ends seconds after its
// creation.
func (s *loginSteps) lifetime(ctx context.Context, seconds int) error {
	var got float64
	if err := s.w.Row(ctx, `SELECT extract(epoch FROM expires_at - created_at)::float8
		FROM terraform_login_codes WHERE code_hash = $1`, []any{s.codeHash()}, &got); err != nil {
		return err //nolint:wrapcheck // the harness names the query
	}
	if int(got) != seconds {
		return fmt.Errorf("%w: the code lives %v seconds, want %d", harness.ErrStep, got, seconds)
	}
	return nil
}

// browserSecret is a new browser session's cookie value and the hex
// SHA-256 its row keeps.
func browserSecret() (string, string) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // crypto/rand never fails
	v := base64.RawURLEncoding.EncodeToString(raw)
	h := sha256.Sum256([]byte(v))
	return v, hex.EncodeToString(h[:])
}

// signInAgain seeds a new browser session of the accountAdmin account's
// member in that account, as a sign-in and an account switch leave one,
// and has the browser hold its cookie.
func (s *loginSteps) signInAgain(ctx context.Context) error {
	value, hash := browserSecret()
	if _, err := s.w.Query(ctx, fmt.Sprintf(`
		INSERT INTO sessions (organization_id, account_id, id, channel, actor_kind, actor_id,
				member_id, login, name, email, expires_at, idle_expires_at, secret_hash)
			VALUES ('%[1]s', '%[2]s', gen_random_uuid(), 'WEB', 'user', '%[3]s', '%[3]s', 'alice',
				'Alice', 'alice@example.com', now() + interval '10 hours',
				now() + interval '10 hours', '\x%[4]s')`,
		harness.UUIDOf(harness.AccountAdmin.Org), harness.UUIDOf(harness.AccountAdmin.Account),
		harness.UUIDOf(harness.MemberID), hash)); err != nil {
		return err //nolint:wrapcheck // the harness names the query
	}
	s.w.Jar.Hold(value)
	return nil
}

// otherMember seeds another active member of the accountAdmin account,
// login, with a browser session in that account, and has the browser
// hold its cookie in place of the one it held.
func (s *loginSteps) otherMember(ctx context.Context, login string) error {
	value, hash := browserSecret()
	if _, err := s.w.Query(ctx, fmt.Sprintf(`
		WITH m AS (INSERT INTO members (organization_id, id, login, name, email, status)
				VALUES ('%[1]s', gen_random_uuid(), '%[3]s', '%[3]s', '%[3]s@example.com', 'active')
				RETURNING id),
			u AS (INSERT INTO account_users (account_id, organization_id, member_id)
				SELECT '%[2]s', '%[1]s', id FROM m)
		INSERT INTO sessions (organization_id, account_id, id, channel, actor_kind, actor_id,
				member_id, login, name, email, expires_at, idle_expires_at, secret_hash)
			SELECT '%[1]s', '%[2]s', gen_random_uuid(), 'WEB', 'user', id, id, '%[3]s', '%[3]s',
				'%[3]s@example.com', now() + interval '10 hours', now() + interval '10 hours',
				'\x%[4]s'
			FROM m`,
		harness.UUIDOf(harness.AccountAdmin.Org), harness.UUIDOf(harness.AccountAdmin.Account),
		login, hash)); err != nil {
		return err //nolint:wrapcheck // the harness names the query
	}
	s.w.Jar.Hold(value)
	return nil
}

// sessionExpires moves the end of the session token stands for back past
// now, as its end comes, tells every replica to drop it, and waits until
// both refuse the token.
func (s *loginSteps) sessionExpires(ctx context.Context, name string) error {
	c, err := jwtClaims(s.w.Tokens[name])
	if err != nil {
		return err
	}
	var n int
	if err := s.w.Row(ctx, `WITH x AS (UPDATE sessions SET expires_at = now() - interval '1 second'
			WHERE id = $1::uuid AND channel = 'TERRAFORM_CLI' RETURNING 1)
		SELECT count(*) FROM x`, []any{harness.UUIDOf(c.Jti)}, &n); err != nil {
		return err //nolint:wrapcheck // the harness names the query
	}
	if n != 1 {
		return fmt.Errorf("%w: %d Terraform CLI sessions of token %q", harness.ErrStep, n, name)
	}
	var notified string
	if err := s.w.Row(ctx, `SELECT pg_notify('infraweave_invalidate', $1)`,
		[]any{"session:" + c.Jti}, &notified); err != nil {
		return err //nolint:wrapcheck // the harness names the query
	}
	for _, replica := range []string{"A", "B"} {
		if err := deps.Eventually(ctx, "token "+name+"'s session to end at "+replica,
			func(ctx context.Context) (bool, error) {
				r, err := s.w.Do(ctx, replica, name, http.MethodGet, "/api/v1/viewer", nil)
				if err != nil && r.Status == 0 {
					return false, err //nolint:wrapcheck // the harness names the request
				}
				return r.Status == http.StatusUnauthorized, nil
			}); err != nil {
			return err //nolint:wrapcheck // names what it waited for
		}
	}
	return nil
}
