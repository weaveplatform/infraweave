package auth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/cucumber/godog"
	"github.com/descope/virtualwebauthn"

	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// mfaSteps play the scenario's browser at the security key ceremonies, its
// authenticator a virtual one holding a credential per named key, as a
// browser's navigator.credentials would.
type mfaSteps struct {
	w    *harness.World
	auth virtualwebauthn.Authenticator
	keys map[string]*virtualwebauthn.Credential
}

// relyingParty is the servers' relying party as the browser sees it: the
// public URL's host and origin.
var relyingParty = virtualwebauthn.RelyingParty{
	ID: strings.TrimPrefix(harness.PublicURL, "http://"), Name: "infraweave", Origin: harness.PublicURL,
}

func (m *mfaSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the browser registers the (P-256|RSA-2048) security key "(\w+)" through ([AB])$`, m.registerKey)
	sc.Step(`^the browser asserts with the security key "(\w+)" through ([AB])$`, m.assert)
	sc.Step(`^the browser asserts with the security key "(\w+)" through ([AB]) without moving its counter$`, m.replay)
	sc.Step(`^the browser begins a security key (registration|assertion) through ([AB])(?: with the content type "([^"]+)")?$`,
		m.begin)
	sc.Step(`^the browser begins a security key (registration|assertion) through ([AB]) without an Origin$`, m.beginAnywhere)
	sc.Step(`^the security key page through ([AB]) asks the browser to (register|assert)$`, m.page)
	sc.Step(`^the assertion sends the browser to "([^"]*)"$`, m.sentTo)
	harness.ProcessOnly(sc, `^the browser's session records a security key assertion$`, m.asserted)
	sc.Step(`^the answer lists the security keys "([^"]*)"$`, m.lists)
	sc.Step(`^the answer lists the security keys "([^"]*)", none the caller's$`, m.listsOthers)
	harness.ProcessOnly(sc, `^the browser's session lasts (\d+) seconds from its sign-in and (\d+) seconds unused$`, m.lasts)
}

// post posts body to path at replica from the browser, with the public
// URL's Origin unless origin is false, as JSON or as contentType.
func (m *mfaSteps) post(ctx context.Context, replica, path, body, contentType string, origin bool) (harness.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.w.Base(replica)+path, strings.NewReader(body))
	if err != nil {
		return harness.Response{}, fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	if origin {
		req.Header.Set("Origin", harness.PublicURL)
	}
	if contentType == "" && body != "" {
		contentType = "application/json"
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := m.w.Jar.Do(req)
	if err != nil {
		return harness.Response{}, fmt.Errorf("POST %s: %w", path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return harness.Response{}, fmt.Errorf("POST %s: %w", path, err)
	}
	r := harness.Response{Status: resp.StatusCode, Header: resp.Header, Body: b, Err: sdk.Check(resp, b)}
	m.w.Sent = append(m.w.Sent, r)
	return r, nil
}

// started begins a ceremony of kind at replica and answers its challenge
// and options.
func (m *mfaSteps) started(ctx context.Context, kind, replica string) (string, string, error) {
	r, err := m.post(ctx, replica, "/auth/mfa/"+kind, "", "", true)
	if err != nil {
		return "", "", err
	}
	var s struct {
		ChallengeID string          `json:"challengeId"`
		Options     json.RawMessage `json:"options"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &s) != nil {
		return "", "", fmt.Errorf("%w: the %s began with %d: %s", harness.ErrStep, kind, r.Status, r.Body)
	}
	return s.ChallengeID, string(s.Options), nil
}

// registerKey registers a new credential of the key type as the key name,
// and keeps its ID as {name}.
func (m *mfaSteps) registerKey(ctx context.Context, kind, name, replica string) error {
	kt := virtualwebauthn.KeyTypeEC2
	if kind == "RSA-2048" {
		kt = virtualwebauthn.KeyTypeRSA
	}
	if m.keys == nil {
		m.keys, m.auth = map[string]*virtualwebauthn.Credential{}, virtualwebauthn.NewAuthenticator()
	}
	cred := virtualwebauthn.NewCredential(kt)
	id, opts, err := m.started(ctx, "registration", replica)
	if err != nil {
		return err
	}
	o, err := virtualwebauthn.ParseAttestationOptions(opts)
	if err != nil {
		return fmt.Errorf("%w: creation options %s: %w", harness.ErrStep, opts, err)
	}
	body := `{"name":"` + name + `","credential":` + virtualwebauthn.CreateAttestationResponse(relyingParty, m.auth, cred, *o) + `}`
	r, err := m.post(ctx, replica, "/auth/mfa/registration/"+id, body, "", true)
	if err != nil {
		return err
	}
	var k struct {
		ID string `json:"id"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &k) != nil {
		return fmt.Errorf("%w: the registration answered %d: %s", harness.ErrStep, r.Status, r.Body)
	}
	m.keys[name] = &cred
	m.w.IDs[name] = k.ID
	return nil
}

// assertWith asserts with the key name at replica, its counter moved on
// when move is set, and leaves the finish's answer last.
func (m *mfaSteps) assertWith(ctx context.Context, name, replica string, move bool) error {
	cred, ok := m.keys[name]
	if !ok {
		return fmt.Errorf("%w: no security key %q", harness.ErrStep, name)
	}
	id, opts, err := m.started(ctx, "assertion", replica)
	if err != nil {
		return err
	}
	o, err := virtualwebauthn.ParseAssertionOptions(opts)
	if err != nil {
		return fmt.Errorf("%w: request options %s: %w", harness.ErrStep, opts, err)
	}
	if move {
		cred.Counter++
	}
	_, err = m.post(ctx, replica, "/auth/mfa/assertion/"+id,
		virtualwebauthn.CreateAssertionResponse(relyingParty, m.auth, *cred, *o), "", true)
	return err
}

func (m *mfaSteps) assert(ctx context.Context, name, replica string) error {
	return m.assertWith(ctx, name, replica, true)
}

func (m *mfaSteps) replay(ctx context.Context, name, replica string) error {
	return m.assertWith(ctx, name, replica, false)
}

// begin begins a ceremony at replica and leaves its answer last, with no
// body, or a body of contentType.
func (m *mfaSteps) begin(ctx context.Context, kind, replica, contentType string) error {
	body := ""
	if contentType != "" {
		body = "a=b"
	}
	_, err := m.post(ctx, replica, "/auth/mfa/"+kind, body, contentType, true)
	return err
}

// beginAnywhere begins a ceremony at replica without an Origin, as another
// site's form could.
func (m *mfaSteps) beginAnywhere(ctx context.Context, kind, replica string) error {
	_, err := m.post(ctx, replica, "/auth/mfa/"+kind, "", "", false)
	return err
}

func (m *mfaSteps) page(ctx context.Context, replica, want string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.w.Base(replica)+"/auth/mfa", nil)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	resp, err := m.w.Jar.Do(req)
	if err != nil {
		return fmt.Errorf("GET /auth/mfa: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("GET /auth/mfa: %w", err)
	}
	mark := fmt.Sprintf(`data-register="%t"`, want == "register")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), mark) ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'nonce-") {
		return fmt.Errorf("%w: the page answered %d without %s: %s", harness.ErrStep, resp.StatusCode, mark, b)
	}
	return nil
}

