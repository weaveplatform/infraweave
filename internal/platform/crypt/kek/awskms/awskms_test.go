package awskms_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/go-chi/chi/v5"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek/awskms"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek/kektest"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/objectstoretest"
	"github.com/weaveplatform/infraweave/test/deps"
)

func endpoint(url string) func(*kms.Options) {
	return func(o *kms.Options) { o.BaseEndpoint = aws.String(url) }
}

// The test credentials. SigV4 keys its HMAC with "AWS4" and the secret, and
// FIPS 140-only mode refuses an HMAC key under 112 bits, so the secret is
// as long as a real one.
const accessKey, secretKey = "infraweave-test", "infraweave-test-secret-0123456789abcdefghi" //nolint:gosec // a test credential

func environment(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", accessKey)
	t.Setenv("AWS_SECRET_ACCESS_KEY", secretKey)
	t.Setenv("AWS_PROFILE", "")
}

// TestAccAWSKMS runs the contract against moto's KMS, with the key named
// by its ARN and by an alias.
func TestAccAWSKMS(t *testing.T) {
	environment(t)
	url := objectstoretest.Emulator(t, deps.ImageMoto, "5000/tcp",
		testcontainers.WithWaitStrategy(wait.ForHTTP("/moto-api/").WithPort("5000/tcp")))
	c := kek.AWSKMSConfig{Region: "us-east-1"}
	admin := kms.New(kms.Options{
		Region:       c.Region,
		BaseEndpoint: aws.String(url),
		Credentials:  credentials.NewStaticCredentialsProvider(accessKey, secretKey, ""),
	})
	created, err := admin.CreateKey(t.Context(), &kms.CreateKeyInput{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.CreateAlias(t.Context(), &kms.CreateAliasInput{
		AliasName:   aws.String("alias/infraweave"),
		TargetKeyId: created.KeyMetadata.KeyId,
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{*created.KeyMetadata.Arn, "alias/infraweave"} {
		c.KeyID = id
		p, err := awskms.New(t.Context(), c, endpoint(url))
		if err != nil {
			t.Fatal(err)
		}
		kektest.Contract(t, p, "awskms:"+id)
	}
}

// KeyEnv names the symmetric KMS key the live test wraps with, by its ARN,
// which test/terraform/cloud/kek/aws creates.
const KeyEnv = "INFRAWEAVE_TEST_AWSKMS_KEY"

// keyRegion matches a KMS key ARN and captures its region, which the
// provider wraps in.
var keyRegion = regexp.MustCompile("^arn:aws[a-z-]*:kms:([a-z0-9-]+):[0-9]{12}:key/[0-9a-f-]+$")

// TestE2EAWSKMSLive runs the contract against AWS KMS with the AWS SDK's
// default credentials, under the key KeyEnv names by its ARN. It sets no
// static test credentials, which would hide the job's.
func TestE2EAWSKMSLive(t *testing.T) {
	key := os.Getenv(KeyEnv)
	if key == "" {
		t.Fatalf("%s is not set: key-encryption-keys provides the KMS key to test against", KeyEnv)
	}
	m := keyRegion.FindStringSubmatch(key)
	if m == nil {
		t.Fatalf("%s=%q is not a KMS key ARN", KeyEnv, key)
	}
	p, err := awskms.New(t.Context(), kek.AWSKMSConfig{KeyID: key, Region: m[1]})
	if err != nil {
		t.Fatal(err)
	}
	kektest.Contract(t, p, "awskms:"+key)
}

// kmsError models KMS answering every call with the error typ.
func kmsError(t *testing.T, typ string) string {
	t.Helper()
	r := chi.NewRouter()
	r.Post("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"__type":"` + typ + `","message":"refused"}`))
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestUnitAWSKMSErrors checks how Decrypt's refusals read: a blob another
// key wrapped is ErrUnwrap, as KMS answers it with IncorrectKeyException,
// and a refused permission is not, since the KEK may be right and the
// operator must fix the key policy instead.
func TestUnitAWSKMSErrors(t *testing.T) {
	environment(t)
	for typ, wrongKEK := range map[string]bool{
		"IncorrectKeyException":      true,
		"InvalidCiphertextException": true,
		"AccessDeniedException":      false,
	} {
		p, err := awskms.New(
			t.Context(),
			kek.AWSKMSConfig{KeyID: "alias/infraweave", Region: "us-east-1"},
			endpoint(kmsError(t, typ)),
		)
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.Unwrap(t.Context(), 1, []byte("blob"))
		if errors.Is(err, kek.ErrUnwrap) != wrongKEK || !strings.Contains(err.Error(), typ) ||
			!strings.Contains(err.Error(), "awskms:alias/infraweave") {
			t.Errorf("%s: %v", typ, err)
		}
	}
}

// TestUnitAWSKMSUnreachable checks that a KMS the provider cannot reach
// fails with the provider and key named, not as a wrong KEK.
func TestUnitAWSKMSUnreachable(t *testing.T) {
	environment(t)
	p, err := awskms.New(
		t.Context(),
		kek.AWSKMSConfig{KeyID: "alias/infraweave", Region: "us-east-1"},
		endpoint("http://127.0.0.1:1"),
		func(o *kms.Options) { o.RetryMaxAttempts = 1 },
	)
	if err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() error{
		"wrap": func() error { _, err := p.Wrap(t.Context(), 1, kektest.Key()); return err },
		"unwrap": func() error {
			_, err := p.Unwrap(t.Context(), 1, []byte("blob"))
			return err
		},
	} {
		if err := call(); err == nil || errors.Is(err, kek.ErrUnwrap) ||
			!strings.Contains(err.Error(), "awskms:alias/infraweave") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := awskms.New(t.Context(), kek.AWSKMSConfig{}); !errors.Is(err, kek.ErrConfig) {
		t.Errorf("no key: %v", err)
	}
}
