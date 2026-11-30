package sso

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/organization"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// The NameID formats as SAML names them.
//
// ref: SAML 2.0 Core, section 8.3
const (
	NameIDTransientURI  = "urn:oasis:names:tc:SAML:2.0:nameid-format:transient"
	NameIDPersistentURI = "urn:oasis:names:tc:SAML:2.0:nameid-format:persistent"
	NameIDEmailURI      = "urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress"
)

// URI is the NameID format f as SAML names it, transient for none.
func (f NameIDFormat) URI() string {
	switch f {
	case NameIDPersistent:
		return NameIDPersistentURI
	case NameIDEmail:
		return NameIDEmailURI
	}
	return NameIDTransientURI
}

// ErrMetadata refuses identity provider metadata: not metadata, naming
// more than one identity provider, or offering only SHA-1 signatures.
var ErrMetadata = errors.New("SAML metadata refused")

// ServiceProvider is an organization's SAML service provider for one of
// its providers: its entity ID, the URL of its metadata, and its assertion
// consumer service. Key is the provider's signing key, PKCS #8 DER.
type ServiceProvider struct {
	EntityID string
	ACSURL   string
	Key      []byte
	Provider Provider
}

// Assertion is what a verified SAML Response says of the person: its
// issuer, the NameID and its format, the session index a single logout
// names, and the attributes by name, each also under its friendly name.
type Assertion struct {
	Issuer       string
	NameID       string
	NameIDFormat string
	SessionIndex string
	Attributes   map[string][]string
}

// SAMLParty speaks SAML 2.0 Web Browser SSO as an organization's service
// provider; the access domain's SAML adapter is one.
type SAMLParty interface {
	// IdentityProvider reads the identity provider metadata s names,
	// static or fetched from its URL, and answers its entity ID; id is the
	// provider's, whose fetched metadata it caches. Metadata it refuses is
	// ErrMetadata, and a URL it cannot fetch ErrProvider.
	IdentityProvider(ctx context.Context, s Settings, id kernel.ULID) (string, error)
	// Metadata is sp's metadata: its entity ID, its assertion consumer
	// service with the HTTP-POST binding, and its signing certificate.
	Metadata(ctx context.Context, sp ServiceProvider) ([]byte, error)
	// AuthnRequest answers where the browser carries a new AuthnRequest
	// from sp, signed with RSA-SHA256, to its identity provider with
	// relayState, and the request's ID.
	AuthnRequest(ctx context.Context, sp ServiceProvider, relayState string) (string, string, error)
	// Assertion verifies the base64 Response sp's assertion consumer
	// service received as the answer to the AuthnRequest requestID from
	// its identity provider, accepting each assertion once, and answers
	// its assertion. A Response it refuses is ErrToken.
	Assertion(ctx context.Context, sp ServiceProvider, response, requestID string) (Assertion, error)
	// Peek reads the issuer and InResponseTo of the base64 Response,
	// unverified.
	Peek(response string) (string, string, error)
}

// SAMLPath is the path of an organization's SAML service provider route
// pattern, its metadata or its assertion consumer service.
func SAMLPath(pattern string, org kernel.Slug) string {
	return strings.Replace(pattern, "{organization}", url.PathEscape(string(org)), 1)
}

