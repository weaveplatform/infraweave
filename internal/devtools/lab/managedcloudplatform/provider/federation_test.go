package provider_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

func launcher(cloud string, id *deployment.WorkerIdentity) deployment.WorkerHosting {
	return deployment.WorkerHosting{Provider: cloud, Owner: "iw-lab-owner", Identity: id}
}

// A worker's principal for a target cloud carries what that cloud's
// relying parties trust it by, and a value it lacks is named rather than
// left empty.
func TestUnitAWorkerPrincipalNamesWhatItLacks(t *testing.T) {
	full := &deployment.WorkerIdentity{Provider: "AWS_IAM_ROLE", Issuer: "https://oidc.example.test", Subject: "launcher", AWSPrincipalARN: "arn:aws:iam::000000000000:role/l"}
	gcp := provider.Target{Cloud: provider.CloudGCP, Identifiers: provider.Identifiers{provider.GCPFederationProjectNumberKey: "42"}}
	got, err := provider.WorkerPrincipalOf(launcher("aws", full), gcp)
	want := "https://iam.googleapis.com/projects/42/locations/global/workloadIdentityPools/iwfed-"
	if err != nil || !strings.HasPrefix(got.Audience, want) || !strings.HasSuffix(got.Audience, "/providers/worker-aws") || got.ARN != "" {
		t.Errorf("WorkerPrincipalOf for gcp = %+v, %v", got, err)
	}
	if got.TokenAudience != got.Audience {
		t.Errorf("an aws launcher's token for %q has the audience %q, want the one it asks for", got.Audience, got.TokenAudience)
	}
	got, err = provider.WorkerPrincipalOf(launcher("azure", full), gcp)
	if err != nil || got.Audience != "api://AzureADTokenExchange" || got.TokenAudience != "fb60f99c-7a34-4190-8149-302f77469936" {
		t.Errorf("WorkerPrincipalOf an azure launcher for gcp = %+v, %v; want the URI asked for and the application ID its token carries", got, err)
	}
	got, err = provider.WorkerPrincipalOf(launcher("azure", full), provider.Target{Cloud: provider.CloudAzure})
	if err != nil || got != (provider.TrustedPrincipal{Issuer: full.Issuer, Subject: full.Subject}) {
		t.Errorf("WorkerPrincipalOf for azure = %+v, %v", got, err)
	}
	for _, c := range []struct {
		id     *deployment.WorkerIdentity
		target provider.Target
		names  string
	}{
		{&deployment.WorkerIdentity{Issuer: "https://x.test", Subject: "s"}, provider.Target{Cloud: provider.CloudAWS}, "awsPrincipalArn"},
		{&deployment.WorkerIdentity{AWSPrincipalARN: "arn:aws:iam::000000000000:role/l"}, gcp, "issuer or subject"},
		{&deployment.WorkerIdentity{AWSPrincipalARN: "arn:aws:iam::000000000000:role/l"}, provider.Target{Cloud: provider.CloudAzure}, "issuer or subject"},
	} {
		p, err := provider.WorkerPrincipalOf(launcher("aws", c.id), c.target)
		if !errors.Is(err, provider.ErrNoPrincipal) || !strings.Contains(err.Error(), c.names) || p != (provider.TrustedPrincipal{}) {
			t.Errorf("WorkerPrincipalOf(%+v, %s) = %+v, %v; want ErrNoPrincipal naming %s", c.id, c.target.Cloud, p, err, c.names)
		}
	}
}

// Only aws's relying parties name the server, and only by an ARN the
// deployment carries.
func TestUnitAServerPrincipalIsTheDeploymentsARNForAWSAlone(t *testing.T) {
	d := provider.Deployment{Owner: "iw-lab-owner", ServerPrincipalARN: "arn:aws:iam::000000000000:role/server"}
	if got, err := provider.ServerPrincipalOf(d, provider.CloudAWS); err != nil || got.ARN != d.ServerPrincipalARN {
		t.Errorf("ServerPrincipalOf = %+v, %v", got, err)
	}
	if d.IsZero() || !(provider.Deployment{}).IsZero() {
		t.Error("IsZero does not tell a deployment naming only its server principal from the zero one")
	}
	for _, c := range []struct {
		d      provider.Deployment
		target string
		names  string
	}{
		{provider.Deployment{}, provider.CloudAWS, "no server principal ARN"},
		{d, provider.CloudGCP, "gcp relying parties take no server principal"},
	} {
		if _, err := provider.ServerPrincipalOf(c.d, c.target); !errors.Is(err, provider.ErrNoPrincipal) || !strings.Contains(err.Error(), c.names) {
			t.Errorf("ServerPrincipalOf for %s = %v, want ErrNoPrincipal naming %q", c.target, err, c.names)
		}
	}
}

func TestUnitAWorkerPrincipalWithoutAnIdentityOrForAnUnknownCloudIsRefused(t *testing.T) {
	for _, c := range []struct {
		w      deployment.WorkerHosting
		target string
	}{
		{launcher("gcp", nil), provider.CloudAWS},
		{launcher("gcp", &deployment.WorkerIdentity{Issuer: "https://x.test", Subject: "s"}), "mars"},
	} {
		if _, err := provider.WorkerPrincipalOf(c.w, provider.Target{Cloud: c.target}); !errors.Is(err, provider.ErrNoPrincipal) {
			t.Errorf("WorkerPrincipalOf for %s = %v", c.target, err)
		}
	}
}
