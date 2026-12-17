package fake_test

import (
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
)

func TestUnitFakePassesTheFederationContract(t *testing.T) {
	_, p, _ := subject(t)
	arrange := func(_ *testing.T, refused bool) {
		if refused {
			p.Unavailable("AuditRecords")
			return
		}
		at := providertest.AuditSince.Add(time.Minute)
		p.Audit(
			provider.AuditRecord{Run: providertest.AuditRun, Event: "AssumeRoleWithWebIdentity", Principal: "role", Time: at},
			provider.AuditRecord{Run: providertest.StrayAuditRun, Event: "AssumeRole", Principal: "role", Time: at},
			provider.AuditRecord{Run: providertest.OtherAuditRun, Event: "AssumeRole", Principal: "role", Time: at},
			provider.AuditRecord{Run: providertest.AuditRun, Event: "AssumeRole", Principal: "role", Time: providertest.AuditSince.Add(-time.Minute)},
		)
	}
	providertest.RunFederation(t, providertest.FederationSubject{Provider: p, Identifiers: ids, Arrange: arrange})
}

func TestUnitAFakeCloudWithoutAnAuditSourceSaysSo(t *testing.T) {
	_, p, _ := subject(t)
	p.NoAuditSource()
	providertest.RunFederation(t, providertest.FederationSubject{Provider: p, Identifiers: ids, NoAuditSource: true})
}

func TestUnitAFakeCloudCanRefuseThePrincipals(t *testing.T) {
	_, p, _ := subject(t)
	p.Unavailable("ServerPrincipal")
	p.Unavailable("WorkerPrincipal")
	if _, err := p.ServerPrincipal(t.Context(), provider.Deployment{ServerPrincipalARN: "arn:aws:iam::000000000000:role/server"}, "aws"); err == nil {
		t.Error("a refused ServerPrincipal passes")
	}
	w, _, _, _ := providertest.FederationWorkers()
	if _, err := p.WorkerPrincipal(t.Context(), w, provider.Target{Cloud: "aws"}); err == nil {
		t.Error("a refused WorkerPrincipal passes")
	}
}