// SAMLIdentity reads a verified assertion through the claim mapping: the
// subject from the mapped attribute or, under a persistent NameID format
// without one, the NameID, which must then be persistent; the login, name
// and e-mail from their mapped attributes, the login falling back to the
// subject, the name to the login, and the e-mail to an e-mail NameID; the
// groups from the mapped attribute, Teams by default; and the session
// index as the session. A missing subject refuses the sign-in.
//
// ref: decision 0006 § "Human login"
func (s Settings) SAMLIdentity(a Assertion) (Identity, error) {
	m := s.Claims(SAML)
	first := func(t Target) string {
		for _, name := range m[t] {
			for _, v := range a.Attributes[name] {
				if v != "" {
					return v
				}
			}
		}
		return ""
	}
	out := Identity{SID: a.SessionIndex}
	switch {
	case len(m[TargetSubject]) > 0:
		out.Subject = first(TargetSubject)
		if out.Subject == "" {
			return Identity{}, fmt.Errorf("%w: no subject in the attribute %s", ErrToken, m[TargetSubject][0])
		}
	case s.NameIDFormat != NameIDPersistent:
		return Identity{}, fmt.Errorf("%w: a %s NameID names no subject, and no attribute is mapped", ErrToken, s.NameIDFormat)
	case a.NameIDFormat != NameIDPersistentURI || a.NameID == "":
		return Identity{}, fmt.Errorf("%w: the NameID is not persistent", ErrToken)
	default:
		out.Subject = a.NameID
	}
	out.Login = first(TargetLogin)
	if out.Login == "" {
		out.Login = out.Subject
	}
	out.Name = first(TargetName)
	if out.Name == "" {
		out.Name = out.Login
	}
	out.Email = first(TargetEmail)
	if out.Email == "" && a.NameIDFormat == NameIDEmailURI {
		out.Email = a.NameID
	}
	out.Groups = []string{}
	for _, name := range m[TargetGroups] {
		for _, g := range a.Attributes[name] {
			if g != "" && !slices.Contains(out.Groups, g) {
				out.Groups = append(out.Groups, g)
			}
		}
	}
	return out, nil
}

// Unsolicited answers a Response that names no request, an IdP-initiated
// one, with the start of a sign-in through the provider its unverified
// issuer picks, at Path.
type Unsolicited struct{ Path string }

func (u *Unsolicited) Error() string { return "an unsolicited SAML Response; sign in at " + u.Path }

// ACS is a SAML Response as the browser posts it to an organization's
// assertion consumer service.
type ACS struct {
	Organization string
	Response     string
	RelayState   string
	// Cookie is the browser's RequestCookie value.
	Cookie string
	// By is the browser's live session's principal, nil for none.
	By *kernel.Principal
	IP string
}

// startSAML starts a sign-in through the SAML provider p: it builds the
// signed AuthnRequest with a new RelayState, and stores the request, its
// state the RelayState's SHA-256 and its nonce the AuthnRequest's ID,
// bound to a new browser cookie that reaches the cross-site POST of the
// identity provider's answer.
func (s *SignIn) startSAML(ctx context.Context, org organization.Organization, p Provider, purpose Purpose, returnTo string) (Started, error) {
	sp, err := s.serviceProvider(ctx, org, p)
	if err != nil {
		return Started{}, err
	}
	relay, cookie := random(), random()
	loc, id, err := s.d.SAML.AuthnRequest(ctx, sp, relay)
	if err != nil {
		return Started{}, fmt.Errorf("%w: %w", ErrProvider, err)
	}
	now := s.d.Now()
	r := Request{
		ID: kernel.NewULID(), OrganizationID: org.ID, ProviderID: p.ID, Purpose: purpose,
		StateHash: digest(relay), Nonce: id, BrowserHash: digest(cookie), ReturnTo: returnTo,
		CreatedAt: now, ExpiresAt: now.Add(RequestTTL),
	}
	if err := s.d.Store.CreateSignInRequest(ctx, r); err != nil {
		return Started{}, err //nolint:wrapcheck // the store names the write
	}
	return Started{Location: loc, Cookie: cookie, Expires: r.ExpiresAt, CrossSite: true}, nil
}

// serviceProvider is org's service provider for its SAML provider p,
// with p's signing key opened.
func (s *SignIn) serviceProvider(ctx context.Context, org organization.Organization, p Provider) (ServiceProvider, error) {
	key, err := s.d.Store.ProviderSecret(ctx, org.ID, p.ID)
	if err != nil {
		return ServiceProvider{}, err //nolint:wrapcheck // the store names the read
	}
	base := strings.TrimSuffix(s.d.PublicURL, "/")
	return ServiceProvider{
		EntityID: base + SAMLPath(accessapi.SAMLMetadataPattern, org.Slug),
		ACSURL:   base + SAMLPath(accessapi.SAMLACSPattern, org.Slug),
		Key:      key.Reveal(),
		Provider: p,
	}, nil
}

