package saml

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/x/samlsp"
	dsig "github.com/russellhaering/goxmldsig"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// The limits of an organization's service provider.
//
// ref: decision 0006 § "Human login"
const (
	// MaxMetadata is the largest identity provider metadata document read
	// from a URL; one identity provider's is a few kilobytes.
	MaxMetadata = 1 << 20
	// RefreshEvery is how long fetched metadata answers before it is
	// fetched again; a failed refresh keeps the last good metadata.
	RefreshEvery = time.Hour
	// ClockSkew is how far the identity provider's clock may be from ours.
	ClockSkew = 60 * time.Second
	// MaxResponse is the largest decoded Response Peek reads.
	MaxResponse = 1 << 20
	// certificateLife is how long a signing key's certificate is valid:
	// it is derived again from the key on each use, so it never needs a
	// renewal, and an identity provider that checks the validity of the
	// certificate it trusts finds it valid for the provider's life.
	certificateLife = 100 * 365 * 24 * time.Hour
)

// ErrKey refuses a signing key that is not RSA, which every SAML provider's
// is.
var ErrKey = errors.New("saml: the signing key is not RSA")

// ErrResponse refuses a SAMLResponse that is not a Response.
var ErrResponse = errors.New("saml: the SAMLResponse is not a Response")

// protocolNS is the SAML 2.0 protocol namespace, a Response's.
const protocolNS = "urn:oasis:names:tc:SAML:2.0:protocol"

// sha1Algorithms are the algorithm identifiers based on SHA-1 that an
// identity provider's metadata may offer.
var sha1Algorithms = map[string]bool{
	dsig.RSASHA1SignatureMethod:                   true,
	dsig.ECDSASHA1SignatureMethod:                 true,
	"http://www.w3.org/2000/09/xmldsig#dsa-sha1":  true,
	"http://www.w3.org/2000/09/xmldsig#hmac-sha1": true,
	"http://www.w3.org/2000/09/xmldsig#sha1":      true,
}

// Replay records each accepted assertion's hash until it expires; the pg
// store is one, shared by every replica.
type Replay interface {
	// AcceptSAMLAssertion records hash for org until expires, and
	// reports false when it is recorded already.
	AcceptSAMLAssertion(ctx context.Context, org kernel.OrganizationID, hash []byte, expires time.Time) (bool, error)
}

// Options are what a deployment or a test sets.
type Options struct {
	// Client fetches metadata URLs: the installation's outbound HTTPS
	// client, which trusts its roots.
	Client *http.Client
	Replay Replay
	// Refresh is how long fetched metadata answers; zero is RefreshEvery.
	Refresh time.Duration
	// OnFetchError hears of every failed metadata fetch, a refresh that
	// fails while the last good metadata answers included; nil ignores
	// them.
	OnFetchError func(error)
}

// Party is sso.SAMLParty: every organization's service provider, built
// per call over crewjam/saml's x/samlsp, with the metadata fetched from
// each provider's URL cached across calls.
type Party struct {
	o Options

	mu     sync.Mutex
	remote map[string]samlsp.MetadataFunc
}

var _ sso.SAMLParty = (*Party)(nil)

// New returns the party on o.
func New(o Options) *Party {
	if o.Refresh <= 0 {
		o.Refresh = RefreshEvery
	}
	if o.OnFetchError == nil {
		o.OnFetchError = func(error) {}
	}
	return &Party{o: o, remote: map[string]samlsp.MetadataFunc{}}
}

// metadata is the MetadataFunc of the provider id's settings s: its static
// XML, or its URL's, which is fetched through the outbound client, capped
// at MaxMetadata, refreshed every Refresh, and kept, as the last good
// metadata through a failed refresh, while the provider's URL is the
// same.
func (p *Party) metadata(s sso.Settings, id kernel.ULID) samlsp.MetadataFunc {
	if s.IDPMetadataURL == "" {
		return samlsp.StaticMetadataBytes([]byte(s.IDPMetadata))
	}
	key := id.String() + " " + s.IDPMetadataURL
	p.mu.Lock()
	defer p.mu.Unlock()
	f, ok := p.remote[key]
	if !ok {
		f = samlsp.RemoteMetadata(s.IDPMetadataURL,
			samlsp.WithHTTPClient(p.o.Client),
			samlsp.WithMaxMetadataSize(MaxMetadata),
			samlsp.WithRefreshInterval(p.o.Refresh),
			samlsp.WithFetchErrorHandler(p.o.OnFetchError))
		p.remote[key] = f
	}
	return f
}

