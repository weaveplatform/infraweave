package saml_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	crewsaml "github.com/crewjam/saml"

	"github.com/weaveplatform/infraweave/internal/access/internal/adapters/saml"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/deps"
)

// memReplay is the replay record in memory.
type memReplay struct {
	mu   sync.Mutex
	seen map[string]bool
	err  error
}

func (m *memReplay) AcceptSAMLAssertion(_ context.Context, org kernel.OrganizationID, hash []byte, _ time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return false, m.err
	}
	k := org.String() + string(hash)
	if m.seen[k] {
		return false, nil
	}
	m.seen[k] = true
	return true, nil
}

type world struct {
	idp    *deps.SAMLIdP
	party  *saml.Party
	replay *memReplay
	sp     sso.ServiceProvider
}

func newWorld(t *testing.T, format sso.NameIDFormat, dynamic bool) *world {
	t.Helper()
	idp, err := deps.StartSAMLIdP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(idp.Close)
	key, err := sso.NewSigningKey()
	if err != nil {
		t.Fatal(err)
	}
	s := sso.Settings{NameIDFormat: format}
	if dynamic {
		s.IDPMetadataURL = idp.MetadataURL()
	} else if s.IDPMetadata, err = idp.MetadataXML(); err != nil {
		t.Fatal(err)
	}
	w := &world{idp: idp, replay: &memReplay{seen: map[string]bool{}}}
	w.party = saml.New(saml.Options{Client: idp.Client(), Replay: w.replay})
	w.sp = sso.ServiceProvider{
		EntityID: "https://infraweave.test/auth/saml/acme/metadata",
		ACSURL:   "https://infraweave.test/auth/saml/acme/acs",
		Key:      key,
		Provider: sso.Provider{
			OrganizationID: kernel.NewOrganizationID(), ID: kernel.NewULID(), Kind: sso.SAML,
			Settings: s, CreatedAt: time.Now(),
		},
	}
	md, err := w.party.Metadata(t.Context(), w.sp)
	if err != nil {
		t.Fatal(err)
	}
	if err := idp.TrustServiceProvider(md); err != nil {
		t.Fatal(err)
	}
	return w
}

// signIn starts a sign-in, has the identity provider answer it for id, and
// returns the Response and the request's ID.
func (w *world) signIn(t *testing.T, id deps.SAMLIdentity) (string, string) {
	t.Helper()
	loc, reqID, err := w.party.AuthnRequest(t.Context(), w.sp, "relay")
	if err != nil {
		t.Fatal(err)
	}
	w.idp.SignInNext(id)
	a, err := deps.SAMLSignIn(t.Context(), w.idp.Client(), loc)
	if err != nil {
		t.Fatal(err)
	}
	if a.ACS != w.sp.ACSURL || a.RelayState != "relay" {
		t.Fatalf("answer = %+v", a)
	}
	return a.SAMLResponse, reqID
}

func persistent(faults ...deps.SAMLFault) deps.SAMLIdentity {
	return deps.SAMLIdentity{
		NameID: "u-1", Format: crewsaml.PersistentNameIDFormat,
		Attributes: map[string][]string{"Teams": {"ops", "dev"}, "email": {"u@example.com"}},
		Faults:     faults,
	}
}

func TestUnitSignIn(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		w := newWorld(t, sso.NameIDPersistent, dynamic)
		resp, id := w.signIn(t, persistent())
		r := w.idp.Requests()
		if len(r) != 1 || !r[0].Signed || r[0].SigAlg != "http://www.w3.org/2001/04/xmldsig-more#rsa-sha256" ||
			r[0].NameIDFormat != crewsaml.PersistentNameIDFormat || r[0].ID != id {
			t.Fatalf("requests = %+v", r)
		}
		issuer, inResponseTo, err := w.party.Peek(resp)
		if err != nil || issuer != w.idp.EntityID() || inResponseTo != id {
			t.Fatalf("Peek = %q %q %v", issuer, inResponseTo, err)
		}
		a, err := w.party.Assertion(t.Context(), w.sp, resp, id)
		if err != nil {
			t.Fatal(err)
		}
		if a.NameID != "u-1" || a.NameIDFormat != string(crewsaml.PersistentNameIDFormat) || a.Issuer != w.idp.EntityID() ||
			a.SessionIndex == "" || strings.Join(a.Attributes["Teams"], ",") != "ops,dev" {
			t.Fatalf("assertion = %+v", a)
		}
		if _, err := w.party.Assertion(t.Context(), w.sp, resp, id); !errors.Is(err, sso.ErrToken) {
			t.Fatalf("the same Response again: %v", err)
		}
	}
}

