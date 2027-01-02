package workeridentity

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
)

const workerRole = "arn:aws:iam::444444444444:user/workers"

// awsHost serves STS with the caller AKIDWORKER in the account
// 444444444444 and points the SDK's chain at its key and the fake alone.
func awsHost(t *testing.T) (*awsfake.Fake, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	for _, k := range []string{
		"AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_REGION", "AWS_DEFAULT_REGION", "AWS_ROLE_ARN",
		"AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI",
		"AWS_ENDPOINT_URL",
	} {
		t.Setenv(k, "")
	}
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIDWORKER")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test0secret0key0long0enough0for0fips0hmac")
	f := awsfake.New()
	f.AddCaller("AKIDWORKER", "444444444444", workerRole)
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("AWS_ENDPOINT_URL_STS", srv.URL)
	return f, srv
}

func once(o *sts.Options) { o.RetryMaxAttempts = 1 }

func TestUnitAWS(t *testing.T) {
	f, srv := awsHost(t)
	s := Sources{AWSRole: NewAWS(once)}
	_, err := s.Token(t.Context(), AWSRole, audience)
	if err == nil || err.Error() != "the AWS IAM role: AWS STS refused its web identity token: "+
		"OutboundWebIdentityFederationDisabledException" {
		t.Fatalf("disabled = %v", err)
	}
	f.EnableOutboundFederation("444444444444", srv.URL)
	tok, err := s.Token(t.Context(), AWSRole, audience)
	if err != nil {
		t.Fatal(err)
	}
	if iss, sub, aud := claims(t, tok); iss != srv.URL+"/outbound/444444444444" || sub != workerRole || aud != audience {
		t.Fatalf("the token names %s for %s", sub, aud)
	}
	calls := f.Calls()
	if last := calls[len(calls)-1]; last.Action != "GetWebIdentityToken" || last.Region != defaultRegion ||
		last.Duration.Seconds() != webTokenSeconds || last.Issued.WebIdentityToken != tok {
		t.Fatalf("the call = %+v", last)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := NewAWS(once).Token(ctx, audience); err == nil || !strings.HasPrefix(err.Error(), "the AWS IAM role: ") ||
		strings.Contains(err.Error(), tok) {
		t.Fatalf("no answer = %v", err)
	}
	// A profile no configuration names fails the SDK's configuration load.
	t.Setenv("AWS_PROFILE", "infraweave-no-such-profile")
	if _, err := NewAWS().Token(t.Context(), audience); err == nil ||
		!strings.HasPrefix(err.Error(), "the AWS IAM role: the AWS SDK's configuration: ") {
		t.Fatalf("an unreadable configuration = %v", err)
	}
	if New(nil)[AWSRole] == nil {
		t.Fatal("New answers no AWS source")
	}
}
