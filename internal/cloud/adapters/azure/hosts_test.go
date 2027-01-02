package azure

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/federationtest"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
)

// The server's own AWS role, another role, and the account they are in.
const (
	serverRole = "arn:aws:iam::444444444444:role/infraweave-server"
	otherRole  = "arn:aws:iam::444444444444:role/other"
)

// federated is start's Entra and Graph with the operator's application
// trusting cred in place of a secret, and no Azure credential in the
// environment; identity is how the server signs in.
func federated(t *testing.T, identity string, cred entrafake.FederatedCredential) *fixture {
	t.Helper()
	for _, k := range []string{"AZURE_TOKEN_CREDENTIALS", "AZURE_TENANT_ID", "AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET"} {
		t.Setenv(k, "")
	}
	fake := entrafake.New()
	fake.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	fake.AddFederatedCredentials(tenant, client, cred)
	srv := fake.Start()
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, srv.CA, 0o600); err != nil {
		t.Fatal(err)
	}
	return &fixture{fake: fake, srv: srv, set: Settings{
		TenantID: tenant, ClientID: client, AuthorityHost: srv.URL + "/", GraphEndpoint: srv.URL, CAFile: ca,
		Identity: identity,
	}}
}

// awsHost serves STS with outbound identity federation on for the
// server's account, and answers the source of a session of serverRole
// and the account's issuer.
func awsHost(t *testing.T) (*awsfake.Fake, hostidentity.Source, string) {
	t.Helper()
	f := awsfake.New()
	f.AddCaller("AKIDSERVER", "444444444444", "arn:aws:iam::444444444444:user/bootstrap")
	f.AddRole(awsfake.Role{ARN: serverRole, Trusted: []string{"444444444444"}})
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	issuer := f.EnableOutboundFederation("444444444444", srv.URL)
	boot := sts.New(sts.Options{
		Region: "us-east-1", BaseEndpoint: awssdk.String(srv.URL), RetryMaxAttempts: 1,
		Credentials: credentials.NewStaticCredentialsProvider("AKIDSERVER", "test0secret0key0long0enough0for0fips0hmac", ""),
	})
	session, err := boot.AssumeRole(t.Context(), &sts.AssumeRoleInput{
		RoleArn: awssdk.String(serverRole), RoleSessionName: awssdk.String("infraweave-server"),
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, k := range []string{"AWS_PROFILE", "AWS_REGION", "AWS_ROLE_ARN", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_ENDPOINT_URL_STS"} {
		t.Setenv(k, "")
	}
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_ACCESS_KEY_ID", awssdk.ToString(session.Credentials.AccessKeyId))
	t.Setenv("AWS_SECRET_ACCESS_KEY", awssdk.ToString(session.Credentials.SecretAccessKey))
	t.Setenv("AWS_SESSION_TOKEN", awssdk.ToString(session.Credentials.SessionToken))
	return f, hostidentity.NewAWS(srv.URL, func(o *sts.Options) { o.RetryMaxAttempts = 1 }), issuer
}

// signIns are the recorded token requests.
func (f *fixture) signIns() []entrafake.Call {
	var out []entrafake.Call
	for _, c := range f.fake.Calls() {
		if strings.HasSuffix(c.Path, "/token") {
			out = append(out, c)
		}
	}
	return out
}

func TestUnitAWSIdentity(t *testing.T) {
	aws, src, issuer := awsHost(t)
	f := federated(t, IdentityAWS, entrafake.FederatedCredential{
		Name: "server", Issuer: issuer, Subject: serverRole, Audiences: []string{hostidentity.EntraAudience},
	})
	c := New(f.set, Options{Backoff: time.Millisecond, Deadline: 5 * time.Second, AWS: src})
	if _, err := c.CreateApplication(t.Context(), "infraweave-acme-01"); err != nil {
		t.Fatal(err)
	}
	signIn := f.signIns()
	if len(signIn) != 1 || signIn[0].Grant != entrafake.GrantAssertion || !signIn[0].Verified ||
		signIn[0].Credential != "server" || signIn[0].Claims.String("sub") != serverRole {
		t.Fatalf("sign-ins %+v", signIn)
	}
	calls := aws.Calls()
	if last := calls[len(calls)-1]; last.Action != "GetWebIdentityToken" || len(last.Audiences) != 1 ||
		last.Audiences[0] != hostidentity.EntraAudience {
		t.Fatalf("STS calls %+v", calls)
	}
}

func TestUnitAWSIdentityRefused(t *testing.T) {
	for name, c := range map[string]struct {
		cred entrafake.FederatedCredential
		code string
	}{
		"another role":     {entrafake.FederatedCredential{Subject: otherRole, Audiences: []string{hostidentity.EntraAudience}}, "AADSTS700213"},
		"another audience": {entrafake.FederatedCredential{Subject: serverRole, Audiences: []string{"api://infraweave"}}, "AADSTS700212"},
	} {
		t.Run(name, func(t *testing.T) {
			aws, src, issuer := awsHost(t)
			c.cred.Name, c.cred.Issuer = "server", issuer
			f := federated(t, IdentityAWS, c.cred)
			_, err := Applications{C: New(f.set, Options{Backoff: time.Millisecond, AWS: src})}.Create(t.Context(), "infraweave-acme-01")
			var g *integration.GraphFailure
			if !errors.As(err, &g) || !g.SignIn || g.Code != c.code {
				t.Fatalf("Create = %#v", err)
			}
			for _, call := range aws.Calls() {
				if tok := call.Issued.WebIdentityToken; tok != "" && strings.Contains(err.Error(), tok) {
					t.Fatal("the error holds the token")
				}
			}
			if len(f.fake.Applications()) != 0 || len(f.graphCalls()) != 0 {
				t.Fatal("a refused sign-in reached Graph")
			}
		})
	}
}

func TestUnitAWSIdentityDisabled(t *testing.T) {
	f := federated(t, IdentityAWS, entrafake.FederatedCredential{
		Name: "server", Issuer: "https://example.com", Subject: serverRole, Audiences: []string{hostidentity.EntraAudience},
	})
	disabled := hostidentity.Func(func(context.Context, string) (string, error) {
		return "", &hostidentity.AWSRefused{Code: "OutboundWebIdentityFederationDisabledException"}
	})
	_, err := New(f.set, Options{Backoff: time.Millisecond, AWS: disabled}).CreateApplication(t.Context(), "infraweave-acme-01")
	if err == nil || !strings.Contains(err.Error(), "OutboundWebIdentityFederationDisabledException") || len(f.signIns()) != 0 {
		t.Fatalf("CreateApplication = %v", err)
	}
	// With no source given, the SDK's own STS is reached.
	if c := New(f.set, Options{}); c.host == nil {
		t.Fatal("no AWS source")
	}
}

func TestUnitPlatformIdentity(t *testing.T) {
	issuer := federationtest.NewIssuer()
	t.Cleanup(issuer.Close)
	f := federated(t, IdentityPlatform, entrafake.FederatedCredential{
		Name: "server", Issuer: issuer.URL, Subject: "infraweave.server", Audiences: []string{hostidentity.EntraAudience},
	})
	var asked []string
	platform := hostidentity.Func(func(_ context.Context, aud string) (string, error) {
		asked = append(asked, aud)
		return issuer.Sign(issuer.Token(map[string]any{"sub": "infraweave.server", "aud": aud})), nil
	})
	if _, err := New(f.set, Options{Backoff: time.Millisecond, Platform: platform}).CreateApplication(t.Context(), "infraweave-acme-01"); err != nil {
		t.Fatal(err)
	}
	signIn := f.signIns()
	if len(signIn) != 1 || !signIn[0].Verified || signIn[0].Credential != "server" ||
		len(asked) != 1 || asked[0] != hostidentity.EntraAudience {
		t.Fatalf("sign-ins %+v, asked %v", signIn, asked)
	}
	_, err := New(f.set, Options{Backoff: time.Millisecond}).CreateApplication(t.Context(), "infraweave-acme-02")
	if err == nil || !strings.Contains(err.Error(), ErrNoPlatform.Error()) {
		t.Fatalf("no platform assertion = %v", err)
	}
}

func TestUnitSettingsHostIdentities(t *testing.T) {
	t.Setenv("AZURE_CLIENT_ID", "")
	for _, id := range []string{IdentityAWS, IdentityPlatform} {
		if err := (Settings{TenantID: tenant, ClientID: client, Identity: id}).Validate(func(string) string { return "" }); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
}
