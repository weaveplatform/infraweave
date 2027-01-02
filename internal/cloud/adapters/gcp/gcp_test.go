package gcp

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"golang.org/x/oauth2"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp/gcpfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
)

const (
	project      = "infraweave-installation"
	providerName = "projects/123456789012/locations/global/workloadIdentityPools/infraweave/providers/server"
	pool         = "//iam.googleapis.com/projects/123456789012/locations/global/workloadIdentityPools/infraweave"
	installation = "infraweave@" + project + ".iam.gserviceaccount.com"
	serverRole   = "arn:aws:iam::444444444444:role/infraweave-server"
	serverMI     = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	entraApp     = "api://infraweave-gcp"
	stackID      = "iw-01jc0000000000000000000000"
	stackEmail   = stackID + "@" + project + ".iam.gserviceaccount.com"
)

var compute = []string{"https://www.googleapis.com/auth/compute"}

// served is a fake Google Cloud: its settings, the transport that trusts it
// and its certificate in PEM.
type served struct {
	s         Settings
	transport http.RoundTripper
	ca        []byte
}

// serve serves gcpfake over TLS for the installation o names, answering
// s pointed at it.
func serve(t *testing.T, o gcpfake.Options, s Settings) (*gcpfake.Fake, served) {
	t.Helper()
	o.Project = project
	f := gcpfake.New(o)
	f.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	s.Project, s.IAMEndpoint, s.IAMCredentialsEndpoint, s.STSEndpoint = project, srv.URL, srv.URL+"/", srv.URL
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	return f, served{s: s, transport: srv.Client().Transport, ca: ca}
}