// sentTo checks the last assertion completed a held sign-in sending the
// browser to want, with its session.
func (m *mfaSteps) sentTo(want string) error {
	r := m.w.Last()
	var a struct {
		ReturnTo string `json:"returnTo"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &a) != nil || a.ReturnTo != want {
		return fmt.Errorf("%w: the assertion answered %d %s, want %q", harness.ErrStep, r.Status, r.Body, want)
	}
	return nil
}

func (m *mfaSteps) asserted(ctx context.Context) error {
	value, ok := m.w.Jar.Session()
	if !ok {
		return fmt.Errorf("%w: the browser holds no session", harness.ErrStep)
	}
	h := sha256.Sum256([]byte(value))
	n, err := m.w.Number(ctx, fmt.Sprintf(`SELECT count(*) FROM sessions WHERE secret_hash = '\x%x'
		AND mfa_asserted_at IS NOT NULL AND revoked_at IS NULL`, h[:]))
	if err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if n != 1 {
		return fmt.Errorf("%w: the browser's session records no assertion", harness.ErrStep)
	}
	return nil
}

// lists checks the last answer lists the keys names, in order, each the
// caller's own.
func (m *mfaSteps) lists(names string) error { return m.listed(names, names) }

// listsOthers checks the last answer lists the keys names, in order, none
// the caller's own.
func (m *mfaSteps) listsOthers(names string) error { return m.listed(names, "") }

// listed checks the last answer lists the keys names, in order, of which
// the caller owns own.
func (m *mfaSteps) listed(names, own string) error {
	r := m.w.Last()
	var keys []struct {
		Name         string `json:"name"`
		CurrentOwner bool   `json:"currentOwner"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &keys) != nil {
		return fmt.Errorf("%w: answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	var got, mine []string
	for _, k := range keys {
		got = append(got, k.Name)
		if k.CurrentOwner {
			mine = append(mine, k.Name)
		}
	}
	if strings.Join(got, ",") != names || strings.Join(mine, ",") != own {
		return fmt.Errorf("%w: listed %v, own %v; want %s, own %s", harness.ErrStep, got, mine, names, own)
	}
	return nil
}

func (m *mfaSteps) lasts(ctx context.Context, maxAge, idle int) error {
	value, ok := m.w.Jar.Session()
	if !ok {
		return fmt.Errorf("%w: the browser holds no session", harness.ErrStep)
	}
	h := sha256.Sum256([]byte(value))
	n, err := m.w.Number(ctx, fmt.Sprintf(`SELECT count(*) FROM sessions WHERE secret_hash = '\x%x'
		AND expires_at - created_at = make_interval(secs => %d)
		AND idle_expires_at - created_at <= make_interval(secs => %d)`, h[:], maxAge, idle))
	if err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if n != 1 {
		return fmt.Errorf("%w: the browser's session does not last %d and %d seconds", harness.ErrStep, maxAge, idle)
	}
	return nil
}
