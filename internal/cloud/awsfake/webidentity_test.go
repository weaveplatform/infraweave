package awsfake_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/weaveplatform/infraweave/internal/cloud/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/internal/federationtest"
)

const webRole = "arn:aws:iam::222222222222:role/deploy"

// webTrust admits the issuer's tokens for acme's audience whose subject
// is a write in the legacy space, or any subject of the release stack.
func webTrust(host string) string {
	return `{"Version":"2012-10-17","Statement":[
	  {"Effect":"Deny","Principal":{"Federated":"*"},"Action":"sts:AssumeRoleWithWebIdentity"},
	  {"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::222222222222:root"},"Action":"sts:AssumeRole"},
	  {"Effect":"Allow","Principal":{"Federated":"arn:aws:iam::222222222222:oidc-provider/` + host + `"},
	   "Action":["sts:AssumeRoleWithWebIdentity","sts:TagSession"],
	   "Condition":{"StringEquals":{"` + host + `:aud":"infraweave.test/acme"},"StringLike":{"` + host + `:sub":["space:legacy:*:scope:write","stack:release:*"]}}}]}`
}

type webFixture struct {
	fake   *awsfake.Fake
	issuer *federationtest.Issuer
	sts    *sts.Client
}

func webSetup(t *testing.T) *webFixture {
	t.Helper()
	is := federationtest.NewIssuer()
	t.Cleanup(is.Close)
	f := awsfake.New()
	f.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	arn := f.AddOIDCProvider("222222222222", awsfake.OIDCProvider{URL: is.URL, ClientIDs: []string{"infraweave.test/acme", "other"}})
	host := strings.TrimPrefix(is.URL, "http://")
	if arn != "arn:aws:iam::222222222222:oidc-provider/"+host {
		t.Fatalf("provider ARN = %s", arn)
	}
	if err := f.TrustWebIdentity(webRole, []byte(webTrust(host))); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := sts.New(sts.Options{Region: "eu-west-1", BaseEndpoint: aws.String(srv.URL), RetryMaxAttempts: 1})
	return &webFixture{fake: f, issuer: is, sts: c}
}

func (w *webFixture) token(claims map[string]any) string {
	return w.issuer.Sign(w.issuer.Token(claims))
}

func (w *webFixture) assume(ctx context.Context, role, token string) (*sts.AssumeRoleWithWebIdentityOutput, error) {
	return w.sts.AssumeRoleWithWebIdentity(ctx, &sts.AssumeRoleWithWebIdentityInput{
		RoleArn: aws.String(role), RoleSessionName: aws.String("run"), WebIdentityToken: aws.String(token),
	})
}

func TestUnitAssumeRoleWithWebIdentity(t *testing.T) {
	w := webSetup(t)
	tok := w.token(map[string]any{"sub": "space:legacy:stack:infra:scope:write", "aud": "infraweave.test/acme", "runId": "01RUN"})
	out, err := w.assume(t.Context(), webRole, tok)
	if err != nil {
		t.Fatal(err)
	}
	if aws.ToString(out.SubjectFromWebIdentityToken) != "space:legacy:stack:infra:scope:write" ||
		aws.ToString(out.Audience) != "infraweave.test/acme" || aws.ToString(out.Provider) != w.issuer.URL ||
		!strings.HasPrefix(aws.ToString(out.Credentials.AccessKeyId), "ASIA") ||
		aws.ToString(out.AssumedRoleUser.Arn) != "arn:aws:sts::222222222222:assumed-role/deploy/run" {
		t.Fatalf("answer = %+v", out)
	}
	calls := w.fake.Calls()
	if len(calls) != 1 || calls[0].Action != "AssumeRoleWithWebIdentity" || !calls[0].Verified ||
		calls[0].Claims.String("runId") != "01RUN" || calls[0].Status != http.StatusOK ||
		calls[0].Issued.AccessKeyID != aws.ToString(out.Credentials.AccessKeyId) {
		t.Fatalf("calls = %+v", calls)
	}
	// The second statement's StringLike value admits another subject.
	if _, err := w.assume(t.Context(), webRole, w.token(map[string]any{"sub": "stack:release:x", "aud": "infraweave.test/acme"})); err != nil {
		t.Fatal(err)
	}
}

func TestUnitAssumeRoleWithWebIdentityRefused(t *testing.T) {
	w := webSetup(t)
	other := federationtest.NewIssuer()
	t.Cleanup(other.Close)
	good := map[string]any{"sub": "space:legacy:stack:infra:scope:write", "aud": "infraweave.test/acme"}
	with := func(k string, v any) map[string]any {
		out := map[string]any{}
		for key, val := range good {
			out[key] = val
		}
		out[k] = v
		return out
	}
	for _, c := range []struct {
		name, role, token, code, message string
		verified                         bool
	}{
		{"another space", webRole, w.token(with("sub", "space:team:stack:infra:scope:write")), "AccessDenied", "Not authorized", true},
		{"a read scope", webRole, w.token(with("sub", "space:legacy:stack:infra:scope:read")), "AccessDenied", "Not authorized", true},
		{"an audience the trust does not name", webRole, w.token(with("aud", "other")), "AccessDenied", "Not authorized", true},
		{"an audience the provider does not list", webRole, w.token(with("aud", "infraweave.test/acme-dev")), "InvalidIdentityToken", "Incorrect token audience", true},
		{"an expired token", webRole, w.token(with("exp", time.Now().Add(-time.Minute).Unix())), "ExpiredTokenException", "Token expired", false},
		{"another key", webRole, federationtest.SignWith(federationtest.NewKey(), w.issuer.Token(good)), "InvalidIdentityToken", "could not be verified", false},
		{"no provider", webRole, other.Sign(other.Token(good)), "InvalidIdentityToken", "No OpenIDConnect provider found", false},
		{"not a JWT", webRole, "opaque", "InvalidIdentityToken", "not a valid JWT", false},
		{"no such role", "arn:aws:iam::222222222222:role/none", w.token(good), "AccessDenied", "Not authorized", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			w.fake.Reset()
			_, err := w.assume(t.Context(), c.role, c.token)
			if code(t, err) != c.code || !strings.Contains(err.Error(), c.message) {
				t.Fatalf("AssumeRoleWithWebIdentity = %v", err)
			}
			if strings.Contains(err.Error(), c.token) {
				t.Fatal("the answer holds the token")
			}
			calls := w.fake.Calls()
			if len(calls) != 1 || calls[0].Code != c.code || calls[0].Verified != c.verified || calls[0].Issued.AccessKeyID != "" {
				t.Fatalf("calls = %+v", calls)
			}
		})
	}
}

