package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/crewjam/saml"
	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// The accountAdmin organization's SAML service provider, at the servers' public
// URL.
var (
	samlMetadataPath = "/auth/saml/" + harness.AccountAdmin.OrgSlug + "/metadata"
	samlACSPath      = "/auth/saml/" + harness.AccountAdmin.OrgSlug + "/acs"
)

// nameIDFormats are the API's NameID formats as SAML names them.
var nameIDFormats = map[string]saml.NameIDFormat{
	"TRANSIENT":     saml.TransientNameIDFormat,
	"PERSISTENT":    saml.PersistentNameIDFormat,
	"EMAIL_ADDRESS": saml.EmailAddressNameIDFormat,
}

// registerSAML registers the steps that sign the scenario's browser in to
// the accountAdmin organization through a SAML provider, with infraweave as the
// service provider and the scenario's in-process identity provider, whose
// faults a step chooses, as its identity provider. The steps of an OIDC
// sign-in that name a provider, its start, the identity provider's answer
// with "the provider sends the browser back", and the checks of the
// session and member, serve a SAML provider too.
func (s *ssoSteps) registerSAML(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^two infraweave servers, A and B, on one database, trusting the scenario's SAML identity provider$`,
		s.samlServers)
	harness.ProcessOnly(sc, `^the accountAdmin organization has the SAML provider "(\w+)" with the NameID format "(\w+)", (enabled with the admin login "[^"]+"|disabled)$`,
		s.samlProvider)
	harness.ProcessOnly(
		sc,
		`^(the browser|token "\w+") creates the SAML settings "(\w+)" from the identity provider's (metadata URL|metadata|aggregate metadata)(?: with the NameID format "(\w+)")? through ([AB])$`,
		s.createSAMLSettings,
	)
	sc.Step(`^the identity provider posts an unsolicited Response for "([^"]+)" to ([AB])$`, s.unsolicited)
	sc.Step(`^the browser posts the Response to ([AB]) again$`, s.postAgain)
	sc.Step(`^another browser posts the Response to ([AB])$`, s.postOther)
	sc.Step(`^the sign-in sends the browser with 303 to "([^"]*)"$`, s.seeOther)
	sc.Step(`^the service provider metadata through ([AB]) names its assertion consumer service and no encryption key$`,
		s.spMetadata)
	harness.ProcessOnly(sc, `^the provider "(\w+)"'s signing key is sealed and no setting holds it$`, s.keySealed)
	sc.Step(`^the identity provider asked for (\w+) NameIDs in requests signed with RSA-SHA256$`, s.requestsSigned)
	harness.ProcessOnly(sc, `^(\d+) sessions? (?:was|were) signed in through "(\w+)"$`, s.sessionsThrough)
}

// samlServers starts the scenario's SAML identity provider and its two
// servers, trusting the identity provider's TLS certificate for its
// metadata URL.
func (s *ssoSteps) samlServers(ctx context.Context) error {
	idp, err := deps.StartSAMLIdP()
	if err != nil {
		return err //nolint:wrapcheck // names itself
	}
	s.idp = idp
	s.w.IDs["saml metadata url"] = idp.MetadataURL()
	return s.serve(ctx, "", "", idp.CertPEM())
}

// newSAMLProvider is a SAML provider named name at the scenario's
// identity provider.
func (s *ssoSteps) newSAMLProvider(format string) (*ssoProvider, error) {
	if s.idp == nil {
		return nil, fmt.Errorf("%w: the scenario has no SAML identity provider", harness.ErrStep)
	}
	f, ok := nameIDFormats[format]
	if !ok {
		return nil, fmt.Errorf("%w: no NameID format %q", harness.ErrStep, format)
	}
	return &ssoProvider{issuer: s.idp.URL(), saml: true, format: f}, nil
}

