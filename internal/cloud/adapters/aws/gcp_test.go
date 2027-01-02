package aws_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
)

// The installation's own role, the server's service account's unique ID,
// and another service account's.
const (
	platformRole = "arn:aws:iam::333333333333:role/infraweave-server"
	serverSA     = "100000000000000000001"
	otherSA      = "100000000000000000002"
)

// trust is the documented trust policy of the server's own role for its
// service account: Google's provider, its sub, its azp as aud and its
// aud as oaud.
// ref: decision 0020 § "Hosting on Google Cloud"
func trust(sa string) []byte {
	return []byte(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
	  "Principal":{"Federated":"accounts.google.com"},"Action":"sts:AssumeRoleWithWebIdentity",
	  "Condition":{"StringEquals":{"accounts.google.com:sub":"` + sa + `","accounts.google.com:aud":"` + sa +
		`","accounts.google.com:oaud":"sts.amazonaws.com"}}}]}`)
}

// gcp serves the server's host, whose service account is sa, and an
// STS that knows Google's tokens by its issuer, with the installation's
// role trusting serverSA and the customer's role trusting the
// installation's role. The SDK's chain finds no key.
func gcp(t *testing.T, sa string) (*awsfake.Fake, *identityfake.Fake, *aws.Client) {
	t.Helper()
	environment(t, false)
	host := identityfake.New("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "header", sa)
	hostSrv := host.Start()
	t.Cleanup(hostSrv.Close)
	u, err := url.Parse(hostSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GCE_METADATA_HOST", u.Host)
	f := awsfake.New()
	f.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	f.SetGCPIssuer(host.Issuer(identityfake.GCP))
	if err := f.TrustWebIdentity(platformRole, trust(serverSA)); err != nil {
		t.Fatal(err)
	}
	f.AddRole(awsfake.Role{ARN: roleARN, Trusted: []string{platformRole}, ExternalID: "acme@*"})
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, host, aws.New(aws.Settings{STSEndpoint: srv.URL, Identity: aws.IdentityGCP, RoleARN: platformRole}, once)
}

func TestUnitGCPIdentity(t *testing.T) {
	f, host, c := gcp(t, serverSA)
	account, err := c.CallerAccount(t.Context())
	if err != nil || account != "333333333333" {
		t.Fatalf("CallerAccount = %q, %v", account, err)
	}
	creds, err := c.AssumeRole(t.Context(), input())
	if err != nil || !strings.HasPrefix(creds.AccessKeyID, "ASIA") {
		t.Fatalf("AssumeRole = %+v, %v", creds, err)
	}
	calls := f.Calls()
	if len(calls) != 3 || calls[0].Action != "AssumeRoleWithWebIdentity" || calls[0].AccessKeyID != "" ||
		calls[0].SessionName != "infraweave-server" || !calls[0].Verified || calls[0].Claims.String("sub") != serverSA {
		t.Fatalf("calls = %+v", calls)
	}
	session := calls[0].Issued.AccessKeyID
	if calls[1].Action != "GetCallerIdentity" || calls[1].AccessKeyID != session ||
		calls[2].Action != "AssumeRole" || calls[2].AccessKeyID != session {
		t.Fatalf("the session signed %+v", calls[1:])
	}
	// The session is cached: the metadata server answered one token, for
	// STS's audience.
	if ids := host.Calls(); len(ids) != 1 || ids[0].Audience != "sts.amazonaws.com" {
		t.Fatalf("metadata calls = %+v", ids)
	}
	// Assuming a customer's role from the session chains it, so for an
	// hour at most.
	in := input()
	in.Duration = 2 * time.Hour
	if _, err := c.AssumeRole(t.Context(), in); aws.Code(err) != "ValidationError" {
		t.Fatalf("a chained two hours = %v", err)
	}
}

func TestUnitGCPIdentityRefused(t *testing.T) {
	f, host, c := gcp(t, otherSA)
	_, err := c.CallerAccount(t.Context())
	var refused *aws.IdentityRefused
	if !errors.As(err, &refused) || refused.Code != "AccessDenied" || refused.Role != platformRole {
		t.Fatalf("another service account = %v", err)
	}
	if tok := host.Calls()[0].Token; tok == "" || strings.Contains(err.Error(), tok) {
		t.Fatal("the error holds the token, or none was issued")
	}
	if !strings.Contains(err.Error(), "could not assume "+platformRole+": AccessDenied") || errors.Is(err, aws.ErrNoCredentials) {
		t.Fatalf("error = %v", err)
	}
	for _, c := range f.Calls() {
		if c.Action != "AssumeRoleWithWebIdentity" {
			t.Fatalf("the refused identity reached %s", c.Action)
		}
	}
	// No token at all is a refusal without STS's code.
	host.FailNext(identityfake.GCP, 1<<20)
	_, err = aws.New(aws.Settings{STSEndpoint: "http://127.0.0.1:1", Identity: aws.IdentityGCP, RoleARN: platformRole}, once).
		AssumeRole(t.Context(), input())
	if !errors.As(err, &refused) || refused.Code != "" || !strings.Contains(err.Error(), "metadata server") {
		t.Fatalf("no token = %v", err)
	}
}

func TestUnitSettingsValidate(t *testing.T) {
	for _, c := range []struct {
		s  aws.Settings
		ok bool
	}{
		{aws.Settings{}, true},
		{aws.Settings{Identity: aws.IdentityDefault, STSEndpoint: "https://sts.example.com"}, true},
		{aws.Settings{Identity: aws.IdentityGCP, RoleARN: platformRole}, true},
		{aws.Settings{Identity: aws.IdentityGCP, RoleARN: "arn:aws-us-gov:iam::333333333333:role/path/x"}, true},
		{aws.Settings{Identity: aws.IdentityGCP}, false},
		{aws.Settings{Identity: aws.IdentityGCP, RoleARN: "arn:aws:iam::333333333333:user/x"}, false},
		{aws.Settings{RoleARN: platformRole}, false},
		{aws.Settings{Identity: "GCP"}, false},
		{aws.Settings{STSEndpoint: "ftp://sts"}, false},
	} {
		if err := c.s.Validate(); (err == nil) != c.ok || err != nil && !errors.Is(err, aws.ErrSettings) {
			t.Errorf("%+v: %v", c.s, err)
		}
	}
}