// IdentityProvider implements sso.SAMLParty. Metadata naming several
// identity providers, as an aggregate does, or whose algorithms are SHA-1
// alone, is sso.ErrMetadata; a URL that answers no metadata is
// sso.ErrProvider when it cannot be fetched at all.
func (p *Party) IdentityProvider(ctx context.Context, s sso.Settings, id kernel.ULID) (string, error) {
	md, err := p.metadata(s, id)(ctx)
	if err != nil {
		if s.IDPMetadataURL != "" && !p.reachable(ctx, s.IDPMetadataURL) {
			return "", fmt.Errorf("%w: metadata %s: %w", sso.ErrProvider, s.IDPMetadataURL, err)
		}
		return "", fmt.Errorf("%w: %w", sso.ErrMetadata, err)
	}
	if err := checkAlgorithms(md); err != nil {
		return "", err
	}
	return md.EntityID, nil
}

// reachable reports whether url answers a GET with a 2xx status through
// the outbound client: a URL that does answers metadata that was refused.
func (p *Party) reachable(ctx context.Context, raw string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return false
	}
	resp, err := p.o.Client.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, MaxMetadata))
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

// checkAlgorithms refuses metadata whose identity provider offers SHA-1
// alone: every signing method, or every digest method, it lists, on its
// entity or its IDPSSODescriptor, is SHA-1, as such an identity provider
// signs only with SHA-1, which the service provider refuses.
func checkAlgorithms(md *saml.EntityDescriptor) error {
	var signing, digest []string
	add := func(e *saml.Extensions) {
		if e == nil {
			return
		}
		for _, m := range e.SigningMethods {
			signing = append(signing, m.Algorithm)
		}
		for _, m := range e.DigestMethods {
			digest = append(digest, m.Algorithm)
		}
	}
	add(md.Extensions)
	for _, d := range md.IDPSSODescriptors {
		add(d.Extensions)
	}
	for name, algs := range map[string][]string{"signing": signing, "digest": digest} {
		if len(algs) > 0 && allSHA1(algs) {
			return fmt.Errorf("%w: every %s method %s offers is SHA-1", sso.ErrMetadata, name, md.EntityID)
		}
	}
	return nil
}

func allSHA1(algs []string) bool {
	for _, a := range algs {
		if !sha1Algorithms[a] {
			return false
		}
	}
	return true
}

// config is sp's service provider: its entity ID and assertion consumer
// service, its signing key and the certificate derived from it, which
// sign AuthnRequests with RSA-SHA256, the NameID format it asks for, the
// clock skew, the outbound client, and the replay record of its
// organization. It publishes no encryption key, so no identity provider
// encrypts an assertion to it.
func (p *Party) config(sp sso.ServiceProvider) (*samlsp.Config, error) {
	key, cert, err := signingKey(sp)
	if err != nil {
		return nil, err
	}
	cfg, err := samlsp.New(sp.EntityID, p.metadata(sp.Provider.Settings, sp.Provider.ID),
		samlsp.WithSigningKey(key, cert),
		samlsp.SignAuthnRequests,
		samlsp.WithSignatureMethod(dsig.RSASHA256SignatureMethod),
		samlsp.WithACSURL(sp.ACSURL),
		samlsp.WithNameIDFormat(saml.NameIDFormat(sp.Provider.Settings.NameIDFormat.URI())),
		samlsp.WithClockSkew(ClockSkew),
		samlsp.WithHTTPClient(p.o.Client),
		samlsp.WithReplayState(replayState{org: sp.Provider.OrganizationID, r: p.o.Replay}))
	if err != nil {
		return nil, fmt.Errorf("saml: service provider %s: %w", sp.EntityID, err)
	}
	return cfg, nil
}

