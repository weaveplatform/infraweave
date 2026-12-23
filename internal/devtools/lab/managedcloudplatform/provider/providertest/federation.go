package providertest

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// The run IDs FederationSubject's Arrange stages audit records of: AuditRun and
// OtherRun are asked for, StrayRun is a run nobody asks about.
const (
	AuditRun      = "01JFEDRUN0000000000000000A"
	OtherAuditRun = "01JFEDRUN0000000000000000B"
	StrayAuditRun = "01JFEDRUN0000000000000000C"
)

// AuditSince is the time FederationSubject's AuditRecords are asked from.
var AuditSince = time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)

// FederationSubject is a provider, valid identifiers of a relying party's
// cloud and how to stage that cloud's audit log.
type FederationSubject struct {
	Provider    provider.Provider
	Identifiers provider.Identifiers
	// NoAuditSource is set for a cloud that keeps no audit record, whose
	// AuditRecords is ErrNoAuditSource and which Arrange is never asked
	// to stage.
	NoAuditSource bool
	// Arrange stages one record of each of AuditRun, OtherAuditRun and StrayAuditRun
	// after AuditSince, or, when refused, the cloud refusing to read its
	// log.
	Arrange func(t *testing.T, refused bool)
}

// FederationWorkers are the worker installations the federation contract
// asks the principals of: one of each pool cloud with an identity, and
// one without.
func FederationWorkers() (aws, azure, gcp, none deployment.WorkerHosting) {
	w := func(cloud, provider, issuer string) deployment.WorkerHosting {
		return deployment.WorkerHosting{Provider: cloud, Owner: Owner, Identity: &deployment.WorkerIdentity{
			Provider: provider, Issuer: issuer, Subject: "launcher-" + cloud,
			AWSPrincipalARN: "arn:aws:iam::000000000000:role/launcher-" + cloud,
		}}
	}
	return w("aws", "AWS_IAM_ROLE", "https://oidc.example.test/aws"),
		w("azure", "KUBERNETES_SERVICE_ACCOUNT", "https://cluster.example.test/tenant/cluster/"),
		w("gcp", "GCP_SERVICE_ACCOUNT", "https://accounts.google.com"),
		deployment.WorkerHosting{Provider: "gcp", Owner: Owner}
}

// RunFederation holds s to the credential federation contract: the
// server's principal for aws is the deployment's ARN, and no principal is
// ever empty; each worker's principal is its declared identity, with the
// gcp audience its exchange requests; and AuditRecords returns the staged
// records of the runs asked for alone, ErrUnavailable from a refusing
// cloud, or ErrNoAuditSource from a cloud that keeps none.
func RunFederation(t *testing.T, s FederationSubject) {
	t.Helper()
	ctx := t.Context()
	arn := "arn:aws:iam::000000000000:role/server"
	got, err := s.Provider.ServerPrincipal(ctx, provider.Deployment{Owner: Owner, ServerPrincipalARN: arn}, "aws")
	if err != nil || got != (provider.TrustedPrincipal{ARN: arn}) {
		t.Errorf("ServerPrincipal for aws = %+v, %v", got, err)
	}
	for _, target := range []string{"aws", "azure", "gcp"} {
		d := provider.Deployment{Owner: Owner}
		if _, err := s.Provider.ServerPrincipal(ctx, d, target); !errors.Is(err, provider.ErrNoPrincipal) {
			t.Errorf("ServerPrincipal for %s without an ARN = %v, want ErrNoPrincipal", target, err)
		}
	}
	gcpTarget := provider.Target{Cloud: "gcp", Identifiers: provider.Identifiers{provider.GCPFederationProjectNumberKey: "123456789012"}}
	awsPool, azurePool, gcpPool, none := FederationWorkers()
	for _, w := range []deployment.WorkerHosting{awsPool, azurePool, gcpPool} {
		p, err := s.Provider.WorkerPrincipal(ctx, w, provider.Target{Cloud: "aws"})
		if err != nil || p.ARN != w.Identity.AWSPrincipalARN || p.Subject != w.Identity.Subject {
			t.Errorf("WorkerPrincipal of %s for aws = %+v, %v", w.Provider, p, err)
		}
		p, err = s.Provider.WorkerPrincipal(ctx, w, gcpTarget)
		if err != nil || p.Issuer != w.Identity.Issuer || p.Subject != w.Identity.Subject || p.Audience == "" {
			t.Errorf("WorkerPrincipal of %s for gcp = %+v, %v", w.Provider, p, err)
		}
		if w.Provider == "azure" && p.Audience != provider.AzureLauncherTokenAudience ||
			w.Provider != "azure" && !strings.HasSuffix(p.Audience, "/providers/worker-"+w.Provider) {
			t.Errorf("WorkerPrincipal of %s for gcp has audience %q", w.Provider, p.Audience)
		}
	}
	for _, c := range []struct {
		w      deployment.WorkerHosting
		target provider.Target
		names  string
	}{
		{none, provider.Target{Cloud: "aws"}, "no identity"},
		{gcpPool, provider.Target{Cloud: "gcp"}, provider.GCPFederationProjectNumberKey},
		{gcpPool, provider.Target{Cloud: "mars"}, "mars"},
	} {
		p, err := s.Provider.WorkerPrincipal(ctx, c.w, c.target)
		if !errors.Is(err, provider.ErrNoPrincipal) || !strings.Contains(err.Error(), c.names) || p != (provider.TrustedPrincipal{}) {
			t.Errorf("WorkerPrincipal for %s = %+v, %v; want ErrNoPrincipal naming %s", c.target.Cloud, p, err, c.names)
		}
	}
	if s.NoAuditSource {
		if _, err := s.Provider.AuditRecords(ctx, s.Identifiers, AuditSince, []string{AuditRun}); !errors.Is(err, provider.ErrNoAuditSource) {
			t.Errorf("AuditRecords = %v, want ErrNoAuditSource", err)
		}
		return
	}
	s.Arrange(t, false)
	records, err := s.Provider.AuditRecords(ctx, s.Identifiers, AuditSince, []string{AuditRun, OtherAuditRun})
	if err != nil {
		t.Fatalf("AuditRecords = %v", err)
	}
	var runs []string
	for _, r := range records {
		runs = append(runs, r.Run)
		if r.Event == "" || r.Principal == "" || r.Time.Before(AuditSince) {
			t.Errorf("AuditRecords answered %+v", r)
		}
	}
	if strings.Join(runs, ",") != AuditRun+","+OtherAuditRun {
		t.Errorf("AuditRecords matched runs %v, want %s and %s alone", runs, AuditRun, OtherAuditRun)
	}
	s.Arrange(t, true)
	if _, err := s.Provider.AuditRecords(ctx, s.Identifiers, AuditSince, []string{AuditRun}); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("AuditRecords of a refusing cloud = %v, want ErrUnavailable", err)
	}
}