// gcpHost serves a Google Cloud host's metadata server, whose default
// service account's access token the fake takes as the installation's;
// the client trusts the fake's certificate through cloud.gcp.ca_file
// when ca is set.
func gcpHost(t *testing.T, ca bool) (*gcpfake.Fake, *Client, *identityfake.Fake) {
	t.Helper()
	host := identityfake.New(serverMI, "header", "1")
	hostSrv := host.Start()
	t.Cleanup(hostSrv.Close)
	u, err := url.Parse(hostSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GCE_METADATA_HOST", u.Host)
	f, g := serve(t, gcpfake.Options{Token: host.AccessToken()}, Settings{})
	o := Options{Transport: g.transport}
	if ca {
		g.s.CAFile, o.Transport = filepath.Join(t.TempDir(), "ca.pem"), nil
		if err := os.WriteFile(g.s.CAFile, g.ca, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := New(g.s, o)
	if err != nil {
		t.Fatal(err)
	}
	return f, c, host
}

func TestUnitSettingsRefuseAProviderWithoutAHostIdentity(t *testing.T) {
	aws := Settings{
		Project: project, Identity: IdentityAWS, WorkloadIdentityProvider: providerName, ServiceAccount: installation,
	}
	azure := aws
	azure.Identity, azure.Audience = IdentityAzure, entraApp
	for _, ok := range []Settings{{}, {Identity: IdentityAWS}, {Project: project}, {Project: project, Identity: IdentityDefault}, aws, azure} {
		if err := ok.Validate(); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	with := func(s Settings, change func(*Settings)) Settings {
		change(&s)
		return s
	}
	for name, c := range map[string]struct {
		s    Settings
		want string
	}{
		"a provider with the default identity": {
			Settings{Project: project, WorkloadIdentityProvider: providerName}, "cloud.gcp.workload_identity_provider",
		},
		"a service account with the default identity": {
			Settings{Project: project, Identity: IdentityDefault, ServiceAccount: installation}, "cloud.gcp.service_account",
		},
		"an audience without azure":      {with(aws, func(s *Settings) { s.Audience = entraApp }), "cloud.gcp.audience"},
		"azure without an audience":      {with(azure, func(s *Settings) { s.Audience = "" }), "cloud.gcp.audience"},
		"aws without a provider":         {with(aws, func(s *Settings) { s.WorkloadIdentityProvider = "" }), "cloud.gcp.workload_identity_provider"},
		"a provider's short name":        {with(aws, func(s *Settings) { s.WorkloadIdentityProvider = "server" }), "cloud.gcp.workload_identity_provider"},
		"azure without an account":       {with(azure, func(s *Settings) { s.ServiceAccount = "" }), "cloud.gcp.service_account"},
		"an unknown identity":            {Settings{Identity: "gcp"}, "cloud.gcp.identity"},
		"a project Google Cloud refuses": {Settings{Project: "Infraweave"}, "cloud.gcp.project"},
		"a CA file that is not PEM":      {Settings{Project: project, CAFile: "gcp_test.go"}, "cloud.gcp.ca_file"},
		"a CA file that is not here":     {Settings{Project: project, CAFile: "missing.pem"}, "cloud.gcp.ca_file"},
	} {
		if err := c.s.Validate(); !errors.Is(err, ErrSettings) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if (Settings{Identity: IdentityAWS}).Configured() || !(Settings{Project: project}).Configured() {
		t.Fatal("Configured does not follow the project")
	}
}

func TestUnitSettingsRefuseAnEndpointThatIsNotHTTPS(t *testing.T) {
	for _, s := range []Settings{
		{Project: project, IAMEndpoint: "http://iam.googleapis.com"},
		{Project: project, IAMCredentialsEndpoint: "iamcredentials.googleapis.com"},
		{Project: project, STSEndpoint: "https://"},
		{Project: project, STSEndpoint: "https://sts.googleapis.com/%zz"},
	} {
		if err := s.Validate(); !errors.Is(err, ErrSettings) || !strings.Contains(err.Error(), "is not an https URL") {
			t.Errorf("%+v: %v", s, err)
		}
	}
	// The CA file is what the client trusts Google's endpoints with.
	f, c, _ := gcpHost(t, true)
	if err := c.Delete(t.Context(), stackEmail); err != nil {
		t.Fatal(err)
	}
	if calls := f.Calls(); len(calls) != 1 || calls[0].Status != http.StatusNotFound {
		t.Fatalf("calls %+v", calls)
	}
	if _, err := New(Settings{Project: project, CAFile: "missing.pem"}, Options{}); !errors.Is(err, ErrSettings) {
		t.Fatalf("New with a missing CA file = %v", err)
	}
}

func TestUnitServiceAccountsCreateNamesAnExistingAccount(t *testing.T) {
	f, c, host := gcpHost(t, false)
	ctx := t.Context()
	if err := c.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	first, err := c.Create(ctx, stackID, "infra", "infraweave-acme-01JC0000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	if first.Email != stackEmail || len(first.UniqueID) != 21 {
		t.Fatalf("first = %+v", first)
	}
	again, err := c.Create(ctx, stackID, "infra", "infraweave-acme-01JC0000000000000000000000")
	if want := (integration.ServiceAccount{Email: stackEmail}); err != nil || again != want {
		t.Fatalf("a create of an existing account = %+v, %v", again, err)
	}
	if again, err = c.Get(ctx, stackEmail); err != nil || again != first {
		t.Fatalf("Get = %+v, %v", again, err)
	}
	actions := make([]string, 0, len(f.Calls()))
	for _, call := range f.Calls() {
		actions = append(actions, call.Action+" "+call.ServiceAccount)
	}
	if want := []string{"create " + stackEmail, "create " + stackEmail, "get " + stackEmail}; !slices.Equal(actions, want) {
		t.Fatalf("calls %v", actions)
	}
	created := f.Created()
	if len(created) != 1 || created[0].DisplayName != "infra" || created[0].Description != "infraweave-acme-01JC0000000000000000000000" {
		t.Fatalf("created = %+v", created)
	}
	tok, err := c.Token(ctx, first.Email, compute, time.Hour)
	if err != nil || !strings.HasPrefix(tok.Value, "ya29.sa-") || tok.Expires.IsZero() {
		t.Fatalf("Token = %+v, %v", tok, err)
	}
	last := f.Calls()[len(f.Calls())-1]
	if last.Token != tok.Value || last.Lifetime != "3600s" || !slices.Equal(last.Scopes, compute) {
		t.Fatalf("generateAccessToken = %+v", last)
	}
	// The metadata server issued the installation's token once, for
	// cloud-platform, and the client keeps it.
	if calls := host.Calls(); len(calls) != 1 || calls[0].Audience != cloudPlatform {
		t.Fatalf("metadata calls = %+v", calls)
	}
	// Google Cloud failing the read back fails the create.
	f.FailNext(gcpfake.FaultNone, 0)
	f.Reset()
	f.FailNext(gcpfake.FaultServerError, 2)
	if _, err := c.Create(ctx, stackID, "infra", ""); !errors.As(err, new(*integration.GCPRefused)) {
		t.Fatalf("a failed create = %v", err)
	}
}

func TestUnitDeleteTreatsAMissingAccountAsDeleted(t *testing.T) {
	f, c, _ := gcpHost(t, false)
	ctx := t.Context()
	if _, err := c.Create(ctx, stackID, "infra", ""); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := c.Delete(ctx, stackEmail); err != nil {
			t.Fatal(err)
		}
	}
	calls := f.Calls()
	if len(calls) != 3 || calls[1].Status != http.StatusOK || calls[2].Status != http.StatusNotFound || len(f.Created()) != 0 {
		t.Fatalf("calls %+v", calls)
	}
	f.FailNext(gcpfake.FaultServerError, 1)
	refused, ok := errors.AsType[*integration.GCPRefused](c.Delete(ctx, stackEmail))
	if !ok || refused.Status != http.StatusInternalServerError || refused.Reason != "INTERNAL" {
		t.Fatalf("a failed delete = %v", refused)
	}
}

func TestUnitARefusalNamesTheGCPStatusAndHoldsNoToken(t *testing.T) {
	f, c, host := gcpHost(t, false)
	ctx := t.Context()
	a, err := c.Create(ctx, stackID, "infra", "")
	if err != nil {
		t.Fatal(err)
	}
	issued, err := c.Token(ctx, a.Email, compute, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for fault, want := range map[gcpfake.Fault]struct {
		status int
		reason string
	}{
		gcpfake.FaultDenied:      {http.StatusForbidden, "PERMISSION_DENIED"},
		gcpfake.FaultNotFound:    {http.StatusNotFound, "NOT_FOUND"},
		gcpfake.FaultThrottle:    {http.StatusTooManyRequests, "RESOURCE_EXHAUSTED"},
		gcpfake.FaultServerError: {http.StatusInternalServerError, "INTERNAL"},
	} {
		f.FailNext(fault, 1)
		_, err := c.Token(ctx, a.Email, compute, time.Hour)
		refused, ok := errors.AsType[*integration.GCPRefused](err)
		if !ok || refused.Status != want.status || refused.Reason != want.reason {
			t.Fatalf("fault %d = %v", fault, err)
		}
		for _, tok := range []string{issued.Value, host.AccessToken()} {
			if strings.Contains(err.Error(), tok) || strings.Contains(refused.Detail(), tok) {
				t.Fatalf("fault %d holds a token: %v", fault, err)
			}
		}
	}
	f.FailNext(gcpfake.FaultMalformed, 1)
	if _, err := c.Token(ctx, a.Email, compute, time.Hour); !errors.As(err, new(*integration.GCPRefused)) {
		t.Fatalf("a body that is not JSON = %v", err)
	}
	// The metadata server refusing the installation's own token is a
	// refusal with no answer of Google's, and Ready names the setting.
	_, fresh, host2 := gcpHost(t, false)
	host2.FailNext(identityfake.GCP, 10)
	err = fresh.Ready(ctx)
	if !errors.Is(err, ErrSettings) || !strings.Contains(err.Error(), "cloud.gcp.identity default") {
		t.Fatalf("Ready = %v", err)
	}
	if _, err := fresh.Token(ctx, a.Email, compute, time.Hour); !errors.As(err, new(*integration.GCPRefused)) ||
		strings.Contains(err.Error(), host2.AccessToken()) {
		t.Fatalf("Token without the installation's token = %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()

	// The installation's token is cached here, so a cancelled context and a
	// ready token race; every call refuses. lateDone reports the context as
	// done only after the cached token has been read, which forces both
	// outcomes ready at once.
	if err := c.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	late := lateDone{cancelled}
	for i := range 1000 {
		if err := c.Ready(late); !errors.As(err, new(*integration.GCPRefused)) || !errors.Is(err, context.Canceled) {
			t.Fatalf("Ready in a cancelled context, call %d = %v", i, err)
		}
		if _, err := c.Token(late, a.Email, compute, time.Hour); !errors.As(err, new(*integration.GCPRefused)) {
			t.Fatalf("Token in a cancelled context, call %d = %v", i, err)
		}
	}
}

// awsHost serves STS with outbound identity federation on for the
// server's account, answering the source of a session of serverRole and
// the account's issuer.
func awsHost(t *testing.T) (hostidentity.Source, string) {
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
	return hostidentity.NewAWS(srv.URL, func(o *sts.Options) { o.RetryMaxAttempts = 1 }), issuer
}

// federated is Google Cloud trusting issuer's tokens for audience through the
// installation's provider, whose subject the installation's own service
// account lets impersonate it, and a client of identity.
func federated(t *testing.T, identity, issuer, audience, subject string, o Options) (*gcpfake.Fake, *Client) {
	t.Helper()
	s := Settings{Identity: identity, WorkloadIdentityProvider: providerName, ServiceAccount: installation}
	if identity == IdentityAzure {
		s.Audience = audience
	}
	f, g := serve(t, gcpfake.Options{Account: installation}, s)
	if err := f.AddProvider(gcpfake.Provider{
		Name: providerName, AttributeMapping: map[string]string{"google.subject": "assertion.sub"},
		OIDC: gcpfake.OIDC{IssuerURI: issuer, AllowedAudiences: []string{audience}},
	}); err != nil {
		t.Fatal(err)
	}
	f.AddServiceAccount(installation, gcpfake.Policy{Bindings: []gcpfake.Binding{
		{Role: "roles/iam.workloadIdentityUser", Members: []string{"principal:" + pool + "/subject/" + subject}},
	}})
	o.Transport = g.transport
	c, err := New(g.s, o)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.s.Validate(); err != nil {
		t.Fatal(err)
	}
	return f, c
}

// exchanged checks that f exchanged a verified token of subject and
// impersonated the installation's account before it created the stack's.
func exchanged(t *testing.T, f *gcpfake.Fake, subject string) {
	t.Helper()
	actions := make([]string, 0, len(f.Calls()))
	for _, c := range f.Calls() {
		actions = append(actions, c.Action)
		if c.Action == "token" && (!c.Verified || c.Subject != subject) {
			t.Fatalf("exchange = %+v", c)
		}
		if c.Action == "generateAccessToken" && c.ServiceAccount == installation && c.Subject != subject {
			t.Fatalf("impersonation = %+v", c)
		}
	}
	if want := []string{"token", "generateAccessToken", "create", "generateAccessToken"}; !slices.Equal(actions, want) {
		t.Fatalf("calls %v", actions)
	}
}

func TestUnitAnAWSHostExchangesItsRoleTokenForTheInstallationAccount(t *testing.T) {
	src, issuer := awsHost(t)
	f, c := federated(t, IdentityAWS, issuer, "https:"+iamPrefix+providerName, serverRole, Options{AWS: src})
	ctx := t.Context()
	a, err := c.Create(ctx, stackID, "infra", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Token(ctx, a.Email, compute, time.Hour); err != nil {
		t.Fatal(err)
	}
	exchanged(t, f, serverRole)
	// A provider that trusts another role refuses the exchange, naming
	// STS's status and OAuth error.
	f2, other := federated(t, IdentityAWS, issuer, "https:"+iamPrefix+providerName, "arn:aws:iam::444444444444:role/other",
		Options{AWS: src})
	_, err = other.Create(ctx, stackID, "infra", "")
	refused, ok := errors.AsType[*integration.GCPRefused](err)
	if !ok || refused.Status != http.StatusForbidden || refused.Reason != "PERMISSION_DENIED" || len(f2.Created()) != 0 {
		t.Fatalf("an untrusted role = %v", err)
	}
}

func TestUnitAnAzureHostExchangesItsIdentityTokenForTheInstallationAccount(t *testing.T) {
	host := identityfake.New(serverMI, "header", "1")
	hostSrv := host.Start()
	t.Cleanup(hostSrv.Close)
	for _, k := range []string{"AZURE_FEDERATED_TOKEN_FILE", "AZURE_CLIENT_ID", "MSI_ENDPOINT", "MSI_SECRET"} {
		t.Setenv(k, "")
	}
	t.Setenv("IDENTITY_ENDPOINT", hostSrv.URL+"/azure/msi/token")
	t.Setenv("IDENTITY_HEADER", "header")
	f, c := federated(t, IdentityAzure, host.Issuer(identityfake.Azure), entraApp, serverMI, Options{})
	ctx := t.Context()
	a, err := c.Create(ctx, stackID, "infra", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Token(ctx, a.Email, compute, time.Hour); err != nil {
		t.Fatal(err)
	}
	exchanged(t, f, serverMI)
	if calls := host.Calls(); len(calls) != 1 || calls[0].Audience != entraApp {
		t.Fatalf("managed identity calls = %+v", calls)
	}
	// An audience the provider does not allow refuses the exchange with
	// STS's OAuth error, and the installation creates nothing.
	f2, wrong := federated(t, IdentityAzure, host.Issuer(identityfake.Azure), "api://another", serverMI, Options{})
	c2, err := New(Settings{
		Project: project, Identity: IdentityAzure, WorkloadIdentityProvider: providerName, ServiceAccount: installation,
		Audience: entraApp, IAMEndpoint: wrong.settings.IAMEndpoint, IAMCredentialsEndpoint: wrong.settings.IAMCredentialsEndpoint,
		STSEndpoint: wrong.settings.STSEndpoint,
	}, Options{Transport: transportOf(t, wrong)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c2.Create(ctx, stackID, "infra", "")
	refused, ok := errors.AsType[*integration.GCPRefused](err)
	if !ok || refused.Status != http.StatusBadRequest || refused.Reason != "invalid_grant" || len(f2.Created()) != 0 {
		t.Fatalf("another audience = %v", err)
	}
}

// transportOf is the transport c's calls go through, under its token.
func transportOf(t *testing.T, c *Client) http.RoundTripper {
	t.Helper()
	tr, ok := c.http.Transport.(*oauth2.Transport)
	if !ok {
		t.Fatalf("transport %T", c.http.Transport)
	}
	return tr.Base
}

func TestUnitAHostIdentityThatAnswersNoTokenIsARefusalWithoutAnAnswer(t *testing.T) {
	for _, src := range []hostidentity.Func{
		func(context.Context, string) (string, error) { return "", errors.New("no role") },
		func(context.Context, string) (string, error) { return "", nil },
	} {
		f, c := federated(t, IdentityAWS, "https://issuer.example", "https:"+iamPrefix+providerName, serverRole, Options{AWS: src})
		_, err := c.Create(t.Context(), stackID, "infra", "")
		refused, ok := errors.AsType[*integration.GCPRefused](err)
		if !ok || refused.Status != 0 || refused.Detail() != "Google Cloud did not answer" || !strings.Contains(err.Error(), "the host's identity") {
			t.Fatalf("Create = %v", err)
		}
		if len(f.Calls()) != 0 {
			t.Fatalf("Google Cloud was called: %+v", f.Calls())
		}
	}
}

// lateDone is a cancelled context whose Done channel is only handed out
// after a pause longer than a cached token read, so a goroutine reading the
// cache has finished by the time a caller selects on Done.
type lateDone struct{ context.Context }

func (l lateDone) Done() <-chan struct{} {
	<-time.After(time.Millisecond)
	return l.Context.Done()
}