// signingKey opens sp's PKCS #8 signing key and derives its self-signed
// certificate. The certificate is the same on every call, as an RSA
// PKCS #1 v1.5 signature is deterministic and every field comes from the
// key and the provider: an identity provider that trusts it keeps
// trusting it.
func signingKey(sp sso.ServiceProvider) (crypto.Signer, *x509.Certificate, error) {
	parsed, err := x509.ParsePKCS8PrivateKey(sp.Key)
	if err != nil {
		return nil, nil, fmt.Errorf("saml: the signing key of %s: %w", sp.Provider.ID, err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, nil, fmt.Errorf("%w: the signing key of %s is a %T", ErrKey, sp.Provider.ID, parsed)
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, nil, fmt.Errorf("saml: the signing key of %s: %w", sp.Provider.ID, err)
	}
	h := sha256.Sum256(pub)
	from := sp.Provider.CreatedAt.UTC().Truncate(time.Second)
	tmpl := &x509.Certificate{
		SerialNumber: new(big.Int).SetBytes(h[:16]),
		Subject:      pkix.Name{CommonName: "infraweave SAML service provider " + sp.Provider.ID.String()},
		NotBefore:    from,
		NotAfter:     from.Add(certificateLife),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(nil, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("saml: the certificate of %s: %w", sp.Provider.ID, err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, fmt.Errorf("saml: the certificate of %s: %w", sp.Provider.ID, err)
	}
	return key, cert, nil
}

// Metadata implements sso.SAMLParty.
func (p *Party) Metadata(ctx context.Context, sp sso.ServiceProvider) ([]byte, error) {
	cfg, err := p.config(sp)
	if err != nil {
		return nil, err
	}
	out, err := cfg.MetadataXML(ctx)
	if err != nil {
		return nil, fmt.Errorf("saml: metadata of %s: %w", sp.EntityID, err)
	}
	return out, nil
}

// AuthnRequest implements sso.SAMLParty with the HTTP-Redirect binding,
// whose query carries the request's RSA-SHA256 signature.
func (p *Party) AuthnRequest(ctx context.Context, sp sso.ServiceProvider, relayState string) (string, string, error) {
	cfg, err := p.config(sp)
	if err != nil {
		return "", "", err
	}
	msg, err := cfg.AuthnRequest(ctx, relayState, samlsp.WithBinding(saml.HTTPRedirectBinding))
	if err != nil {
		return "", "", fmt.Errorf("saml: AuthnRequest of %s: %w", sp.EntityID, err)
	}
	return msg.RedirectURL().String(), msg.ID, nil
}

// Assertion implements sso.SAMLParty. The Response must answer requestID
// from the identity provider of sp's provider; x/samlsp also refuses an
// unsolicited one, SHA-1 signatures and digests, an assertion outside its
// times by more than ClockSkew, and one this organization accepted before.
// Metadata that cannot be read is sso.ErrProvider.
func (p *Party) Assertion(ctx context.Context, sp sso.ServiceProvider, response, requestID string) (sso.Assertion, error) {
	entity, err := p.IdentityProvider(ctx, sp.Provider.Settings, sp.Provider.ID)
	if err != nil {
		return sso.Assertion{}, fmt.Errorf("%w: %w", sso.ErrProvider, err)
	}
	cfg, err := p.config(sp)
	if err != nil {
		return sso.Assertion{}, err
	}
	form := url.Values{"SAMLResponse": {response}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sp.ACSURL, strings.NewReader(form.Encode()))
	if err != nil {
		return sso.Assertion{}, fmt.Errorf("saml: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	a, err := cfg.ParseResponse(ctx, req, samlsp.WithRequestID(requestID), samlsp.WithExpectedIssuer(entity))
	if err != nil {
		if inner := errors.Unwrap(err); inner != nil {
			err = inner
		}
		return sso.Assertion{}, fmt.Errorf("%w: %w", sso.ErrToken, err)
	}
	out := sso.Assertion{
		Issuer: a.Issuer, NameID: a.NameID.Value, NameIDFormat: a.NameID.Format,
		Attributes: map[string][]string{},
	}
	if len(a.SessionIndexes) > 0 {
		out.SessionIndex = a.SessionIndexes[0]
	}
	for _, at := range a.Attributes {
		out.Attributes[at.Name] = append(out.Attributes[at.Name], at.Values...)
	}
	for _, at := range a.Attributes {
		if _, taken := out.Attributes[at.FriendlyName]; at.FriendlyName != "" && !taken {
			out.Attributes[at.FriendlyName] = at.Values
		}
	}
	return out, nil
}

// Peek implements sso.SAMLParty: the issuer as x/samlsp peeks it, and the
// InResponseTo of the Response element, which must be the document's
// root.
func (p *Party) Peek(response string) (string, string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(response), ""))
	if err != nil || len(raw) > MaxResponse {
		return "", "", fmt.Errorf("%w: not a base64 document within 1 MiB", ErrResponse)
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	var inResponseTo string
	for {
		tok, err := d.Token()
		if err != nil {
			return "", "", fmt.Errorf("saml: the SAMLResponse is no Response: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if se.Name.Space != protocolNS || se.Name.Local != "Response" {
			return "", "", fmt.Errorf("%w: a %s", ErrResponse, se.Name.Local)
		}
		for _, a := range se.Attr {
			if a.Name.Space == "" && a.Name.Local == "InResponseTo" {
				inResponseTo = a.Value
			}
		}
		break
	}
	form := url.Values{"SAMLResponse": {response}}
	req, err := http.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode())) //nolint:noctx // read in place, never sent
	if err != nil {
		return "", "", fmt.Errorf("saml: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	issuer, err := samlsp.PeekUnverifiedIssuer(req)
	if err != nil {
		return "", "", fmt.Errorf("saml: the Response's issuer: %w", err)
	}
	return issuer, inResponseTo, nil
}

// replayState is an organization's record of the assertions it accepted.
// The key is x/samlsp's ReplayKey, the SHA-256 of the identity provider's
// entity ID and the assertion's ID.
type replayState struct {
	org kernel.OrganizationID
	r   Replay
}

// Consume implements samlsp.ReplayState.
func (s replayState) Consume(ctx context.Context, key []byte, expires time.Time) error {
	fresh, err := s.r.AcceptSAMLAssertion(ctx, s.org, key, expires)
	if err != nil {
		return err //nolint:wrapcheck // the store names the write
	}
	if !fresh {
		return saml.ErrAssertionReplayed
	}
	return nil
}