func TestUnitRefusals(t *testing.T) {
	w := newWorld(t, sso.NameIDPersistent, false)
	resp, id := w.signIn(t, persistent())
	if _, err := w.party.Assertion(t.Context(), w.sp, resp, "id-other"); !errors.Is(err, sso.ErrToken) {
		t.Fatalf("another request's ID: %v", err)
	}
	// The accepted assertion is the one FaultSAMLReplay reuses next.
	if _, err := w.party.Assertion(t.Context(), w.sp, resp, id); err != nil {
		t.Fatal(err)
	}
	for _, f := range []deps.SAMLFault{
		deps.FaultSAMLReplay, deps.FaultSAMLSHA1, deps.FaultSAMLWrongInResponseTo, deps.FaultSAMLWrongIssuer, deps.FaultSAMLExpired,
	} {
		t.Run(string(f), func(t *testing.T) {
			resp, id := w.signIn(t, persistent(f))
			if _, err := w.party.Assertion(t.Context(), w.sp, resp, id); !errors.Is(err, sso.ErrToken) {
				t.Fatalf("%s: %v", f, err)
			}
		})
	}
	u, err := w.idp.Unsolicited(t.Context(), w.sp.EntityID, persistent())
	if err != nil {
		t.Fatal(err)
	}
	issuer, inResponseTo, err := w.party.Peek(u.SAMLResponse)
	if err != nil || issuer != w.idp.EntityID() || inResponseTo != "" {
		t.Fatalf("Peek of the unsolicited = %q %q %v", issuer, inResponseTo, err)
	}
	if _, err := w.party.Assertion(t.Context(), w.sp, u.SAMLResponse, ""); !errors.Is(err, sso.ErrToken) {
		t.Fatalf("unsolicited: %v", err)
	}
	w.replay.err = errors.New("down")
	resp, id = w.signIn(t, persistent())
	if _, err := w.party.Assertion(t.Context(), w.sp, resp, id); err == nil {
		t.Fatal("a replay record that fails accepts")
	}
}

