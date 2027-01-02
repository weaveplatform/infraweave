package cloud

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/sts"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
)

func TestUnitValidate(t *testing.T) {
	for endpoint, ok := range map[string]bool{
		"": true, "http://127.0.0.1:4566": true, "https://sts.example.com": true,
		"ftp://sts": false, "sts.example.com": false, "http://": false, "http://[::1": false,
	} {
		err := Settings{AWS: aws.Settings{STSEndpoint: endpoint}}.Validate()
		if (err == nil) != ok || (err != nil && !errors.Is(err, ErrConfig)) {
			t.Errorf("%q: err = %v", endpoint, err)
		}
	}
}

func TestUnitMapped(t *testing.T) {
	broken := errors.New("broken")
	if err := mapped(nil); err != nil {
		t.Fatalf("mapped(nil) = %v", err)
	}
	if err := mapped(aws.ErrNoCredentials); !errors.Is(err, integration.ErrUnsupported) {
		t.Fatalf("no credentials = %v", err)
	}
	if r, ok := errors.AsType[*integration.Refused](mapped(&aws.Refused{Code: "AccessDenied", Message: "no"})); !ok ||
		r.Message != "no" {
		t.Fatalf("refused = %v", r)
	}
	if u, ok := errors.AsType[*integration.Upstream](mapped(broken)); !ok || !errors.Is(u, broken) || u.Identity {
		t.Fatalf("upstream = %v", u)
	}
	identity := &aws.IdentityRefused{Role: "arn:aws:iam::111111111111:role/platform", Code: "AccessDenied", Err: broken}
	if u, ok := errors.AsType[*integration.Upstream](mapped(identity)); !ok || !u.Identity || u.Code != "AccessDenied" {
		t.Fatalf("the installation's identity refused = %v", u)
	}
}

