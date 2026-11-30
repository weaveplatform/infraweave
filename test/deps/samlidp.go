package deps

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/x/samlidp"
	"github.com/go-chi/chi/v5"
)

// SAMLIdP is the @saml dependency run in process: a SAML 2.0 identity
// provider on loopback over TLS, as infraweave fetches metadata over HTTPS
// only, on chi, over crewjam/saml's x/samlidp. It signs its Responses and
// assertions with RSA-SHA256 under an RSA-2048 key, answers each signed
// AuthnRequest of a service provider it trusts with the identity a
// scenario queues, whose NameID, NameID format and attributes the scenario
// chooses, and gets wrong what the identity's faults say. A server trusts
// its TLS certificate through CertPEM.
type SAMLIdP struct {
	srv *httptest.Server
	cfg *samlidp.Config
	// other is a second identity provider, with its own entity ID and key,
	// which answers FaultSAMLWrongIssuer's sign-ins and which the
	// aggregate metadata lists beside this one.
	other *samlidp.Config
	key   *rsa.PrivateKey

	mu        sync.Mutex
	sps       map[string]*saml.EntityDescriptor
	queue     []SAMLIdentity
	requests  []SAMLRequest
	aggregate bool
	fetches   int
	// assertions are the IDs of the assertions answered, oldest first,
	// which FaultSAMLReplay reuses.
	assertions []string
}

// SAMLIdentity is who the identity provider signs in at its next
// AuthnRequest: its NameID in the format Format, saml's URI for it, and
// its attributes by name.
type SAMLIdentity struct {
	NameID     string
	Format     saml.NameIDFormat
	Attributes map[string][]string
	Faults     []SAMLFault
}

// SAMLFault is a way the identity provider misbehaves for one sign-in,
// which a service provider must refuse.
type SAMLFault string

// The faults a SAML sign-in can choose.
const (
	// FaultSAMLSHA1 signs the Response and the assertion with RSA-SHA1 and
	// digests them with SHA-1, computed by sha1Sum, as crypto/sha1 is
	// refused in the certified FIPS mode.
	FaultSAMLSHA1 SAMLFault = "sha1"
	// FaultSAMLReplay answers with the ID of the assertion answered last,
	// in a Response to the new request, signed afresh.
	FaultSAMLReplay SAMLFault = "replayed-assertion"
	// FaultSAMLWrongInResponseTo answers another request's ID.
	FaultSAMLWrongInResponseTo SAMLFault = "wrong-in-response-to"
	// FaultSAMLWrongIssuer answers from the other identity provider.
	FaultSAMLWrongIssuer SAMLFault = "wrong-issuer"
	// FaultSAMLExpired answers an assertion that expired ten minutes ago.
	FaultSAMLExpired SAMLFault = "expired"
)

// SAMLFaults are every SAML fault by name.
var SAMLFaults = map[string]SAMLFault{}

func init() {
	for _, f := range []SAMLFault{
		FaultSAMLSHA1, FaultSAMLReplay, FaultSAMLWrongInResponseTo, FaultSAMLWrongIssuer, FaultSAMLExpired,
	} {
		SAMLFaults[string(f)] = f
	}
}

// SAMLRequest is an AuthnRequest as the identity provider received it:
// its ID, the service provider, the signature algorithm of its
// HTTP-Redirect query, and the NameID format it asked for.
type SAMLRequest struct {
	ID, ServiceProvider, SigAlg string
	NameIDFormat                saml.NameIDFormat
	Signed                      bool
}

// SAMLAnswer is a Response as the identity provider's form posts it to a
// service provider's assertion consumer service.
type SAMLAnswer struct {
	ACS, SAMLResponse, RelayState string
}

// ErrSAMLIdP reports a call to or from the identity provider that failed.
var ErrSAMLIdP = errors.New("saml identity provider")