// samlProvider seeds a SAML provider of the accountAdmin organization, the
// default when it is the first, with the identity provider's metadata and
// a new RSA-2048 signing key sealed as the API seals it, and has the
// identity provider trust its service provider.
func (s *ssoSteps) samlProvider(ctx context.Context, name, format, state string) error {
	p, err := s.newSAMLProvider(format)
	if err != nil {
		return err
	}
	p.id = kernel.NewULID().String()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return fmt.Errorf("signing key: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return fmt.Errorf("signing key: %w", err)
	}
	keys, pool, err := s.w.Keyring(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	sealed, err := keys.SealColumn(ctx, crypt.Column{
		Table: "identity_providers", Name: "secret_sealed", Key: []string{"id"},
	}, []string{harness.UUIDOf(p.id)}, der)
	if err != nil {
		return fmt.Errorf("seal: %w", err)
	}
	md, err := s.idp.MetadataXML()
	if err != nil {
		return err //nolint:wrapcheck // names itself
	}
	settings, err := json.Marshal(map[string]any{"idpMetadata": md, "nameIDFormat": format})
	if err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	enabled, admin := "NULL", "NULL"
	if login, ok := strings.CutPrefix(state, `enabled with the admin login "`); ok {
		enabled, admin = "now()", harness.Literal(strings.TrimSuffix(login, `"`))
	}
	if _, err := s.w.Query(ctx, fmt.Sprintf(`INSERT INTO identity_providers (organization_id, id,
			kind, name, settings, secret_sealed, is_default, enabled_at, admin_login)
		VALUES ('%s', '%s', 'SAML', %s, %s, '\x%s',
			NOT EXISTS (SELECT 1 FROM identity_providers WHERE kind = 'SAML'), %s, %s)`,
		harness.UUIDOf(harness.AccountAdmin.Org), harness.UUIDOf(p.id), harness.Literal(name),
		harness.Literal(string(settings)), hex.EncodeToString(sealed), enabled, admin)); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	s.keep(name, p)
	return s.trust(ctx, "A")
}

// trust has the identity provider trust the accountAdmin organization's service
// provider, as its metadata reads through replica.
func (s *ssoSteps) trust(ctx context.Context, replica string) error {
	r, err := s.browse(ctx, harness.NewJar(), replica, samlMetadataPath)
	if err != nil {
		return err
	}
	if r.Status != http.StatusOK {
		return fmt.Errorf("%w: the service provider metadata answered %d: %s", harness.ErrStep, r.Status, r.Body)
	}
	return s.idp.TrustServiceProvider(r.Body) //nolint:wrapcheck // names itself
}

// createSAMLSettings creates the accountAdmin organization's SAML settings
// through the SSO tag from the identity provider's metadata URL, its
// metadata XML, or an aggregate naming it and another. A created provider
// is the organization's default SAML provider, which the identity
// provider then trusts; a refusal is left for the scenario to check.
func (s *ssoSteps) createSAMLSettings(ctx context.Context, who, name, from, format, replica string) error {
	if format == "" {
		format = "TRANSIENT"
	}
	p, err := s.newSAMLProvider(format)
	if err != nil {
		return err
	}
	body := map[string]any{"metadata": s.idp.MetadataURL(), "dynamic": true, "nameIDFormat": format}
	switch from {
	case "metadata":
		body["metadata"], err = s.idp.MetadataXML()
		body["dynamic"] = false
	case "aggregate metadata":
		body["metadata"], err = s.idp.AggregateXML()
		body["dynamic"] = false
	}
	if err != nil {
		return err //nolint:wrapcheck // names itself
	}
	if format == "TRANSIENT" {
		body["claimMapping"] = map[string]any{"entries": []map[string]string{{"name": "subject", "value": "uid"}}}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	if err := s.w.SendAs(ctx, who, http.MethodPost, "/api/v1/saml", string(raw), replica); err != nil {
		return err //nolint:wrapcheck // names itself
	}
	created := s.w.Last()
	if created.Status != http.StatusCreated {
		return nil
	}
	var id kernel.ULID
	if err := s.w.Row(ctx, `SELECT id FROM identity_providers
		WHERE organization_id = $1 AND kind = 'SAML' AND is_default`,
		[]any{harness.UUIDOf(harness.AccountAdmin.Org)}, &id); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	p.id = id.String()
	s.keep(name, p)
	if err := s.trust(ctx, replica); err != nil {
		return err
	}
	// The answer the scenario checks is the create's, not the metadata's.
	s.w.Sent = append(s.w.Sent, created)
	return nil
}

// samlSignsIn queues the identity the identity provider signs in next
// for p: the NameID subject in p's format, and attributes from claims,
// each a string or an array of strings.
func (s *ssoSteps) samlSignsIn(p *ssoProvider, subject string, claims map[string]any) error {
	attrs := map[string][]string{}
	for name, v := range claims {
		switch v := v.(type) {
		case string:
			attrs[name] = []string{v}
		case []any:
			for _, e := range v {
				str, ok := e.(string)
				if !ok {
					return fmt.Errorf("%w: the attribute %s holds %v", harness.ErrStep, name, e)
				}
				attrs[name] = append(attrs[name], str)
			}
		default:
			return fmt.Errorf("%w: the attribute %s holds %v", harness.ErrStep, name, v)
		}
	}
	s.idp.SignInNext(deps.SAMLIdentity{NameID: subject, Format: p.format, Attributes: attrs})
	return nil
}

func (s *ssoSteps) samlSignsInFaulty(p *ssoProvider, subject, fault string) error {
	f, ok := deps.SAMLFaults[fault]
	if !ok {
		return fmt.Errorf("%w: the SAML identity provider has no fault %q", harness.ErrStep, fault)
	}
	s.idp.SignInNext(deps.SAMLIdentity{
		NameID: subject, Format: p.format, Attributes: map[string][]string{"uid": {subject}},
		Faults: []deps.SAMLFault{f},
	})
	return nil
}

// samlBackTo plays the browser at the identity provider the start sent
// it to, with the AuthnRequest in loc, and posts its Response to
// replica's assertion consumer service.
func (s *ssoSteps) samlBackTo(ctx context.Context, replica, loc string) error {
	a, err := deps.SAMLSignIn(ctx, s.idp.Client(), loc)
	if err != nil {
		return err //nolint:wrapcheck // names itself
	}
	if a.ACS != harness.PublicURL+samlACSPath {
		return fmt.Errorf("%w: the identity provider posts to %s", harness.ErrStep, a.ACS)
	}
	s.answer = a
	_, err = s.post(ctx, s.w.Jar, replica, a)
	return err
}

// post posts a's Response to replica's assertion consumer service from
// jar, as the identity provider's form does from the browser, and records
// the answer.
func (s *ssoSteps) post(ctx context.Context, jar *harness.Jar, replica string, a deps.SAMLAnswer) (harness.Response, error) {
	form := url.Values{"SAMLResponse": {a.SAMLResponse}}
	if a.RelayState != "" {
		form.Set("RelayState", a.RelayState)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.w.Base(replica)+samlACSPath,
		strings.NewReader(form.Encode()))
	if err != nil {
		return harness.Response{}, fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := jar.Do(req)
	if err != nil {
		return harness.Response{}, fmt.Errorf("POST %s: %w", samlACSPath, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return harness.Response{}, fmt.Errorf("POST %s: %w", samlACSPath, err)
	}
	r := harness.Response{Status: resp.StatusCode, Header: resp.Header, Body: body}
	s.w.Sent = append(s.w.Sent, r)
	return r, nil
}

// unsolicited has the identity provider post a Response that answers no
// request, signing login in, to replica.
func (s *ssoSteps) unsolicited(ctx context.Context, login, replica string) error {
	a, err := s.idp.Unsolicited(ctx, harness.PublicURL+samlMetadataPath, deps.SAMLIdentity{
		NameID: login, Format: saml.PersistentNameIDFormat,
	})
	if err != nil {
		return err //nolint:wrapcheck // names itself
	}
	_, err = s.post(ctx, s.w.Jar, replica, a)
	return err
}

func (s *ssoSteps) postAgain(ctx context.Context, replica string) error {
	if s.answer.SAMLResponse == "" {
		return fmt.Errorf("%w: no Response yet", harness.ErrStep)
	}
	_, err := s.post(ctx, s.w.Jar, replica, s.answer)
	return err
}

// postOther plays the browser at the identity provider for the last
// start, and posts its Response to replica from a browser holding no
// cookie.
func (s *ssoSteps) postOther(ctx context.Context, replica string) error {
	a, err := deps.SAMLSignIn(ctx, s.idp.Client(), s.start.Header.Get("Location"))
	if err != nil {
		return err //nolint:wrapcheck // names itself
	}
	s.answer = a
	_, err = s.post(ctx, harness.NewJar(), replica, a)
	return err
}

func (s *ssoSteps) seeOther(want string) error {
	r := s.w.Last()
	want = s.w.Resolve(want)
	if r.Status != http.StatusSeeOther || r.Header.Get("Location") != want {
		return fmt.Errorf("%w: answered %d to %q, want 303 to %q: %s", harness.ErrStep, r.Status,
			r.Header.Get("Location"), want, r.Body)
	}
	for _, c := range r.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "__Host-infraweave_session=") {
			return fmt.Errorf("%w: an unsolicited Response set %s", harness.ErrStep, c)
		}
	}
	return nil
}

// spMetadata checks the accountAdmin organization's service provider metadata:
// its entity ID is its own URL, its one assertion consumer service takes
// HTTP-POST, and it publishes a signing key and no encryption key.
func (s *ssoSteps) spMetadata(ctx context.Context, replica string) error {
	r, err := s.browse(ctx, harness.NewJar(), replica, samlMetadataPath)
	if err != nil {
		return err
	}
	md := string(r.Body)
	for _, want := range []string{
		`entityID="` + harness.PublicURL + samlMetadataPath + `"`,
		`Binding="` + saml.HTTPPostBinding + `" Location="` + harness.PublicURL + samlACSPath + `"`,
		`use="signing"`, `AuthnRequestsSigned="true"`,
	} {
		if !strings.Contains(md, want) {
			return fmt.Errorf("%w: the metadata lacks %s: %s", harness.ErrStep, want, md)
		}
	}
	if r.Status != http.StatusOK || r.Header.Get("Content-Type") != "application/samlmetadata+xml" ||
		strings.Contains(md, `use="encryption"`) || strings.Count(md, "AssertionConsumerService ") != 1 {
		return fmt.Errorf("%w: answered %d %s: %s", harness.ErrStep, r.Status, r.Header.Get("Content-Type"), md)
	}
	return nil
}

// keySealed checks that the provider's signing key is in secret_sealed
// alone: the settings, which the API answers, hold no key.
func (s *ssoSteps) keySealed(ctx context.Context, name string) error {
	p, err := s.named(name)
	if err != nil {
		return err
	}
	var n int
	var settings string
	if err := s.w.Row(ctx, `SELECT octet_length(secret_sealed), settings::text FROM identity_providers WHERE id = $1`,
		[]any{harness.UUIDOf(p.id)}, &n, &settings); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if n < 1000 || strings.Contains(settings, "PRIVATE KEY") || strings.Contains(settings, `"key"`) ||
		strings.Contains(settings, "secret") {
		return fmt.Errorf("%w: secret_sealed holds %d bytes and the settings %s", harness.ErrStep, n, settings)
	}
	return nil
}

func (s *ssoSteps) sessionsThrough(ctx context.Context, want int, name string) error {
	p, err := s.named(name)
	if err != nil {
		return err
	}
	n, err := s.w.Number(ctx, fmt.Sprintf(`SELECT count(*) FROM sessions WHERE identity_provider_id = '%s'`,
		harness.UUIDOf(p.id)))
	if err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if n != want {
		return fmt.Errorf("%w: %d sessions signed in through %s, want %d", harness.ErrStep, n, name, want)
	}
	return nil
}

// requestsSigned checks every AuthnRequest the identity provider accepted
// asked for format and was signed with RSA-SHA256.
func (s *ssoSteps) requestsSigned(format string) error {
	f, ok := nameIDFormats[format]
	reqs := s.idp.Requests()
	if !ok || len(reqs) == 0 {
		return fmt.Errorf("%w: %d requests, format %q", harness.ErrStep, len(reqs), format)
	}
	for _, r := range reqs {
		if !r.Signed || r.SigAlg != "http://www.w3.org/2001/04/xmldsig-more#rsa-sha256" || r.NameIDFormat != f {
			return fmt.Errorf("%w: the identity provider accepted %+v", harness.ErrStep, r)
		}
	}
	return nil
}