func TestUnitValidateIdentity(t *testing.T) {
	t.Setenv("AZURE_CLIENT_ID", "")
	const role = "arn:aws:iam::111111111111:role/infraweave-server"
	azureOK := azure.Settings{
		TenantID: "11111111-2222-3333-4444-555555555555", ClientID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
	}
	for _, c := range []struct {
		name string
		s    Settings
		ok   bool
	}{
		{"the default chains", Settings{AWS: aws.Settings{Identity: "default"}, Azure: azureOK}, true},
		{"Google Cloud for both", Settings{AWS: aws.Settings{Identity: "gcp", RoleARN: role}, Azure: func() azure.Settings {
			s := azureOK
			s.Identity = "gcp"
			return s
		}()}, true},
		{"Google Cloud without a role", Settings{AWS: aws.Settings{Identity: "gcp"}}, false},
		{"a role that is no role's ARN", Settings{AWS: aws.Settings{Identity: "gcp", RoleARN: "arn:aws:iam::1:user/x"}}, false},
		{"a role without Google Cloud", Settings{AWS: aws.Settings{RoleARN: role}}, false},
		{"an unknown AWS identity", Settings{AWS: aws.Settings{Identity: "aws"}}, false},
		{"the Azure host's managed identity for Entra ID", Settings{Azure: func() azure.Settings {
			s := azureOK
			s.Identity = "azure"
			return s
		}()}, true},
		{"an unknown Azure identity", Settings{Azure: func() azure.Settings {
			s := azureOK
			s.Identity = "managed"
			return s
		}()}, false},
	} {
		if err := c.s.Validate(); (err == nil) != c.ok || err != nil && !errors.Is(err, ErrConfig) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// options answers err for every feature.
type options struct{ err error }

func (o options) AllowAccount(context.Context, kernel.OrganizationID, kernel.AccountID, string) error {
	return o.err
}

func TestUnitEnabled(t *testing.T) {
	broken := errors.New("broken")
	org := func(context.Context, kernel.AccountID) (kernel.OrganizationID, error) {
		return kernel.OrganizationID{}, nil
	}
	for _, tc := range []struct {
		err  error
		want bool
		fail bool
	}{
		{nil, true, false},
		{&featuresapi.Refusal{}, false, false},
		{broken, false, true},
	} {
		ok, err := enabled(options{tc.err}, org)(t.Context(), kernel.NewAccountID())
		if ok != tc.want || (err != nil) != tc.fail {
			t.Errorf("%v: enabled = %v, %v", tc.err, ok, err)
		}
	}
	lost := func(context.Context, kernel.AccountID) (kernel.OrganizationID, error) {
		return kernel.OrganizationID{}, broken
	}
	if _, err := enabled(options{}, lost)(t.Context(), kernel.NewAccountID()); !errors.Is(err, broken) {
		t.Fatalf("err = %v", err)
	}
}

func TestUnitNilDomain(t *testing.T) {
	var d *Domain
	if d.API() != (CloudAPI{}) {
		t.Fatal("a nil domain's partial is not the zero partial")
	}
}

// The server's AWS identity the fake knows. SigV4 keys its HMAC with the
// secret, which FIPS 140-only mode refuses under 112 bits, so it is as long
// as a real one.
const (
	serverKey = "AKIASERVER0000000002"
	secret    = "infraweave-assembly-secret-0123456789abcd" //nolint:gosec // a test credential
)

// TestUnitRolesOverSTS assumes a role through the domain's Roles over the
// fake STS: the session tags, region and duration reach STS, and the
// credentials STS issued come back; a refusal maps to *integration.Refused.
func TestUnitRolesOverSTS(t *testing.T) {
	dir := t.TempDir()
	for _, k := range []string{
		"AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_REGION", "AWS_DEFAULT_REGION",
		"AWS_ROLE_ARN", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_CONTAINER_CREDENTIALS_FULL_URI",
		"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_ENDPOINT_URL", "AWS_ENDPOINT_URL_STS",
	} {
		t.Setenv(k, "")
	}
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_ACCESS_KEY_ID", serverKey)
	t.Setenv("AWS_SECRET_ACCESS_KEY", secret)
	f := awsfake.New()
	f.AddCaller(serverKey, "111111111111", "arn:aws:iam::111111111111:user/infraweave")
	const role = "arn:aws:iam::222222222222:role/deploy"
	f.AddRole(awsfake.Role{ARN: role, Trusted: []string{"111111111111"}, ExternalID: "acme@*@web@read"})
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	r := roles{aws.New(aws.Settings{STSEndpoint: srv.URL}, func(o *sts.Options) { o.RetryMaxAttempts = 1 })}

	tags := map[string]string{integration.TagRun: "01JC", integration.TagStack: "web", integration.TagSpace: "app"}
	s, err := r.Assume(t.Context(), integration.Assumption{
		RoleARN: role, ExternalID: "acme@01J@web@read", SessionName: "01JC@web@acme",
		Region: "eu-west-1", Duration: 20 * time.Minute, Tags: tags,
	})
	if err != nil {
		t.Fatal(err)
	}
	calls := f.Calls()
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	c := calls[0]
	if c.Issued.AccessKeyID != s.AccessKeyID || c.Issued.SecretAccessKey != s.SecretAccessKey ||
		c.Issued.SessionToken != s.SessionToken || s.SecretAccessKey == "" {
		t.Fatal("the session is not the credentials STS issued")
	}
	if c.Region != "eu-west-1" || c.Duration != 20*time.Minute || c.SessionName != "01JC@web@acme" ||
		len(c.Tags) != 3 || c.Tags[integration.TagSpace] != "app" {
		t.Fatalf("call = %+v", c)
	}

	_, err = r.Assume(t.Context(), integration.Assumption{RoleARN: role, ExternalID: "acme@01J@web@write", SessionName: "s"})
	if _, ok := errors.AsType[*integration.Refused](err); !ok {
		t.Fatalf("err = %v, want a refusal", err)
	}
}

func TestUnitBackEdges(t *testing.T) {
	d, err := New(Deps{})
	if err != nil {
		t.Fatal(err)
	}
	if d.Credentials() == nil || d.StackCredentials() == nil {
		t.Fatal("the domain answers no back edge")
	}
}

func TestUnitValidateAzure(t *testing.T) {
	t.Setenv("AZURE_CLIENT_ID", "")
	ok := azure.Settings{
		TenantID: "11111111-2222-3333-4444-555555555555", ClientID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
	}
	if err := (Settings{Azure: ok}).Validate(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AZURE_CLIENT_ID", "bbbbbbbb-bbbb-cccc-dddd-eeeeeeeeeeee")
	if err := (Settings{Azure: ok}).Validate(); !errors.Is(err, ErrConfig) || !errors.Is(err, azure.ErrSettings) {
		t.Fatalf("another application in AZURE_CLIENT_ID: %v", err)
	}
}

func TestUnitAzureConfigured(t *testing.T) {
	for _, s := range []Settings{{}, {Azure: azure.Settings{TenantID: "t", ClientID: "c"}}} {
		d, err := New(Deps{Settings: s})
		if err != nil {
			t.Fatal(err)
		}
		if d.AzureSpaceOf() == nil || d.AzureAttachmentSpaceOf() == nil {
			t.Fatal("the domain resolves no Azure subject")
		}
	}
	if count(math.MaxInt32+1) != math.MaxInt32 || count(3) != 3 {
		t.Error("counts are not clamped")
	}
}

func TestUnitRotate(t *testing.T) {
	if got := SealedColumns(); len(got) != 2 || got[0].Table != "azure_integrations" {
		t.Fatalf("sealed columns %+v", got)
	}
	reader := sdkmetric.NewManualReader()
	d, err := New(Deps{Meter: sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")})
	if err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logged, nil))
	tasks := d.Cron(log)
	if len(tasks) != 1 || tasks[0].Kind != Rotate || tasks[0].Every != RotateEvery {
		t.Fatalf("tasks %+v", tasks)
	}
	// Without cloud.azure there is nothing to maintain.
	if err := tasks[0].Handler(t.Context(), queue.Job{}); err != nil || logged.Len() != 0 {
		t.Fatalf("a pass without Azure: %v, %q", err, logged.String())
	}
	d.report(t.Context(), log, []integration.Failing{{
		Integration: integration.AzureIntegration{Account: kernel.NewAccountID(), ID: kernel.NewULID(), Name: "prod"},
		Since:       time.Unix(1_800_000_000, 0), Err: errors.New("graph down"),
	}})
	if !strings.Contains(logged.String(), "name=prod") || !strings.Contains(logged.String(), "graph down") {
		t.Fatalf("logged %q", logged.String())
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	if len(rm.ScopeMetrics) != 1 || rm.ScopeMetrics[0].Metrics[0].Name != FailingMetric {
		t.Fatalf("metrics %+v", rm)
	}
	if sum, ok := rm.ScopeMetrics[0].Metrics[0].Data.(metricdata.Sum[int64]); !ok || sum.DataPoints[0].Value != 1 {
		t.Fatalf("count %+v", rm.ScopeMetrics[0].Metrics[0].Data)
	}
}

// A project whose default identity answers no token stops the server
// before it serves, naming the setting; one that does is the Google Cloud
// identity the service creates integrations with.
func TestUnitAProjectWithoutAGCPIdentityStopsTheServer(t *testing.T) {
	t.Setenv("GCE_METADATA_HOST", "127.0.0.1:1")
	project := Deps{Settings: Settings{GCP: gcp.Settings{Project: "infraweave-installation"}}}
	d, err := New(project)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Ready(t.Context()); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "cloud.gcp.identity default") {
		t.Fatalf("Ready = %v", err)
	}
	if _, err := New(Deps{Settings: Settings{GCP: gcp.Settings{Project: "infraweave-installation", CAFile: "missing.pem"}}}); !errors.Is(err, ErrConfig) {
		t.Fatalf("New with a missing CA file = %v", err)
	}
	host := identityfake.New("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "header", "1")
	srv := host.Start()
	t.Cleanup(srv.Close)
	t.Setenv("GCE_METADATA_HOST", strings.TrimPrefix(srv.URL, "http://"))
	d, err = New(project)
	if err != nil || !d.svc.GCPEnabled() {
		t.Fatalf("New = %v", err)
	}
	if err := d.Ready(t.Context()); err != nil {
		t.Fatalf("Ready = %v", err)
	}
	// A federated identity is not asked before it serves.
	t.Setenv("GCE_METADATA_HOST", "127.0.0.1:1")
	federated, err := New(Deps{Settings: Settings{GCP: gcp.Settings{
		Project: "infraweave-installation", Identity: gcp.IdentityAWS, ServiceAccount: "infraweave@infraweave-installation.iam.gserviceaccount.com",
		WorkloadIdentityProvider: "projects/1/locations/global/workloadIdentityPools/p/providers/aws",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := federated.Ready(t.Context()); err != nil {
		t.Fatalf("Ready with a federated identity = %v", err)
	}
	none, err := New(Deps{})
	if err != nil {
		t.Fatal(err)
	}
	if err := none.Ready(t.Context()); err != nil {
		t.Fatalf("Ready without a project = %v", err)
	}
	if err := (Settings{GCP: gcp.Settings{Project: "Infraweave"}}).Validate(); !errors.Is(err, ErrConfig) {
		t.Fatalf("Validate = %v", err)
	}
}