// StartSAMLIdP starts an identity provider, and the other one beside it,
// each with a fresh RSA-2048 key.
func StartSAMLIdP() (*SAMLIdP, error) {
	i := &SAMLIdP{sps: map[string]*saml.EntityDescriptor{}}
	r := chi.NewRouter()
	r.Get("/metadata", i.metadata)
	r.Get("/sso", i.sso)
	r.Get("/other/metadata", func(w http.ResponseWriter, _ *http.Request) { i.other.ServeMetadata(w, nil) })
	i.srv = httptest.NewTLSServer(r)
	var err error
	if i.key, i.cfg, err = i.newConfig(i.srv.URL); err != nil {
		i.srv.Close()
		return nil, err
	}
	if _, i.other, err = i.newConfig(i.srv.URL + "/other"); err != nil {
		i.srv.Close()
		return nil, err
	}
	return i, nil
}

// newConfig is an identity provider whose entity ID is base's metadata
// URL, signing with a new key under a self-signed certificate, for the
// service providers the scenario trusts.
func (i *SAMLIdP) newConfig(base string) (*rsa.PrivateKey, *samlidp.Config, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: key: %w", ErrSAMLIdP, err)
	}
	der, err := selfSigned(key)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: certificate: %w", ErrSAMLIdP, err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: certificate: %w", ErrSAMLIdP, err)
	}
	cfg, err := samlidp.New(base+"/metadata", i.serviceProvider,
		samlidp.WithSigningKey(key, cert),
		samlidp.WithSSOURL(i.srv.URL+"/sso"),
		samlidp.RequireSignedAuthnRequests,
		samlidp.WithNameIDFormats(saml.TransientNameIDFormat, saml.PersistentNameIDFormat, saml.EmailAddressNameIDFormat))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrSAMLIdP, err)
	}
	return key, cfg, nil
}

// serviceProvider is samlidp.ServiceProviderFunc over the service
// providers TrustServiceProvider registered.
func (i *SAMLIdP) serviceProvider(_ context.Context, entityID string) (*saml.EntityDescriptor, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	md, ok := i.sps[entityID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", samlidp.ErrUnknownServiceProvider, entityID)
	}
	return md, nil
}

// URL is the identity provider's base URL.
func (i *SAMLIdP) URL() string { return i.srv.URL }

// EntityID is the identity provider's entity ID, its metadata's URL.
func (i *SAMLIdP) EntityID() string { return i.cfg.EntityID() }

// MetadataURL is where the identity provider serves its metadata.
func (i *SAMLIdP) MetadataURL() string { return i.srv.URL + "/metadata" }

// CertPEM is the TLS certificate a client trusts the identity provider
// by.
func (i *SAMLIdP) CertPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: i.srv.Certificate().Raw})
}

// Client is an HTTP client that trusts the identity provider and follows
// no redirect.
func (i *SAMLIdP) Client() *http.Client {
	c := *i.srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

// Close stops the identity provider.
func (i *SAMLIdP) Close() { i.srv.Close() }

// MetadataXML is the identity provider's metadata, as its URL serves it
// unless ServeAggregate is on.
func (i *SAMLIdP) MetadataXML() (string, error) {
	b, err := i.cfg.MetadataXML()
	if err != nil {
		return "", fmt.Errorf("%w: metadata: %w", ErrSAMLIdP, err)
	}
	return string(b), nil
}

// AggregateXML is metadata naming two identity providers, this one and the
// other, in one EntitiesDescriptor, as a federation's aggregate does.
func (i *SAMLIdP) AggregateXML() (string, error) {
	agg := saml.EntitiesDescriptor{EntityDescriptors: []saml.EntityDescriptor{*i.cfg.Metadata(), *i.other.Metadata()}}
	b, err := xml.Marshal(agg)
	if err != nil {
		return "", fmt.Errorf("%w: aggregate: %w", ErrSAMLIdP, err)
	}
	return string(b), nil
}

// ServeAggregate makes the metadata URL serve AggregateXML, or, off, the
// identity provider's own metadata again.
func (i *SAMLIdP) ServeAggregate(on bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.aggregate = on
}

// MetadataFetches counts the metadata URL's reads.
func (i *SAMLIdP) MetadataFetches() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.fetches
}

