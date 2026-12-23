package cloudauth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
	"github.com/go-chi/chi/v5"
	jose "github.com/go-jose/go-jose/v4"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/cloud/awsfake"
)

// The launcher's own identity: an IAM role of the workers' account, whose
// access key signs its calls. The secret is 40 characters, since SigV4's
// HMAC key under FIPS 140-3 needs at least 112 bits.
const (
	workerKey    = "AKIAWORKERIDENTITY01"
	workerSecret = "worker0secret0key0for0the0fake0sts000000"
	workerARN    = "arn:aws:iam::333333333333:role/workers"
	roleARN      = "arn:aws:iam::222222222222:role/deploy"
)

// fixture is a fake STS that knows the launcher's identity and a role
// that trusts it with the external ID "ours" for up to 12 hours.
type fixture struct {
	fake *awsfake.Fake
	srv  *httptest.Server
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := awsfake.New()
	f.AddCaller(workerKey, "333333333333", workerARN)
	f.AddRole(awsfake.Role{ARN: roleARN, Trusted: []string{workerARN}, ExternalID: "ours", MaxDuration: 12 * time.Hour})
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &fixture{fake: f, srv: srv}
}

// assumer is an Assumer whose configuration holds creds and whose STS
// calls reach the fake, each attempted once.
func (f *fixture) assumer(creds aws.CredentialsProvider) *Assumer {
	a := New(func(o *sts.Options) {
		o.BaseEndpoint = aws.String(f.srv.URL)
		o.RetryMaxAttempts = 1
	})
	a.load = func(context.Context) (aws.Config, error) { return aws.Config{Credentials: creds}, nil }
	return a
}

func static() aws.CredentialsProvider {
	return credentials.NewStaticCredentialsProvider(workerKey, workerSecret, "")
}

func worker(externalID string) wire.RunSpecCloudAssumption {
	return wire.RunSpecCloudAssumption{
		Integration: "Worker", IntegrationId: "01INTEGRATION", AssumeWith: wire.WORKERCREDENTIALS,
		RoleArn: roleARN, ExternalId: externalID, SessionName: "01RUN@infra@acme", DurationSeconds: 7200,
		Region: aws.String("eu-west-1"), Tags: map[string]string{"run": "01RUN", "stack": "infra", "space": "legacy"},
	}
}

// issued is the credentials of the fake's last call as the run receives
// them.
func (f *fixture) issued(t *testing.T) map[string]string {
	t.Helper()
	calls := f.fake.Calls()
	i := calls[len(calls)-1].Issued
	return map[string]string{
		AccessKeyID: i.AccessKeyID, SecretAccessKey: i.SecretAccessKey,
		SecurityToken: i.SessionToken, SessionToken: i.SessionToken,
	}
}

