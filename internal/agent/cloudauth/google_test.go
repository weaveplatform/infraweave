package cloudauth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/agent/workeridentity"
	"github.com/weaveplatform/infraweave/internal/cloud/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/identityfake"
)

// The launcher's own role on Google Cloud, which trusts the workers'
// service account, and that account's unique ID.
const (
	googleRoleARN = "arn:aws:iam::333333333333:role/gcp-workers"
	workersSA     = "200000000000000000001"
)

// googleFixture is a fake STS that takes the host's Google tokens, whose
// launcher role trusts workersSA for sts.amazonaws.com and whose
// customer's role trusts the launcher role with the external ID "ours",
// and the launcher's host, whose service account is sa.
func googleFixture(t *testing.T, sa string) (*fixture, *identityfake.Fake) {
	t.Helper()
	host := identityfake.New("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "header", sa)
	hostSrv := host.Start()
	t.Cleanup(hostSrv.Close)
	u, err := url.Parse(hostSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GCE_METADATA_HOST", u.Host)
	f := newFixture(t)
	f.fake.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	f.fake.SetGoogleIssuer(host.Issuer(identityfake.Google))
	if err := f.fake.TrustWebIdentity(googleRoleARN, []byte(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
	  "Principal":{"Federated":"accounts.google.com"},"Action":"sts:AssumeRoleWithWebIdentity",
	  "Condition":{"StringEquals":{"accounts.google.com:sub":"`+workersSA+`","accounts.google.com:aud":"`+workersSA+
		`","accounts.google.com:oaud":"sts.amazonaws.com"}}}]}`)); err != nil {
		t.Fatal(err)
	}
	f.fake.AddRole(awsfake.Role{ARN: roleARN, Trusted: []string{googleRoleARN}, ExternalID: "ours", MaxDuration: 12 * time.Hour})
	return f, host
}

// googleAssumer is NewHosted's Assumer over the host's metadata server,
// with a configuration that holds no credentials, reaching the fake.
func (f *fixture) googleAssumer() *Assumer {
	return f.hostedAssumer(HostRole{
		RoleARN: googleRoleARN, Audience: STSAudience, Holder: GoogleHolder, Src: workeridentity.NewGoogle(nil),
	})
}

// hostedAssumer is NewHosted's Assumer of h, with a configuration that
// holds no credentials, reaching the fake.
func (f *fixture) hostedAssumer(h HostRole) *Assumer {
	a := NewHosted(h, func(o *sts.Options) {
		o.BaseEndpoint = aws.String(f.srv.URL)
		o.RetryMaxAttempts = 1
	})
	a.load = func(context.Context) (aws.Config, error) { return aws.Config{}, nil }
	return a
}

func TestUnitAssumeWithGoogleIdentity(t *testing.T) {
	f, host := googleFixture(t, workersSA)
	as := worker("ours")
	as.DurationSeconds = 3600
	got, err := f.googleAssumer().Assume(t.Context(), []wire.RunSpecCloudAssumption{as}, "")
	if err != nil {
		t.Fatal(err)
	}
	calls := f.fake.Calls()
	if len(calls) != 2 || calls[0].Action != "AssumeRoleWithWebIdentity" || calls[0].AccessKeyID != "" ||
		calls[0].RoleARN != googleRoleARN || calls[0].SessionName != "infraweave-launcher" || !calls[0].Verified {
		t.Fatalf("calls = %+v", calls)
	}
	if c := calls[1]; c.Action != "AssumeRole" || c.AccessKeyID != calls[0].Issued.AccessKeyID ||
		c.ExternalID != "ours" || got[AccessKeyID] != c.Issued.AccessKeyID {
		t.Fatalf("the integration's role was assumed as %+v", c)
	}
	if ids := host.Calls(); len(ids) != 1 || ids[0].Audience != STSAudience {
		t.Fatalf("metadata calls = %+v", ids)
	}
	// The session is chained, so STS holds the integration's role to an
	// hour, and says so.
	as.DurationSeconds = 7200
	_, err = f.googleAssumer().Assume(t.Context(), []wire.RunSpecCloudAssumption{as}, "")
	var failed *Failed
	if !errors.As(err, &failed) || failed.Code != "ValidationError" {
		t.Fatalf("two chained hours = %v", err)
	}
}

func TestUnitGoogleIdentityRefused(t *testing.T) {
	f, host := googleFixture(t, "200000000000000000002")
	_, err := f.googleAssumer().Assume(t.Context(), []wire.RunSpecCloudAssumption{worker("ours")}, "")
	var failed *Failed
	if !errors.As(err, &failed) || failed.Code != "AccessDenied" || failed.Integration != "Worker" {
		t.Fatalf("another service account = %v", err)
	}
	want := "AWS integration Worker could not assume role " + roleARN + ": the launcher's Google service account " +
		"could not assume its AWS role " + googleRoleARN + ": AccessDenied."
	if err.Error() != want {
		t.Fatalf("error = %q", err)
	}
	if tok := host.Calls()[0].Token; tok == "" || strings.Contains(err.Error(), tok) {
		t.Fatal("the error holds the token, or none was issued")
	}
	for _, c := range f.fake.Calls() {
		if c.Action == "AssumeRole" {
			t.Fatal("a refused identity assumed the integration's role")
		}
	}
	// A metadata server that answers no token names no code.
	host.FailNext(identityfake.Google, 1<<20)
	_, err = f.googleAssumer().Assume(t.Context(), []wire.RunSpecCloudAssumption{worker("ours")}, "")
	if !errors.As(err, &failed) || failed.Code != "" || !strings.HasSuffix(err.Error(), "no token or no answer.") {
		t.Fatalf("no token = %v", err)
	}
}
