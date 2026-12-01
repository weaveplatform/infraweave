package awsfake_test

import (
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/weaveplatform/infraweave/internal/cloud/internal/federationtest"
)

// TestUnitHostSession checks that a session AddSession registers is
// handed out to the SDK's container credentials provider, signs calls as
// the role's session, and gets web identity tokens whose sub is the
// role, and that an unregistered key's URL answers 404.
func TestUnitHostSession(t *testing.T) {
	f, srv := outbound(t)
	issuer := f.EnableOutboundFederation(outboundAccount, srv.URL)
	uri := f.AddSession(srv.URL, "ASIAHOSTSESSION00001", outboundRole, "i-0123456789")
	for _, k := range []string{
		"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_ROLE_ARN",
		"AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_AUTHORIZATION_TOKEN",
	} {
		t.Setenv(k, "")
	}
	t.Setenv("AWS_CONFIG_FILE", t.TempDir()+"/none")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", t.TempDir()+"/none")
	t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", uri)
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	cfg, err := config.LoadDefaultConfig(t.Context(), config.WithRegion("eu-west-1"))
	if err != nil {
		t.Fatal(err)
	}
	c := sts.NewFromConfig(cfg, func(o *sts.Options) { o.BaseEndpoint = aws.String(srv.URL) })
	who, err := c.GetCallerIdentity(t.Context(), &sts.GetCallerIdentityInput{})
	if err != nil || aws.ToString(who.Arn) != "arn:aws:sts::444444444444:assumed-role/infraweave-server/i-0123456789" {
		t.Fatalf("caller %+v, %v", who, err)
	}
	tok, err := webToken(t, c, "RS256", "api://AzureADTokenExchange")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := federationtest.NewVerifier().Verify(t.Context(), issuer, tok)
	if err != nil || claims.String("sub") != outboundRole {
		t.Fatalf("claims %v, %v", claims, err)
	}
	resp, err := get(t, srv.URL+"/container-credentials/ASIAUNKNOWN")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("an unknown session = %d", resp.StatusCode)
	}
}