func TestUnitAssumeWithWorkerCredentials(t *testing.T) {
	f := newFixture(t)
	got, err := f.assumer(static()).Assume(t.Context(), []wire.RunSpecCloudAssumption{worker("ours")}, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := f.issued(t); !maps.Equal(got, want) || got[AccessKeyID] == "" {
		t.Fatalf("variables = %v, want %v", got, want)
	}
	c := f.fake.Calls()[0]
	if c.Action != "AssumeRole" || c.AccessKeyID != workerKey || c.RoleARN != roleARN || c.ExternalID != "ours" ||
		c.SessionName != "01RUN@infra@acme" || c.Duration != 2*time.Hour || c.Region != "eu-west-1" ||
		!maps.Equal(c.Tags, map[string]string{"run": "01RUN", "stack": "infra", "space": "legacy"}) {
		t.Fatalf("call = %+v", c)
	}
	if names := Variables(); len(names) != len(got) {
		t.Fatalf("variables %v named %v", got, names)
	}
}

// TestUnitAssumeEachInOrder checks that each assumption is made and the
// last one's credentials are answered, with the SDK's region when the
// assumption names none.
func TestUnitAssumeEachInOrder(t *testing.T) {
	f := newFixture(t)
	second := worker("ours")
	second.Region, second.Tags = nil, map[string]string{}
	got, err := f.assumer(static()).Assume(t.Context(), []wire.RunSpecCloudAssumption{worker("ours"), second}, "")
	if err != nil {
		t.Fatal(err)
	}
	calls := f.fake.Calls()
	if len(calls) != 2 || calls[1].Region != defaultRegion || calls[1].Tags != nil || !maps.Equal(got, f.issued(t)) {
		t.Fatalf("calls = %+v, variables %v", calls, got)
	}
}

func TestUnitAssumeRefused(t *testing.T) {
	f := newFixture(t)
	_, err := f.assumer(static()).Assume(t.Context(), []wire.RunSpecCloudAssumption{worker("acme@x@infra@read")}, "")
	var failed *Failed
	if !errors.As(err, &failed) || failed.Code != accessDenied {
		t.Fatalf("err = %v, want AccessDenied", err)
	}
	want := "AWS integration Worker could not assume role " + roleARN + ": AccessDenied: " + TrustDetail + "."
	if err.Error() != want || strings.Contains(err.Error(), workerARN) {
		t.Fatalf("err = %q, want %q", err, want)
	}
}

func TestUnitAssumeWithoutIdentity(t *testing.T) {
	f := newFixture(t)
	none := aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{}, errors.New("no EC2 IMDS role found")
	})
	for name, creds := range map[string]aws.CredentialsProvider{"no chain": nil, "chain fails": none} {
		_, err := f.assumer(creds).Assume(t.Context(), []wire.RunSpecCloudAssumption{worker("ours")}, "")
		if !errors.Is(err, ErrNoIdentity) || !strings.Contains(err.Error(), "launcher's own AWS identity has no credentials") {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	if len(f.fake.Calls()) != 0 {
		t.Fatalf("calls = %+v, want none", f.fake.Calls())
	}
}

func TestUnitAssumeFailures(t *testing.T) {
	f := newFixture(t)
	a := f.assumer(static())
	f.fake.FailRole(roleARN, awsfake.FaultServerError)
	_, err := a.Assume(t.Context(), []wire.RunSpecCloudAssumption{worker("ours")}, "")
	if err == nil || !strings.HasSuffix(err.Error(), ": AWS STS failed: InternalFailure.") {
		t.Fatalf("err = %v", err)
	}
	f.fake.FailRole(roleARN, awsfake.FaultNone)

	odd := worker("ours")
	odd.AssumeWith = "AMBIENT"
	if _, err := a.Assume(t.Context(), []wire.RunSpecCloudAssumption{odd}, ""); !errors.Is(err, errMode) ||
		!strings.Contains(err.Error(), `"AMBIENT"`) {
		t.Fatalf("err = %v", err)
	}

	if _, err := a.Assume(t.Context(), nil, ""); err != nil {
		t.Fatal(err)
	}
}

// TestUnitAssumeLoadsConfigurationUntilItLoads checks that a configuration
// that cannot be loaded fails the assumption, naming why, and that the
// next assumption loads it again.
func TestUnitAssumeLoadsConfigurationUntilItLoads(t *testing.T) {
	f := newFixture(t)
	a := f.assumer(static())
	ok := a.load
	loads := 0
	a.load = func(ctx context.Context) (aws.Config, error) {
		loads++
		if loads == 1 {
			return aws.Config{}, errors.New("the shared config file is not INI")
		}
		return ok(ctx)
	}
	_, err := a.Assume(t.Context(), []wire.RunSpecCloudAssumption{worker("ours")}, "")
	if !errors.Is(err, errConfig) || !strings.Contains(err.Error(), "not INI") {
		t.Fatalf("err = %v", err)
	}
	for range 2 {
		if _, err := a.Assume(t.Context(), []wire.RunSpecCloudAssumption{worker("ours")}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if loads != 2 {
		t.Fatalf("loaded %d times, want 2", loads)
	}
}

// TestUnitAssumeFromTheEnvironment checks the default configuration: the
// SDK reads the launcher's identity and AWS_ENDPOINT_URL_STS from the
// environment, and with no region anywhere calls us-east-1.
func TestUnitAssumeFromTheEnvironment(t *testing.T) {
	f := newFixture(t)
	none := t.TempDir() + "/none"
	for k, v := range map[string]string{
		"AWS_ACCESS_KEY_ID": workerKey, "AWS_SECRET_ACCESS_KEY": workerSecret, "AWS_SESSION_TOKEN": "",
		"AWS_PROFILE": "", "AWS_CONFIG_FILE": none, "AWS_SHARED_CREDENTIALS_FILE": none,
		"AWS_REGION": "", "AWS_DEFAULT_REGION": "", "AWS_ENDPOINT_URL": "", "AWS_ENDPOINT_URL_STS": f.srv.URL,
		"AWS_EC2_METADATA_DISABLED": "true", "AWS_ROLE_ARN": "", "AWS_WEB_IDENTITY_TOKEN_FILE": "",
		"AWS_CONTAINER_CREDENTIALS_FULL_URI": "", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": "",
	} {
		t.Setenv(k, v)
	}
	as := worker("ours")
	as.Region = nil
	got, err := New().Assume(t.Context(), []wire.RunSpecCloudAssumption{as}, "")
	if err != nil {
		t.Fatal(err)
	}
	c := f.fake.Calls()[0]
	if c.AccessKeyID != workerKey || c.Region != defaultRegion || !maps.Equal(got, f.issued(t)) {
		t.Fatalf("call = %+v", c)
	}
}

// TestUnitAssumeStopsAtTheDeadline checks that an STS that never answers
// fails the assumption when the preparation's context ends, as no answer.
func TestUnitAssumeStopsAtTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := awsfake.New()
		fake.AddCaller(workerKey, "333333333333", workerARN)
		fake.FailNext(awsfake.FaultTimeout, 1)
		a := New(func(o *sts.Options) {
			o.BaseEndpoint = aws.String("http://sts.test")
			o.HTTPClient = &http.Client{Transport: inMemory{fake}}
			o.RetryMaxAttempts = 1
		})
		a.load = func(context.Context) (aws.Config, error) { return aws.Config{Credentials: static()}, nil }
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
		defer cancel()
		start := time.Now()
		_, err := a.Assume(ctx, []wire.RunSpecCloudAssumption{worker("ours")}, "")
		if !errors.Is(err, context.DeadlineExceeded) || !strings.HasSuffix(err.Error(), ": AWS STS failed: no answer.") {
			t.Fatalf("err = %v", err)
		}
		if waited := time.Since(start); waited != 10*time.Minute {
			t.Fatalf("waited %s, want the deadline", waited)
		}
	})
}

