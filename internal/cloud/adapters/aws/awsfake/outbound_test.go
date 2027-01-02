package awsfake_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/federationtest"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
)

const (
	outboundAccount = "444444444444"
	outboundUser    = "arn:aws:iam::444444444444:user/server"
	outboundRole    = "arn:aws:iam::444444444444:role/infraweave-server"
)

// outbound serves a fake whose account outboundAccount has the user
// AKIDSERVER and the role outboundRole, which the user may assume.
func outbound(t *testing.T) (*awsfake.Fake, *httptest.Server) {
	t.Helper()
	f := awsfake.New()
	f.AddCaller("AKIDSERVER", outboundAccount, outboundUser)
	f.AddRole(awsfake.Role{ARN: outboundRole, Trusted: []string{outboundAccount}})
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func signed(srv *httptest.Server, key string) *sts.Client {
	return sts.New(sts.Options{
		Region: "eu-west-1", BaseEndpoint: aws.String(srv.URL), RetryMaxAttempts: 1,
		Credentials: credentials.NewStaticCredentialsProvider(key, "test0secret0key0long0enough0for0fips0hmac", ""),
	})
}

func webToken(t *testing.T, c *sts.Client, alg string, audiences ...string) (string, error) {
	t.Helper()
	out, err := c.GetWebIdentityToken(t.Context(), &sts.GetWebIdentityTokenInput{
		Audience: audiences, SigningAlgorithm: aws.String(alg),
	})
	if err != nil {
		return "", err
	}
	return aws.ToString(out.WebIdentityToken), nil
}

// get is a GET of url under the test's context.
func get(t *testing.T, url string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return http.DefaultClient.Do(req) //nolint:wrapcheck // the test reads the client's own error
}

func stsCode(err error) string {
	var api smithy.APIError
	if errors.As(err, &api) {
		return api.ErrorCode()
	}
	return ""
}

func TestUnitOutboundFederation(t *testing.T) {
	f, srv := outbound(t)
	c := signed(srv, "AKIDSERVER")
	if _, err := webToken(t, c, "RS256", "api://AzureADTokenExchange"); stsCode(err) != "OutboundWebIdentityFederationDisabledException" {
		t.Fatalf("disabled = %v", err)
	}
	resp, err := get(t, srv.URL+"/outbound/"+outboundAccount+"/jwks")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a disabled account's JWKS answers %d", resp.StatusCode)
	}
	issuer := f.EnableOutboundFederation(outboundAccount, srv.URL+"/")
	if issuer != srv.URL+"/outbound/"+outboundAccount {
		t.Fatalf("issuer = %s", issuer)
	}
	verifier := federationtest.NewVerifier()
	verifier.SetClient(&http.Client{Timeout: 10 * time.Second})
	for _, alg := range []string{"RS256", "ES384"} {
		tok, err := webToken(t, c, alg, "api://AzureADTokenExchange")
		if err != nil {
			t.Fatal(err)
		}
		claims, err := verifier.Verify(t.Context(), issuer, tok)
		if err != nil || claims.String("sub") != outboundUser ||
			!slices.Equal(claims.Audiences(), []string{"api://AzureADTokenExchange"}) {
			t.Fatalf("%s token = %v, %v", alg, claims, err)
		}
	}
	session, err := c.AssumeRole(t.Context(), &sts.AssumeRoleInput{
		RoleArn: aws.String(outboundRole), RoleSessionName: aws.String("server"),
	})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := webToken(t, signed(srv, aws.ToString(session.Credentials.AccessKeyId)), "RS256", "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := verifier.Verify(t.Context(), issuer, tok)
	if err != nil || claims.String("sub") != outboundRole || !slices.Equal(claims.Audiences(), []string{"a", "b"}) {
		t.Fatalf("the role's token = %v, %v", claims, err)
	}
	calls := f.Calls()
	last := calls[len(calls)-1]
	if last.Action != "GetWebIdentityToken" || last.Issued.WebIdentityToken != tok || !slices.Equal(last.Audiences, []string{"a", "b"}) {
		t.Fatalf("the last call = %+v", last)
	}
	if _, err := webToken(t, signed(srv, "AKIDUNKNOWN"), "RS256", "a"); stsCode(err) != "InvalidClientTokenId" {
		t.Fatalf("an unknown caller = %v", err)
	}
}

// TestUnitOutboundValidation checks the requests STS refuses before it
// issues a token, sent as the form the SDK sends.
func TestUnitOutboundValidation(t *testing.T) {
	f, srv := outbound(t)
	f.EnableOutboundFederation(outboundAccount, srv.URL)
	for name, form := range map[string]url.Values{
		"no audience":  {"SigningAlgorithm": {"RS256"}},
		"an algorithm": {"Audience.member.1": {"a"}, "SigningAlgorithm": {"HS256"}},
		"a long life":  {"Audience.member.1": {"a"}, "SigningAlgorithm": {"RS256"}, "DurationSeconds": {"3601"}},
		"a short life": {"Audience.member.1": {"a"}, "SigningAlgorithm": {"RS256"}, "DurationSeconds": {"59"}},
		"11 audiences": elevenAudiences(),
	} {
		form.Set("Action", "GetWebIdentityToken")
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIDSERVER/20261201/eu-west-1/sts/aws4_request, Signature=x")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(b), "ValidationError") {
			t.Errorf("%s: %d %s", name, resp.StatusCode, b)
		}
	}
	resp, err := get(t, srv.URL+"/outbound/"+outboundAccount+"/.well-known/openid-configuration")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var doc struct {
		Issuer string `json:"issuer"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil || doc.Issuer != srv.URL+"/outbound/"+outboundAccount {
		t.Fatalf("discovery = %+v, %v", doc, err)
	}
	other, err := get(t, srv.URL+"/outbound/555555555555/.well-known/openid-configuration")
	if err != nil {
		t.Fatal(err)
	}
	_ = other.Body.Close()
	if other.StatusCode != http.StatusNotFound {
		t.Fatalf("another account's discovery answers %d", other.StatusCode)
	}
}

func elevenAudiences() url.Values {
	v := url.Values{"SigningAlgorithm": {"RS256"}}
	for i := 1; i <= 11; i++ {
		v.Set("Audience.member."+strconv.Itoa(i), "a")
	}
	return v
}

// TestUnitWebIdentityEntra checks that an IAM OIDC provider of a managed
// identity's v2.0 issuer admits its token once the provider lists the
// identity's own client ID, the token's azp, and the trust holds oaud to
// the application, and that another subject or another application is
// refused. A provider that lists the application alone refuses the token
// although its aud matches.
func TestUnitWebIdentityEntra(t *testing.T) {
	const objectID, app = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "11111111-2222-3333-4444-555555555555"
	host := identityfake.New(objectID, "header", "1")
	hostSrv := host.Start()
	t.Cleanup(hostSrv.Close)
	issuer := host.Issuer(identityfake.Azure)
	f := awsfake.New()
	f.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	arn := f.AddOIDCProvider(outboundAccount, awsfake.OIDCProvider{URL: issuer, ClientIDs: []string{identityfake.AzureClientID}})
	h := strings.TrimPrefix(issuer, "http://")
	trust := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Federated":"` + arn +
		`"},"Action":"sts:AssumeRoleWithWebIdentity","Condition":{"StringEquals":{"` + h + `:sub":"` + objectID +
		`","` + h + `:aud":"` + identityfake.AzureClientID + `","` + h + `:oaud":"` + app + `"}}}]}`
	if err := f.TrustWebIdentity(outboundRole, []byte(trust)); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := sts.New(sts.Options{Region: "us-east-1", BaseEndpoint: aws.String(srv.URL), RetryMaxAttempts: 1})
	token := func(aud string) string {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet,
			hostSrv.URL+"/azure/msi/token?api-version=2019-08-01&resource="+url.QueryEscape(aud), nil)
		req.Header.Set("X-IDENTITY-HEADER", "header")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			Token string `json:"access_token"` //nolint:tagliatelle // the managed identity's spelling
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out.Token
	}
	assume := func(tok string) error {
		_, err := c.AssumeRoleWithWebIdentity(t.Context(), &sts.AssumeRoleWithWebIdentityInput{
			RoleArn: aws.String(outboundRole), RoleSessionName: aws.String("server"), WebIdentityToken: aws.String(tok),
		})
		return err
	}
	if err := assume(token(app)); err != nil {
		t.Fatal(err)
	}
	if err := assume(token("api://AzureADTokenExchange")); stsCode(err) != "AccessDenied" {
		t.Fatalf("another audience = %v", err)
	}
	f.AddOIDCProvider(outboundAccount, awsfake.OIDCProvider{URL: issuer, ClientIDs: []string{app}})
	if err := assume(token(app)); stsCode(err) != "InvalidIdentityToken" {
		t.Fatalf("a provider listing the aud and not the azp = %v", err)
	}
	f.AddOIDCProvider(outboundAccount, awsfake.OIDCProvider{URL: issuer, ClientIDs: []string{identityfake.AzureClientID}})
	other := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Federated":"` + arn +
		`"},"Action":"sts:AssumeRoleWithWebIdentity","Condition":{"StringEquals":{"` + h +
		`:sub":"ffffffff-bbbb-cccc-dddd-eeeeeeeeeeee"}}}]}`
	if err := f.TrustWebIdentity(outboundRole, []byte(other)); err != nil {
		t.Fatal(err)
	}
	if err := assume(token(app)); stsCode(err) != "AccessDenied" {
		t.Fatalf("another subject = %v", err)
	}
}