func TestUnitWebIdentityClockAndIssuer(t *testing.T) {
	w := webSetup(t)
	tok := w.token(map[string]any{"sub": "space:legacy:x:scope:write", "aud": "infraweave.test/acme"})
	w.fake.SetClock(func() time.Time { return time.Now().Add(2 * time.Hour) })
	if _, err := w.assume(t.Context(), webRole, tok); code(t, err) != "ExpiredTokenException" {
		t.Fatalf("two hours on = %v", err)
	}
	w.fake.SetClock(time.Now)
	f := awsfake.New()
	f.AddOIDCProvider("222222222222", awsfake.OIDCProvider{URL: "http://127.0.0.1:1", ClientIDs: []string{"x"}})
	if err := f.TrustWebIdentity(webRole, []byte(webTrust("127.0.0.1:1"))); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := sts.New(sts.Options{Region: "eu-west-1", BaseEndpoint: aws.String(srv.URL), RetryMaxAttempts: 1})
	_, err := c.AssumeRoleWithWebIdentity(t.Context(), &sts.AssumeRoleWithWebIdentityInput{
		RoleArn: aws.String(webRole), RoleSessionName: aws.String("run"),
		WebIdentityToken: aws.String(federationtest.SignWith(federationtest.NewKey(), map[string]any{"iss": "http://127.0.0.1:1"})),
	})
	if code(t, err) != "IDPCommunicationError" {
		t.Fatalf("an undiscoverable issuer = %v", err)
	}
}

func TestUnitWebIdentityValidation(t *testing.T) {
	w := webSetup(t)
	tok := w.token(map[string]any{"sub": "space:legacy:x:scope:write", "aud": "infraweave.test/acme"})
	_, err := w.sts.AssumeRoleWithWebIdentity(t.Context(), &sts.AssumeRoleWithWebIdentityInput{
		RoleArn: aws.String(webRole), RoleSessionName: aws.String("run"), WebIdentityToken: aws.String(tok),
		DurationSeconds: aws.Int32(7200),
	})
	if code(t, err) != "ValidationError" || !strings.Contains(err.Error(), "MaxSessionDuration") {
		t.Fatalf("beyond the role's maximum = %v", err)
	}
	_, err = w.sts.AssumeRoleWithWebIdentity(t.Context(), &sts.AssumeRoleWithWebIdentityInput{
		RoleArn: aws.String(webRole), RoleSessionName: aws.String("run"), WebIdentityToken: aws.String(tok),
		DurationSeconds: aws.Int32(60),
	})
	if code(t, err) != "ValidationError" {
		t.Fatalf("under STS's minimum = %v", err)
	}
}

func TestUnitWebIdentityFaults(t *testing.T) {
	w := webSetup(t)
	tok := w.token(map[string]any{"sub": "space:legacy:x:scope:write", "aud": "infraweave.test/acme"})
	for name, c := range map[string]struct {
		fault awsfake.Fault
		code  string
	}{
		"server error": {awsfake.FaultServerError, "InternalFailure"},
		"throttle":     {awsfake.FaultThrottle, "Throttling"},
	} {
		w.fake.FailRole(webRole, c.fault)
		if _, err := w.assume(t.Context(), webRole, tok); code(t, err) != c.code {
			t.Errorf("%s: %v", name, err)
		}
	}
	w.fake.FailRole(webRole, awsfake.FaultMalformed)
	var api interface{ ErrorCode() string }
	if _, err := w.assume(t.Context(), webRole, tok); err == nil || errors.As(err, &api) {
		t.Errorf("malformed: %v", err)
	}
	w.fake.FailRole(webRole, awsfake.FaultTimeout)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := w.assume(ctx, webRole, tok); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("timeout: %v", err)
	}
	w.fake.FailRole(webRole, awsfake.FaultNone)
	if _, err := w.assume(t.Context(), webRole, tok); err != nil {
		t.Fatal(err)
	}
}

func TestUnitTrustPolicyRefused(t *testing.T) {
	f := awsfake.New()
	for _, policy := range []string{
		`not json`,
		`{"Statement":[{"Effect":"Allow","Action":"sts:AssumeRoleWithWebIdentity","Condition":{"StringNotEquals":{"h:sub":"x"}}}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"sts:AssumeRoleWithWebIdentity","Condition":{"StringLike":{"h:email":"x"}}}]}`,
		`{"Statement":[{"Effect":"Allow","Action":{"x":1}}]}`,
	} {
		if err := f.TrustWebIdentity(webRole, []byte(policy)); !errors.Is(err, awsfake.ErrTrustPolicy) {
			t.Errorf("TrustWebIdentity(%s) = %v", policy, err)
		}
	}
}
