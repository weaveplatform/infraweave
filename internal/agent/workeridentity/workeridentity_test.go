package workeridentity

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
)

const (
	objectID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	header   = "identity-header"
	uniqueID = "123456789012345678901"
	audience = "api://AzureADTokenExchange"
)

// The host is one for the package's tests: MSAL caches a managed
// identity's tokens across credentials for the process, so a later test
// may be answered a token an earlier one was issued, which must still
// name this host's issuer.
var (
	hostOnce sync.Once
	host     *identityfake.Fake
	hostURL  string
)

// platform points azidentity's managed identity credential and the
// metadata client at the host's identity endpoints, with the variables
// that would select another credential blanked.
func platform(t *testing.T) *identityfake.Fake {
	t.Helper()
	hostOnce.Do(func() {
		host = identityfake.New(objectID, header, uniqueID)
		hostURL = host.Start().URL
	})
	host.Reset()
	u, err := url.Parse(hostURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("IDENTITY_ENDPOINT", hostURL+"/azure/msi/token")
	t.Setenv("IDENTITY_HEADER", header)
	t.Setenv("GCE_METADATA_HOST", u.Host)
	for _, k := range []string{
		federatedTokenFile, clientID, "AZURE_AUTHORITY_HOST", "IDENTITY_SERVER_THUMBPRINT",
		"MSI_ENDPOINT", "MSI_SECRET", "IMDS_ENDPOINT",
	} {
		t.Setenv(k, "")
	}
	return host
}

// claims are the iss, sub and aud of a compact JWT, read without
// verifying it; the fake's own tests verify its signatures.
func claims(t *testing.T, tok string) (iss, sub, aud string) {
	t.Helper()
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("%d parts", len(parts))
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct {
		Iss string `json:"iss"`
		Sub string `json:"sub"`
		Aud string `json:"aud"`
	}
	if err != nil || json.Unmarshal(payload, &c) != nil {
		t.Fatalf("the token's payload: %v", err)
	}
	return c.Iss, c.Sub, c.Aud
}

// of checks that tok is a token of platform's identity for audience.
func of(t *testing.T, f *identityfake.Fake, platform, tok string) {
	t.Helper()
	iss, sub, aud := claims(t, tok)
	if iss != f.Issuer(platform) || sub != f.Subject(platform) || aud != audience {
		t.Fatalf("the token names %s %s %s", iss, sub, aud)
	}
}

func TestUnitAzureManagedIdentity(t *testing.T) {
	f := platform(t)
	s := New(nil)
	tok, err := s.Token(t.Context(), AzureManaged, audience)
	if err != nil {
		t.Fatalf("Token = %v", err)
	}
	of(t, f, identityfake.Azure, tok)
	// The credential is kept, and so is azidentity's cache of its token.
	if again, err := s.Token(t.Context(), AzureManaged, audience); err != nil || again != tok {
		t.Fatalf("again = %v", err)
	}
	if calls := f.Calls(); len(calls) > 1 {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestUnitAzureUserAssigned(t *testing.T) {
	f := platform(t)
	t.Setenv(clientID, "cccccccc-0000-0000-0000-000000000001")
	tok, err := NewAzure(&http.Client{Timeout: 10 * time.Second}).Token(t.Context(), audience)
	if err != nil {
		t.Fatalf("Token = %v", err)
	}
	of(t, f, identityfake.Azure, tok)
}

func TestUnitAzureRefused(t *testing.T) {
	platform(t)
	t.Setenv("IDENTITY_HEADER", "not-the-header")
	// MSAL caches managed identity tokens across credentials, so the
	// refusal asks for an audience no other test has.
	_, err := New(nil).Token(t.Context(), AzureManaged, "api://refused")
	if err == nil || !strings.HasPrefix(err.Error(), "the Azure managed identity: ") {
		t.Fatalf("Token = %v", err)
	}
}

func TestUnitAzureWorkloadIdentity(t *testing.T) {
	platform(t)
	const tenant, client = "11111111-2222-3333-4444-555555555555", "dddddddd-0000-0000-0000-000000000001"
	entra := entrafake.New()
	entra.AddAssertion(tenant, client, "projected-service-account-token")
	srv := entra.Start()
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("projected-service-account-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(federatedTokenFile, file)
	t.Setenv("AZURE_TENANT_ID", tenant)
	t.Setenv(clientID, client)
	t.Setenv("AZURE_AUTHORITY_HOST", srv.URL)
	trusting := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: srv.Pool(), MinVersion: tls.VersionTLS12},
	}}
	tok, err := NewAzure(trusting).Token(t.Context(), audience)
	if err != nil || tok == "" {
		t.Fatalf("Token = %q, %v", tok, err)
	}
	calls := entra.Calls()
	if n := len(calls) - 1; n < 0 || calls[n].Client != client || calls[n].Grant != entrafake.GrantAssertion ||
		calls[n].Status != http.StatusOK {
		t.Fatalf("calls = %+v", calls)
	}
	// A credential the environment cannot make is not kept.
	t.Setenv("AZURE_TENANT_ID", "")
	if _, err := NewAzure(trusting).Token(t.Context(), audience); err == nil {
		t.Fatal("a workload identity without a tenant made a token")
	}
}

func TestUnitGCPServiceAccount(t *testing.T) {
	f := platform(t)
	tok, err := New(nil).Token(t.Context(), GCPServiceAccount, audience)
	if err != nil {
		t.Fatalf("Token = %v", err)
	}
	of(t, f, identityfake.GCP, tok)
	calls := f.Calls()
	if len(calls) != 1 || calls[0].Platform != identityfake.GCP || calls[0].Audience != audience {
		t.Fatalf("calls = %+v", calls)
	}
	f.FailNext(identityfake.GCP, 1<<20)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if _, err := NewGCP(&http.Client{}).Token(ctx, audience); err == nil ||
		!strings.HasPrefix(err.Error(), "the Google Cloud metadata server: ") {
		t.Fatalf("a failing metadata server: %v", err)
	}
}

type stub struct {
	tok string
	err error
}

func (s stub) Token(context.Context, string) (string, error) { return s.tok, s.err }

func TestUnitSources(t *testing.T) {
	boom := errors.New("boom")
	s := Sources{AzureManaged: stub{tok: ""}, GCPServiceAccount: stub{err: boom}}
	for _, c := range []struct {
		p    Provider
		want error
	}{
		{AzureManaged, ErrEmpty},
		{GCPServiceAccount, boom},
		{"AWS_ROLE", ErrProvider},
	} {
		if _, err := s.Token(t.Context(), c.p, audience); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.p, err, c.want)
		}
	}
}
