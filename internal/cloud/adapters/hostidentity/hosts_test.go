package hostidentity_test

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
)

const objectID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"

// azureHost serves the managed identity endpoint App Service's form
// names and points azidentity at it, with no other Azure credential in
// the environment.
func azureHost(t *testing.T) *identityfake.Fake {
	t.Helper()
	f := identityfake.New(objectID, "header", uniqueID)
	srv := f.Start()
	t.Cleanup(srv.Close)
	for _, k := range []string{"AZURE_FEDERATED_TOKEN_FILE", "AZURE_CLIENT_ID", "AZURE_AUTHORITY_HOST", "MSI_ENDPOINT", "MSI_SECRET"} {
		t.Setenv(k, "")
	}
	t.Setenv("IDENTITY_ENDPOINT", srv.URL+"/azure/msi/token")
	t.Setenv("IDENTITY_HEADER", "header")
	return f
}

// fresh is an audience no earlier test asked for: azidentity caches a
// managed identity's tokens by resource across the credentials of one
// process.
func fresh(name string) string { return "api://" + name + "-" + strings.ToLower(rand.Text()) }

func TestUnitAzure(t *testing.T) {
	f := azureHost(t)
	src := hostidentity.NewAzure(nil)
	aws := fresh("infraweave-aws")
	tok, err := src.Token(t.Context(), aws+"/")
	if err != nil {
		t.Fatal(err)
	}
	if sub, aud := claims(t, tok); sub != objectID || aud != aws {
		t.Fatalf("the token names %s for %s", sub, aud)
	}
	if _, err := src.Token(t.Context(), fresh("other")); err != nil {
		t.Fatal(err)
	}
	if calls := f.Calls(); len(calls) != 2 || calls[0].Audience != aws {
		t.Fatalf("calls = %+v", calls)
	}
	f.FailNext(identityfake.Azure, 10)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err = hostidentity.NewAzure(nil).Token(ctx, fresh("third"))
	if err == nil || !strings.HasPrefix(err.Error(), "the Azure managed identity: ") {
		t.Fatalf("a failing endpoint = %v", err)
	}
}

func TestUnitAzureWorkloadIdentity(t *testing.T) {
	azureHost(t)
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("projected"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AZURE_FEDERATED_TOKEN_FILE", file)
	t.Setenv("AZURE_TENANT_ID", "")
	// Without a tenant the workload identity credential cannot be made,
	// which the source reports as its own.
	if _, err := hostidentity.NewAzure(nil).Token(t.Context(), "api://x"); err == nil ||
		!strings.HasPrefix(err.Error(), "the Azure managed identity: ") {
		t.Fatalf("Token = %v", err)
	}
}

// awsHost serves STS with the caller AKIDSERVER, the server's role
// session in the account 444444444444, and points the SDK's chain at
// its key alone.
func awsHost(t *testing.T) (*awsfake.Fake, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	for _, k := range []string{
		"AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_REGION", "AWS_DEFAULT_REGION", "AWS_ROLE_ARN",
		"AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI",
		"AWS_ENDPOINT_URL", "AWS_ENDPOINT_URL_STS",
	} {
		t.Setenv(k, "")
	}
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIDSERVER")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test0secret0key0long0enough0for0fips0hmac")
	f := awsfake.New()
	f.AddCaller("AKIDSERVER", "444444444444", "arn:aws:iam::444444444444:user/server")
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func once(o *sts.Options) { o.RetryMaxAttempts = 1 }

func TestUnitAWS(t *testing.T) {
	f, srv := awsHost(t)
	src := hostidentity.NewAWS(srv.URL, once)
	_, err := src.Token(t.Context(), hostidentity.EntraAudience)
	var refused *hostidentity.AWSRefused
	if !errors.As(err, &refused) || refused.Code != "OutboundWebIdentityFederationDisabledException" ||
		err.Error() != "AWS STS did not issue the server's web identity token: OutboundWebIdentityFederationDisabledException" {
		t.Fatalf("disabled = %v", err)
	}
	f.EnableOutboundFederation("444444444444", srv.URL)
	tok, err := src.Token(t.Context(), hostidentity.EntraAudience)
	if err != nil {
		t.Fatal(err)
	}
	if sub, aud := claims(t, tok); sub != "arn:aws:iam::444444444444:user/server" || aud != hostidentity.EntraAudience {
		t.Fatalf("the token names %s for %s", sub, aud)
	}
	calls := f.Calls()
	if last := calls[len(calls)-1]; last.Action != "GetWebIdentityToken" || last.Duration.Seconds() != 300 ||
		last.Region != "us-east-1" || last.Issued.WebIdentityToken != tok {
		t.Fatalf("the call = %+v", last)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = hostidentity.NewAWS(srv.URL, once).Token(ctx, "a")
	if !errors.As(err, &refused) || refused.Code != "" ||
		!strings.HasPrefix(err.Error(), "AWS STS did not issue the server's web identity token: ") {
		t.Fatalf("no credentials = %v", err)
	}
	// A profile no configuration names fails the SDK's configuration load.
	t.Setenv("AWS_PROFILE", "infraweave-no-such-profile")
	if _, err := hostidentity.NewAWS(srv.URL).Token(t.Context(), "a"); err == nil ||
		!strings.HasPrefix(err.Error(), "aws: load configuration: ") {
		t.Fatalf("an unreadable configuration = %v", err)
	}
}

func TestUnitFuncAndEmpty(t *testing.T) {
	empty := hostidentity.Func(func(context.Context, string) (string, error) { return "", nil })
	if _, err := (hostidentity.Retriever{Src: empty, Audience: "a"}).GetIdentityToken(); !errors.Is(err, hostidentity.ErrEmpty) {
		t.Fatalf("GetIdentityToken = %v", err)
	}
	if _, err := hostidentity.Assertion(empty, "a")(t.Context()); !errors.Is(err, hostidentity.ErrEmpty) {
		t.Fatalf("Assertion = %v", err)
	}
	if _, err := hostidentity.Assertion(stub{}, "a")(t.Context()); !errors.Is(err, errStub) {
		t.Fatalf("Assertion = %v", err)
	}
	echo := hostidentity.Func(func(_ context.Context, aud string) (string, error) { return "for " + aud, nil })
	if tok, err := hostidentity.Assertion(echo, "b")(t.Context()); err != nil || tok != "for b" {
		t.Fatalf("Assertion = %q, %v", tok, err)
	}
}
