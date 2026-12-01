package awsfake_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/aws-sdk-go-v2/service/sts/types"

	"github.com/weaveplatform/infraweave/internal/cloud/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/internal/federationtest"
)

// googleTrust admits Google ID tokens of the service account whose unique
// ID is 111, requested for sts.amazonaws.com.
const googleTrust = `{"Version":"2012-10-17","Statement":[
  {"Effect":"Allow","Principal":{"Federated":"accounts.google.com"},"Action":"sts:AssumeRoleWithWebIdentity",
   "Condition":{"StringEquals":{"accounts.google.com:sub":"111","accounts.google.com:aud":"111","accounts.google.com:oaud":"sts.amazonaws.com"}}}]}`

func TestUnitWebIdentityGoogle(t *testing.T) {
	google := federationtest.NewIssuer()
	t.Cleanup(google.Close)
	f := awsfake.New()
	f.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	f.SetGoogleIssuer(google.URL)
	const platform, target = "arn:aws:iam::333333333333:role/platform", "arn:aws:iam::222222222222:role/deploy"
	if err := f.TrustWebIdentity(platform, []byte(googleTrust)); err != nil {
		t.Fatal(err)
	}
	f.AddRole(awsfake.Role{ARN: target, Trusted: []string{platform}, MaxDuration: 4 * time.Hour})
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := sts.New(sts.Options{Region: "us-east-1", BaseEndpoint: aws.String(srv.URL), RetryMaxAttempts: 1})
	token := func(sub, azp, aud string) string {
		claims := map[string]any{"sub": sub, "aud": aud}
		if azp != "" {
			claims["azp"] = azp
		}
		return google.Sign(google.Token(claims))
	}
	web := func(tok string) (*sts.AssumeRoleWithWebIdentityOutput, error) {
		return c.AssumeRoleWithWebIdentity(t.Context(), &sts.AssumeRoleWithWebIdentityInput{
			RoleArn: aws.String(platform), RoleSessionName: aws.String("server"), WebIdentityToken: aws.String(tok),
		})
	}
	out, err := web(token("111", "111", "sts.amazonaws.com"))
	if err != nil {
		t.Fatal(err)
	}
	if got := aws.ToString(out.AssumedRoleUser.Arn); got != "arn:aws:sts::333333333333:assumed-role/platform/server" {
		t.Fatalf("assumed %s", got)
	}
	for _, c := range []struct{ name, token string }{
		{"another service account", token("222", "222", "sts.amazonaws.com")},
		{"another audience", token("111", "111", "api://AzureADTokenExchange")},
		{"no azp, so the aud key reads aud", token("111", "", "sts.amazonaws.com")},
	} {
		if _, err := web(c.token); code(t, err) != "AccessDenied" || strings.Contains(err.Error(), c.token) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// A session of the platform role assumes a role whose trust names the
	// platform role, chained, so for an hour at most.
	chained := sts.New(sts.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(srv.URL), RetryMaxAttempts: 1,
		Credentials: aws.NewCredentialsCache(staticCredentials{out.Credentials}),
	})
	in := func(seconds int32) *sts.AssumeRoleInput {
		return &sts.AssumeRoleInput{
			RoleArn: aws.String(target), RoleSessionName: aws.String("run"), DurationSeconds: aws.Int32(seconds),
		}
	}
	if _, err := chained.AssumeRole(t.Context(), in(3600)); err != nil {
		t.Fatalf("a chained hour: %v", err)
	}
	if _, err := chained.AssumeRole(t.Context(), in(7200)); code(t, err) != "ValidationError" ||
		!strings.Contains(err.Error(), "role chaining") {
		t.Fatalf("two chained hours: %v", err)
	}
	// Another issuer's token is no Google token, and its issuer has no
	// provider.
	other := federationtest.NewIssuer()
	t.Cleanup(other.Close)
	tok := other.Sign(other.Token(map[string]any{"sub": "111", "azp": "111", "aud": "sts.amazonaws.com"}))
	if _, err := web(tok); code(t, err) != "InvalidIdentityToken" {
		t.Fatalf("another issuer: %v", err)
	}
	// Google's keys are condition keys of Google's provider alone.
	if err := f.TrustWebIdentity(platform, []byte(strings.ReplaceAll(googleTrust, "accounts.google.com:oaud", "example.com:oaud"))); err == nil {
		t.Fatal("an oaud key of another provider was taken")
	}
}

// staticCredentials are the credentials an assumption issued.
type staticCredentials struct{ c *types.Credentials }

func (s staticCredentials) Retrieve(context.Context) (aws.Credentials, error) {
	return aws.Credentials{
		AccessKeyID: aws.ToString(s.c.AccessKeyId), SecretAccessKey: aws.ToString(s.c.SecretAccessKey),
		SessionToken: aws.ToString(s.c.SessionToken), Source: "test",
	}, nil
}