func (i *SAMLIdP) metadata(w http.ResponseWriter, _ *http.Request) {
	i.mu.Lock()
	i.fetches++
	agg := i.aggregate
	i.mu.Unlock()
	doc, err := i.MetadataXML()
	if agg {
		doc, err = i.AggregateXML()
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	_, _ = io.WriteString(w, doc)
}

// TrustServiceProvider registers a service provider's metadata, as its
// metadata URL serves it, with the identity provider and the other one.
func (i *SAMLIdP) TrustServiceProvider(metadata []byte) error {
	md, err := samlidp.ParseMetadata(metadata)
	if err != nil {
		return fmt.Errorf("%w: service provider metadata: %w", ErrSAMLIdP, err)
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.sps[md.EntityID] = md
	return nil
}

// SignInNext queues the identity the next AuthnRequest signs in.
func (i *SAMLIdP) SignInNext(id SAMLIdentity) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.queue = append(i.queue, id)
}

// Requests are the AuthnRequests the identity provider accepted.
func (i *SAMLIdP) Requests() []SAMLRequest {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Clone(i.requests)
}

// sso verifies an AuthnRequest and answers it with the next identity's
// Response, as a form that posts itself to the service provider's
// assertion consumer service.
func (i *SAMLIdP) sso(w http.ResponseWriter, r *http.Request) {
	req, err := i.cfg.ParseAuthnRequest(r.Context(), r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	i.mu.Lock()
	i.requests = append(i.requests, SAMLRequest{
		ID: req.ID, ServiceProvider: req.ServiceProvider, SigAlg: r.URL.Query().Get("SigAlg"),
		NameIDFormat: req.NameIDFormat, Signed: req.Signed,
	})
	if len(i.queue) == 0 {
		i.mu.Unlock()
		http.Error(w, "no identity is queued", http.StatusForbidden)
		return
	}
	id := i.queue[0]
	i.queue = i.queue[1:]
	i.mu.Unlock()
	a, err := i.answer(r.Context(), req, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writePostForm(w, a)
}

// Unsolicited is an IdP-initiated Response to the service provider sp for
// id, which names no request.
func (i *SAMLIdP) Unsolicited(ctx context.Context, sp string, id SAMLIdentity) (SAMLAnswer, error) {
	req, err := i.cfg.IDPInitiated(ctx, sp, "")
	if err != nil {
		return SAMLAnswer{}, fmt.Errorf("%w: IdP-initiated: %w", ErrSAMLIdP, err)
	}
	return i.answer(ctx, req, id)
}

// answer is the Response to req signing id in, with id's faults.
func (i *SAMLIdP) answer(ctx context.Context, req *samlidp.AuthnRequest, id SAMLIdentity) (SAMLAnswer, error) {
	cfg := i.cfg
	now := time.Now()
	i.mu.Lock()
	var last string
	if n := len(i.assertions); n > 0 {
		last = i.assertions[n-1]
	}
	i.mu.Unlock()
	var issued string
	edit := func(a *saml.Assertion) error {
		if slices.Contains(id.Faults, FaultSAMLReplay) {
			if last == "" {
				return fmt.Errorf("%w: no assertion to replay", ErrSAMLIdP)
			}
			a.ID = last
		}
		if slices.Contains(id.Faults, FaultSAMLExpired) {
			past := now.Add(-10 * time.Minute)
			a.IssueInstant = past.Add(-5 * time.Minute)
			if a.Conditions != nil {
				a.Conditions.NotBefore, a.Conditions.NotOnOrAfter = past.Add(-5*time.Minute), past
			}
			if a.Subject != nil {
				for j := range a.Subject.SubjectConfirmations {
					if d := a.Subject.SubjectConfirmations[j].SubjectConfirmationData; d != nil {
						d.NotOnOrAfter = past
					}
				}
			}
		}
		issued = a.ID
		return nil
	}
	if slices.Contains(id.Faults, FaultSAMLWrongInResponseTo) {
		other := *req
		other.ID = "id-" + randomHex(16)
		req = &other
	}
	if slices.Contains(id.Faults, FaultSAMLWrongIssuer) {
		cfg = i.other
	}
	subject := samlidp.Subject{
		NameID: id.NameID, NameIDFormat: id.Format, AuthnInstant: now,
		SessionIndex: "session-" + randomHex(8),
	}
	for _, name := range slices.Sorted(maps.Keys(id.Attributes)) {
		subject.Attributes = append(subject.Attributes, samlidp.Attribute{Name: name, Values: id.Attributes[name]})
	}
	msg, err := cfg.Response(ctx, req, subject, samlidp.WithAssertion(edit))
	if err != nil {
		return SAMLAnswer{}, fmt.Errorf("%w: response: %w", ErrSAMLIdP, err)
	}
	i.mu.Lock()
	i.assertions = append(i.assertions, issued)
	i.mu.Unlock()
	v := msg.FormValues()
	out := SAMLAnswer{ACS: msg.Destination, SAMLResponse: v["SAMLResponse"], RelayState: v["RelayState"]}
	if !slices.Contains(id.Faults, FaultSAMLSHA1) {
		return out, nil
	}
	raw, err := base64.StdEncoding.DecodeString(out.SAMLResponse)
	if err != nil {
		return SAMLAnswer{}, fmt.Errorf("%w: response: %w", ErrSAMLIdP, err)
	}
	resigned, err := ResignSHA1(raw, i.key)
	if err != nil {
		return SAMLAnswer{}, err
	}
	out.SAMLResponse = base64.StdEncoding.EncodeToString(resigned)
	return out, nil
}

// writePostForm answers a's form, which posts its fields to its assertion
// consumer service, as x/samlidp's own form does.
func writePostForm(w http.ResponseWriter, a SAMLAnswer) {
	var b bytes.Buffer
	fmt.Fprintf(&b, `<!DOCTYPE html><html><body><form method="post" action="%s" id="SAMLForm">`, html.EscapeString(a.ACS))
	fmt.Fprintf(&b, `<input type="hidden" name="SAMLResponse" value="%s" />`, html.EscapeString(a.SAMLResponse))
	if a.RelayState != "" {
		fmt.Fprintf(&b, `<input type="hidden" name="RelayState" value="%s" />`, html.EscapeString(a.RelayState))
	}
	b.WriteString(`<input id="SAMLSubmitButton" type="submit" value="Continue" /></form></body></html>`)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b.Bytes())
}

var (
	formAction = regexp.MustCompile(`<form method="post" action="([^"]*)"`)
	formInput  = regexp.MustCompile(`<input type="hidden" name="([^"]*)" value="([^"]*)"`)
)

// SAMLSignIn plays the browser at the identity provider: it follows the
// start's location, an AuthnRequest in an HTTP-Redirect query, with
// client, and reads the form the identity provider answers, which a
// browser would post to the service provider.
func SAMLSignIn(ctx context.Context, client *http.Client, location string) (SAMLAnswer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return SAMLAnswer{}, fmt.Errorf("%w: %w", ErrSAMLIdP, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return SAMLAnswer{}, fmt.Errorf("%w: %w", ErrSAMLIdP, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return SAMLAnswer{}, fmt.Errorf("%w: %w", ErrSAMLIdP, err)
	}
	if resp.StatusCode != http.StatusOK {
		return SAMLAnswer{}, fmt.Errorf("%w: the SSO service answered %d: %s", ErrSAMLIdP, resp.StatusCode, body)
	}
	action := formAction.FindSubmatch(body)
	if action == nil {
		return SAMLAnswer{}, fmt.Errorf("%w: the SSO service answered no form: %s", ErrSAMLIdP, body)
	}
	out := SAMLAnswer{ACS: html.UnescapeString(string(action[1]))}
	for _, m := range formInput.FindAllSubmatch(body, -1) {
		switch v := html.UnescapeString(string(m[2])); string(m[1]) {
		case "SAMLResponse":
			out.SAMLResponse = v
		case "RelayState":
			out.RelayState = v
		}
	}
	return out, nil
}

// randomHex is n random bytes in hex.
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x", b)
}
