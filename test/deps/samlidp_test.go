package deps

import (
	"crypto/fips140"
	"crypto/sha1" //nolint:gosec // the reference sha1Sum is checked against, outside the FIPS mode
	"crypto/x509"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"github.com/beevik/etree"
	"github.com/crewjam/saml"
	dsig "github.com/russellhaering/goxmldsig"
)

func TestUnitSHA1Sum(t *testing.T) {
	if fips140.Enforced() {
		t.Skip("crypto/sha1 is refused in the certified FIPS mode")
	}
	for _, s := range []string{"", "abc", strings.Repeat("x", 55), strings.Repeat("y", 64), strings.Repeat("z", 1000)} {
		if got, want := sha1Sum([]byte(s)), sha1.Sum([]byte(s)); got != want {
			t.Fatalf("sha1Sum(%d bytes) = %x, want %x", len(s), got, want)
		}
	}
}

// samlWorld is an identity provider that trusts a service provider whose
// metadata the test writes, with an ACS at acs.
func samlWorld(t *testing.T) *SAMLIdP {
	t.Helper()
	idp, err := StartSAMLIdP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(idp.Close)
	return idp
}

func TestUnitSAMLIdPMetadata(t *testing.T) {
	idp := samlWorld(t)
	resp, err := get(t, idp, idp.MetadataURL())
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || idp.MetadataFetches() != 1 {
		t.Fatalf("metadata answered %d after %d fetches", resp.StatusCode, idp.MetadataFetches())
	}
	idp.ServeAggregate(true)
	resp, err = get(t, idp, idp.MetadataURL())
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	resp, err = get(t, idp, idp.URL()+"/other/metadata")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the other's metadata answered %d", resp.StatusCode)
	}
	if !strings.HasPrefix(string(idp.CertPEM()), "-----BEGIN CERTIFICATE-----") || idp.EntityID() != idp.MetadataURL() {
		t.Fatal("certificate or entity ID")
	}
	if err := idp.TrustServiceProvider([]byte("<nope")); err == nil {
		t.Fatal("unparseable service provider metadata accepted")
	}
}

func TestUnitSAMLIdPRefusesWithoutAnIdentity(t *testing.T) {
	idp := samlWorld(t)
	if _, err := SAMLSignIn(t.Context(), idp.Client(), idp.URL()+"/sso?SAMLRequest=x"); err == nil {
		t.Fatal("a broken request was answered")
	}
	if _, err := idp.Unsolicited(t.Context(), "https://unknown.example/metadata", SAMLIdentity{}); err == nil {
		t.Fatal("an unknown service provider was answered")
	}
	if _, err := SAMLSignIn(t.Context(), idp.Client(), "https://127.0.0.1:1/"); err == nil {
		t.Fatal("an unreachable identity provider answered")
	}
	if _, err := SAMLSignIn(t.Context(), idp.Client(), idp.URL()+"/metadata"); err == nil {
		t.Fatal("a page without a form was read as an answer")
	}
}

func TestUnitResignSHA1(t *testing.T) {
	idp := samlWorld(t)
	md, err := idp.cfg.MetadataXML()
	if err != nil {
		t.Fatal(err)
	}
	sp := `<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="https://sp.example/metadata">` +
		`<SPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">` +
		`<AssertionConsumerService Binding="` + saml.HTTPPostBinding + `" Location="https://sp.example/acs" index="1"/>` +
		`</SPSSODescriptor></EntityDescriptor>`
	if err := idp.TrustServiceProvider([]byte(sp)); err != nil {
		t.Fatal(err)
	}
	u, err := idp.Unsolicited(t.Context(), "https://sp.example/metadata", SAMLIdentity{
		NameID: "u", Format: saml.PersistentNameIDFormat, Attributes: map[string][]string{"Teams": {"a"}},
		Faults: []SAMLFault{FaultSAMLSHA1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if u.ACS != "https://sp.example/acs" {
		t.Fatalf("ACS = %q", u.ACS)
	}
	raw, err := base64.StdEncoding.DecodeString(u.SAMLResponse)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), dsig.RSASHA1SignatureMethod) || strings.Contains(string(raw), dsig.RSASHA256SignatureMethod) {
		t.Fatalf("not re-signed: %s", raw)
	}
	if fips140.Enforced() {
		return
	}
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(md); err != nil {
		t.Fatal(err)
	}
	certText := doc.FindElement("//X509Certificate").Text()
	der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(certText), ""))
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	resp := etree.NewDocument()
	if err := resp.ReadFromBytes(raw); err != nil {
		t.Fatal(err)
	}
	v := dsig.NewDefaultValidationContext(&dsig.MemoryX509CertificateStore{Roots: []*x509.Certificate{cert}})
	if _, err := v.Validate(resp.Root()); err != nil {
		t.Fatalf("the Response: %v", err)
	}
	if _, err := v.Validate(resp.FindElement("//Assertion")); err != nil {
		t.Fatalf("the assertion: %v", err)
	}
	if _, err := ResignSHA1([]byte("<nope"), idp.key); err == nil {
		t.Fatal("unparseable XML re-signed")
	}
}

// get reads url from idp's TLS server under the test's context.
func get(t *testing.T, idp *SAMLIdP, url string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return idp.Client().Do(req) //nolint:wrapcheck // the test reports the client's error as is
}