// SAMLMetadata is the service provider metadata of the organization slug
// names, for its default SAML provider: port.ErrNotFound when it has none.
// It is served whether the provider is enabled or not, since its identity
// provider needs it before the first sign-in.
func (s *SignIn) SAMLMetadata(ctx context.Context, slug string) ([]byte, error) {
	org, err := s.organization(ctx, slug)
	if err != nil {
		return nil, err
	}
	ps, err := s.d.Store.Providers(ctx, org.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	i := slices.IndexFunc(ps, func(p Provider) bool { return p.Kind == SAML && p.Default })
	if i < 0 {
		return nil, fmt.Errorf("%w: SAML provider of %s", port.ErrNotFound, org.Slug)
	}
	sp, err := s.serviceProvider(ctx, org, ps[i])
	if err != nil {
		return nil, err
	}
	return s.d.SAML.Metadata(ctx, sp) //nolint:wrapcheck // the adapter names the failure
}

// ACS finishes the SAML sign-in the RelayState names, once, for the
// browser that started it, at the organization's assertion consumer
// service: the Response must answer the request's AuthnRequest from its
// provider's identity provider, and its assertion, accepted once, signs
// the identity in as Callback's does. A Response that names no request is
// *Unsolicited, sending the browser to start a sign-in through the
// provider whose identity provider its unverified issuer names; nothing
// else of it is read. Every refusal leaves no session.
//
// ref: decision 0006 § "Human login"
func (s *SignIn) ACS(ctx context.Context, in ACS) (SignedIn, error) {
	org, err := s.organization(ctx, in.Organization)
	if err != nil {
		return SignedIn{}, err
	}
	issuer, inResponseTo, err := s.d.SAML.Peek(in.Response)
	if err != nil {
		return SignedIn{}, fmt.Errorf("%w: %w", ErrToken, err)
	}
	if inResponseTo == "" {
		return SignedIn{}, s.unsolicited(ctx, org, issuer)
	}
	if in.RelayState == "" || in.Cookie == "" {
		return SignedIn{}, ErrRequest
	}
	r, err := s.d.Store.ConsumeSignInRequest(ctx, digest(in.RelayState), digest(in.Cookie))
	if errors.Is(err, port.ErrNotFound) {
		return SignedIn{}, ErrRequest
	}
	if err != nil {
		return SignedIn{}, err //nolint:wrapcheck // the store names the write
	}
	if r.OrganizationID != org.ID {
		return SignedIn{}, fmt.Errorf("%w: the request is another organization's", ErrRequest)
	}
	p, err := s.d.Store.Provider(ctx, r.OrganizationID, r.ProviderID)
	if errors.Is(err, port.ErrNotFound) {
		return SignedIn{}, fmt.Errorf("%w: the provider is gone", ErrNotOffered)
	}
	if err != nil {
		return SignedIn{}, err //nolint:wrapcheck // the store names the read
	}
	if p.Kind != SAML {
		return SignedIn{}, fmt.Errorf("%w: the request is a %s sign-in's", ErrRequest, p.Kind)
	}
	sp, err := s.serviceProvider(ctx, org, p)
	if err != nil {
		return SignedIn{}, err
	}
	a, err := s.d.SAML.Assertion(ctx, sp, in.Response, r.Nonce)
	if err != nil {
		return SignedIn{}, err //nolint:wrapcheck // the adapter marks ErrToken and ErrProvider
	}
	id, err := p.Settings.SAMLIdentity(a)
	if err != nil {
		return SignedIn{}, err
	}
	return s.finish(ctx, p, r, SignInRecord{Provider: p, Identity: id}, in.By, in.IP)
}

// unsolicited is the *Unsolicited that starts a sign-in through org's
// SAML provider whose identity provider is issuer, or ErrNotOffered when
// none is.
func (s *SignIn) unsolicited(ctx context.Context, org organization.Organization, issuer string) error {
	ps, err := s.d.Store.Providers(ctx, org.ID)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	for _, p := range ps {
		if p.Kind != SAML || issuer == "" {
			continue
		}
		if entity, err := s.d.SAML.IdentityProvider(ctx, p.Settings, p.ID); err == nil && entity == issuer {
			return &Unsolicited{Path: SAMLPath(accessapi.SignInOrganizationPattern, org.Slug) + "/" + p.ID.String()}
		}
	}
	return fmt.Errorf("%w: an unsolicited Response from %q, which no SAML provider names", ErrNotOffered, issuer)
}