// inMemory serves each request with a handler in the caller's goroutine,
// so a synctest bubble sees the handler's waits.
type inMemory struct{ h http.Handler }

func (m inMemory) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	m.h.ServeHTTP(w, r)
	if err := r.Context().Err(); err != nil {
		return nil, err //nolint:wrapcheck // the context's own error
	}
	return w.Result(), nil
}

// issuer is an OpenID Provider of one ES256 key, as the server's
// federation token issuer publishes it.
type issuer struct {
	url string
	key *ecdsa.PrivateKey
}

func newIssuer(t *testing.T) *issuer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	is := &issuer{key: key}
	r := chi.NewRouter()
	r.Get("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": is.url, "jwks_uri": is.url + "/jwks", "response_types_supported": []string{"id_token"},
			"subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": []string{"ES256"},
		})
	})
	r.Get("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
			Key: key.Public(), KeyID: "k", Algorithm: "ES256", Use: "sig",
		}}})
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	is.url = srv.URL
	return is
}

func (is *issuer) sign(t *testing.T, sub string) string {
	t.Helper()
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: is.key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "k"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	payload, err := json.Marshal(map[string]any{
		"iss": is.url, "aud": "infraweave.test/acme", "sub": sub, "iat": now, "nbf": now, "exp": now + 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	jws, err := s.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	out, err := jws.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// trustRunTokens makes role trust is's tokens of the stack infra.
func (f *fixture) trustRunTokens(t *testing.T, is *issuer, role string) {
	t.Helper()
	f.fake.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	arn := f.fake.AddOIDCProvider("222222222222", awsfake.OIDCProvider{URL: is.url, ClientIDs: []string{"infraweave.test/acme"}})
	host := strings.TrimPrefix(is.url, "http://")
	f.fake.AddRole(awsfake.Role{ARN: role, MaxDuration: 12 * time.Hour})
	policy := `{"Statement":[{"Effect":"Allow","Principal":{"Federated":"` + arn + `"},` +
		`"Action":"sts:AssumeRoleWithWebIdentity","Condition":{"StringLike":{"` + host + `:sub":"space:legacy:stack:infra:*"}}}]}`
	if err := f.fake.TrustWebIdentity(role, []byte(policy)); err != nil {
		t.Fatal(err)
	}
}

func runToken(role string) wire.RunSpecCloudAssumption {
	return wire.RunSpecCloudAssumption{
		Integration: "Token", IntegrationId: "01INTEGRATION", AssumeWith: wire.RUNTOKEN, RoleArn: role,
		ExternalId: "acme@01INTEGRATION@infra@write", SessionName: "01RUN@infra@acme", DurationSeconds: 7200,
		Tags: map[string]string{"run": "01RUN"},
	}
}

func TestUnitAssumeWithRunToken(t *testing.T) {
	f := newFixture(t)
	is := newIssuer(t)
	const tokenRole = "arn:aws:iam::222222222222:role/token"
	f.trustRunTokens(t, is, tokenRole)
	// The launcher has no identity of its own: the call is unsigned.
	got, err := f.assumer(nil).Assume(t.Context(), []wire.RunSpecCloudAssumption{runToken(tokenRole)},
		is.sign(t, "space:legacy:stack:infra:run_type:TRACKED:scope:write"))
	if err != nil {
		t.Fatal(err)
	}
	c := f.fake.Calls()[0]
	if c.Action != "AssumeRoleWithWebIdentity" || c.AccessKeyID != "" || c.ExternalID != "" || c.Tags != nil ||
		!c.Verified || c.SessionName != "01RUN@infra@acme" || c.Duration != 2*time.Hour ||
		!maps.Equal(got, f.issued(t)) {
		t.Fatalf("call = %+v, variables %v", c, got)
	}

	_, err = f.assumer(nil).Assume(t.Context(), []wire.RunSpecCloudAssumption{runToken(tokenRole)},
		is.sign(t, "space:legacy:stack:other:run_type:TRACKED:scope:write"))
	if err == nil || !strings.HasSuffix(err.Error(), ": AccessDenied: "+TrustDetail+".") {
		t.Fatalf("another stack's token: err = %v", err)
	}
	_, err = f.assumer(nil).Assume(t.Context(), []wire.RunSpecCloudAssumption{runToken(tokenRole)}, "not.a.jwt")
	if err == nil || !strings.HasSuffix(err.Error(), ": AWS STS failed: InvalidIdentityToken.") {
		t.Fatalf("a malformed token: err = %v", err)
	}
	before := len(f.fake.Calls())
	_, err = f.assumer(nil).Assume(t.Context(), []wire.RunSpecCloudAssumption{runToken(tokenRole)}, "")
	if !errors.Is(err, ErrNoRunToken) || len(f.fake.Calls()) != before {
		t.Fatalf("no token: err = %v", err)
	}
}

// STS's code alone does not say which principal a role's trust refused or
// which claim of a web identity it rejected; its message does, and is kept
// for the worker's log beside a failure whose text stays the same.
func TestUnitARefusedAssumptionKeepsWhatSTSSaid(t *testing.T) {
	f := newFixture(t)
	_, err := f.assumer(static()).Assume(t.Context(), []wire.RunSpecCloudAssumption{worker("acme@x@infra@read")}, "")
	var failed *Failed
	if !errors.As(err, &failed) || !strings.Contains(failed.Detail, "is not authorized to perform: sts:AssumeRole") ||
		!strings.Contains(failed.Detail, workerARN) {
		t.Fatalf("a role that refuses the worker: detail %q of %v", failed.Detail, err)
	}
	if want := "AWS integration Worker could not assume role " + roleARN + ": AccessDenied: " + TrustDetail + "."; err.Error() != want {
		t.Fatalf("err = %q, want %q", err, want)
	}
	const tokenRole = "arn:aws:iam::222222222222:role/token"
	f.trustRunTokens(t, newIssuer(t), tokenRole)
	_, err = f.assumer(nil).Assume(t.Context(), []wire.RunSpecCloudAssumption{runToken(tokenRole)}, "not.a.jwt")
	if !errors.As(err, &failed) || failed.Code != "InvalidIdentityToken" || failed.Detail == "" || strings.Contains(err.Error(), failed.Detail) {
		t.Fatalf("a malformed token: detail %q of %v", failed.Detail, err)
	}
	_, err = f.assumer(nil).Assume(t.Context(), []wire.RunSpecCloudAssumption{runToken(tokenRole)}, "")
	if !errors.As(err, &failed) || failed.Detail != "" {
		t.Fatalf("a failure STS never answered has the detail %q: %v", failed.Detail, err)
	}
}

func TestUnitSTSsMessageIsKeptAsOneBoundedLine(t *testing.T) {
	for in, want := range map[string]string{
		"Incorrect token audience":       "Incorrect token audience",
		"two\nlines\tand\x00 a control":  "two lines and a control",
		strings.Repeat("é", detailLimit): strings.Repeat("é", detailLimit/2),
		"":                               "",
	} {
		if got := stsDetail(&smithy.GenericAPIError{Code: "InvalidIdentityToken", Message: in}); got != want {
			t.Errorf("stsDetail(%q) = %q, want %q", in, got, want)
		}
	}
}