func TestUnitIdentityProvider(t *testing.T) {
	w := newWorld(t, sso.NameIDPersistent, true)
	got, err := w.party.IdentityProvider(t.Context(), w.sp.Provider.Settings, w.sp.Provider.ID)
	if err != nil || got != w.idp.EntityID() {
		t.Fatalf("IdentityProvider = %q %v", got, err)
	}
	agg, err := w.idp.AggregateXML()
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]sso.Settings{
		"aggregate":   {IDPMetadata: agg},
		"unparseable": {IDPMetadata: "<nope"},
		"sha1-only":   {IDPMetadata: sha1Only},
	} {
		if _, err := w.party.IdentityProvider(t.Context(), s, kernel.NewULID()); !errors.Is(err, sso.ErrMetadata) {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err = w.party.IdentityProvider(t.Context(), sso.Settings{IDPMetadataURL: "https://127.0.0.1:1/metadata"}, kernel.NewULID())
	if !errors.Is(err, sso.ErrProvider) {
		t.Errorf("unreachable: %v", err)
	}
	_, err = w.party.IdentityProvider(t.Context(), sso.Settings{IDPMetadataURL: w.idp.URL() + "/missing"}, kernel.NewULID())
	if !errors.Is(err, sso.ErrProvider) {
		t.Errorf("not found: %v", err)
	}
	_, err = w.party.IdentityProvider(t.Context(), sso.Settings{IDPMetadataURL: "https://in valid/"}, kernel.NewULID())
	if !errors.Is(err, sso.ErrProvider) {
		t.Errorf("an invalid URL: %v", err)
	}
}

func TestUnitRefreshKeepsLastGoodAndRefusesAggregate(t *testing.T) {
	idp, err := deps.StartSAMLIdP()
	if err != nil {
		t.Fatal(err)
	}
	defer idp.Close()
	refused := make(chan error, 1)
	p := saml.New(saml.Options{Client: idp.Client(), Refresh: 50 * time.Millisecond, OnFetchError: func(err error) {
		select {
		case refused <- err:
		default:
		}
	}})
	s := sso.Settings{IDPMetadataURL: idp.MetadataURL()}
	id := kernel.NewULID()
	if _, err := p.IdentityProvider(t.Context(), s, id); err != nil {
		t.Fatal(err)
	}
	idp.ServeAggregate(true)
	// A read past the refresh interval starts the refresh, so the test
	// keeps reading until the refresh is refused.
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(5 * time.Second)
	for {
		got, err := p.IdentityProvider(t.Context(), s, id)
		if err != nil || got != idp.EntityID() {
			t.Fatalf("the last good metadata does not answer: %q %v", got, err)
		}
		select {
		case <-refused:
			return
		case <-deadline:
			t.Fatal("the aggregate refresh was never refused")
		case <-tick.C:
		}
	}
}

func TestUnitPeekRefuses(t *testing.T) {
	p := saml.New(saml.Options{Client: http.DefaultClient})
	for name, resp := range map[string]string{
		"not base64":  "!!",
		"not XML":     base64.StdEncoding.EncodeToString([]byte("nope")),
		"no Response": base64.StdEncoding.EncodeToString([]byte(`<x xmlns="urn:oasis:names:tc:SAML:2.0:protocol"/>`)),
		"no issuer":   base64.StdEncoding.EncodeToString([]byte(`<Response xmlns="urn:oasis:names:tc:SAML:2.0:protocol" InResponseTo="a"/>`)),
	} {
		if _, _, err := p.Peek(resp); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestUnitBadKey(t *testing.T) {
	w := newWorld(t, sso.NameIDPersistent, false)
	for name, key := range map[string][]byte{"garbage": []byte("x"), "ecdsa": ecKey(t)} {
		sp := w.sp
		sp.Key = key
		if _, err := w.party.Metadata(t.Context(), sp); err == nil {
			t.Errorf("%s: Metadata accepted", name)
		}
		if _, _, err := w.party.AuthnRequest(t.Context(), sp, "r"); err == nil {
			t.Errorf("%s: AuthnRequest accepted", name)
		}
		if _, err := w.party.Assertion(t.Context(), sp, "x", "y"); err == nil {
			t.Errorf("%s: Assertion accepted", name)
		}
	}
}

func TestUnitMetadataHasNoEncryptionKey(t *testing.T) {
	w := newWorld(t, sso.NameIDTransient, false)
	md, err := w.party.Metadata(t.Context(), w.sp)
	if err != nil {
		t.Fatal(err)
	}
	s := string(md)
	if strings.Contains(s, `use="encryption"`) || !strings.Contains(s, `use="signing"`) ||
		!strings.Contains(s, crewsaml.HTTPPostBinding) || strings.Contains(s, "HTTP-Artifact") ||
		!strings.Contains(s, `entityID="`+w.sp.EntityID+`"`) {
		t.Fatalf("metadata = %s", s)
	}
	again, err := w.party.Metadata(t.Context(), w.sp)
	if err != nil || certificate(string(again)) != certificate(s) || certificate(s) == "" {
		t.Fatal("the metadata, and the certificate in it, change between calls")
	}
}

// certificate is the first X509Certificate's text in metadata.
func certificate(metadata string) string {
	_, after, _ := strings.Cut(metadata, "X509Certificate>")
	cert, _, _ := strings.Cut(after, "<")
	return cert
}

// ecKey is a PKCS #8 ECDSA key, which signs no SAML message here.
func ecKey(t *testing.T) []byte {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

// sha1Only is identity provider metadata that offers SHA-1 alone.
const sha1Only = `<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="https://idp.example.com/metadata">
<Extensions><alg:SigningMethod xmlns:alg="urn:oasis:names:tc:SAML:metadata:algsupport" Algorithm="http://www.w3.org/2000/09/xmldsig#rsa-sha1"/></Extensions>
<IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">
<SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="https://idp.example.com/sso"/>
</IDPSSODescriptor></EntityDescriptor>`
