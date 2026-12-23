package fake_test

import (
	"io"
	"os"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
)

var (
	ids   = provider.Identifiers{fake.AccountKey: "run-account-7f3a9c", fake.LocationKey: "north-2"}
	other = provider.Identifiers{fake.AccountKey: "other-account-91c4e"}
)

func labels(owner string) map[string]string {
	return map[string]string{fake.OwnerLabel: owner, fake.ExpiresAtLabel: "2026-12-08T12:00:00Z", fake.WorkflowRunLabel: "4242"}
}

// subject is the fake under the contract: each scene empties the cloud's
// directory and stages what it names.
func subject(t *testing.T) (providertest.Subject, *fake.Provider, *fake.Cloud) {
	t.Helper()
	cloud := &fake.Cloud{Directory: t.TempDir()}
	p := fake.New("fake", cloud)
	probe := provider.Resource{Kind: fake.KindNamespace, ID: p.ClusterID(ids, "probe") + "/namespace/iw-workers"}
	put := func(t *testing.T, r fake.Record) {
		t.Helper()
		if err := cloud.Put(r); err != nil {
			t.Fatal(err)
		}
	}
	clusterID := p.ClusterID(ids, providertest.ClusterName)
	arrange := func(t *testing.T, scene providertest.Scene) {
		t.Helper()
		if err := os.RemoveAll(cloud.Directory); err != nil {
			t.Fatal(err)
		}
		switch scene {
		case providertest.IdentityMatches:
			p.SignIn(ids)
		case providertest.IdentityDiffers:
			p.SignIn(other)
		case providertest.ClusterNotReady:
			put(t, fake.Record{Kind: fake.KindCluster, ID: clusterID, Scope: "region", State: "creating", Labels: labels(providertest.Owner)})
		case providertest.ClusterReady:
			put(t, fake.Record{Kind: fake.KindCluster, ID: clusterID, Scope: "region", State: fake.ClusterReadyState, Labels: labels(providertest.Owner)})
		case providertest.ClusterUnavailable:
			p.Unavailable("Cluster")
		case providertest.OwnedSome:
			put(t, fake.Record{Kind: fake.KindCluster, ID: clusterID, Scope: "region", State: fake.ClusterReadyState, Labels: labels(providertest.Owner)})
			put(t, fake.Record{Kind: fake.KindPlatform, ID: "platform/" + providertest.Owner, Scope: "region", Labels: labels(providertest.Owner)})
			put(t, fake.Record{Kind: fake.KindPlatform, ID: "platform/" + providertest.OtherOwner, Scope: "region", Labels: labels(providertest.OtherOwner)})
			put(t, fake.Record{Kind: fake.KindPlatform, ID: "platform/unlabelled", Scope: "region"})
		case providertest.OwnedUnavailable:
			p.Unavailable("Owned")
		case providertest.PresentYes:
			put(t, fake.Record{Kind: probe.Kind, ID: probe.ID, Scope: "cluster", Labels: labels(providertest.Owner)})
		case providertest.PresentUnavailable:
			p.Unavailable("Present")
		case providertest.QuotaKnown:
			p.VCPUs(providertest.Headroom, 4)
		case providertest.ClusterAbsent, providertest.OwnedNone, providertest.PresentNo:
		}
	}
	return providertest.Subject{Provider: p, Identifiers: ids, Other: other, Probe: probe, Arrange: arrange}, p, cloud
}

func TestUnitFakePassesTheProviderContract(t *testing.T) {
	s, _, _ := subject(t)
	providertest.Run(t, s)
}

func TestUnitFakePassesTheReaperContract(t *testing.T) {
	s, _, _ := subject(t)
	providertest.RunReaper(t, s)
}

func TestUnitCoverageIsFetchedOnceAndThenGone(t *testing.T) {
	_, p, cloud := subject(t)
	owner := providertest.Owner
	if err := cloud.Put(fake.Record{Kind: fake.KindPlatform, ID: "platform/" + owner, Scope: "region", Labels: labels(owner)}); err != nil {
		t.Fatal(err)
	}
	providertest.RunCoverage(t, providertest.CoverageSubject{Provider: p, Deployment: provider.Deployment{Owner: owner, Identifiers: ids}})
}

func TestUnitFakePassesTheServerLogContract(t *testing.T) {
	_, p, cloud := subject(t)
	owner := providertest.Owner
	arrange := func(t *testing.T, refused bool) {
		t.Helper()
		if refused {
			p.Unavailable("ServerLog")
			return
		}
		if err := cloud.Put(fake.Record{Kind: fake.KindPlatform, ID: "platform/" + owner, Scope: "region", Labels: labels(owner)}); err != nil {
			t.Fatal(err)
		}
		lines := providertest.ServerStartLine + "\n" + `{"level":"INFO","msg":"request"}` + "\n" + providertest.OtherServerStartLine + "\n"
		if err := cloud.PutObject(owner, fake.ServerLogKey, []byte(lines)); err != nil {
			t.Fatal(err)
		}
	}
	providertest.RunServerLog(t, providertest.ServerLogSubject{
		Provider: p, Deployment: provider.Deployment{Owner: owner, Identifiers: ids}, Arrange: arrange,
		Whole: func(time.Time) bool { return true },
	})
}

func TestUnitAFakeDeploymentWhoseServersLoggedNothingReadsEmpty(t *testing.T) {
	_, p, cloud := subject(t)
	if err := cloud.Put(fake.Record{Kind: fake.KindPlatform, ID: "platform/quiet", Scope: "region", Labels: labels("quiet")}); err != nil {
		t.Fatal(err)
	}
	r, err := p.ServerLog(t.Context(), provider.Deployment{Owner: "quiet"}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := io.ReadAll(r); err != nil || len(raw) != 0 {
		t.Errorf("ServerLog = %q, %v", raw, err)
	}
}
