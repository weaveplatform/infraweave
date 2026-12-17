package gcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

const (
	ownerA = "iw-lab-aaa"
	ownerB = "iw-lab-bbb"
	zone   = "test-zone"
)

const reaperRole = "test/terraform/cloud/reaper-identity/gcp/main.tf"

var zoned = provider.Identifiers{
	gcp.ProjectIDKey: project, gcp.ProjectNumberKey: number, gcp.LocationKey: where, gcp.DNSZoneKey: zone,
}

func short(owner string) string { return journal.ShortID(owner) }

func assetOf(host, typ, path, owner string) map[string]any {
	a := asset(owner, host+"/"+typ, "//"+host+"/"+path)
	return a
}

// empty answers every listing LabResources makes beyond the asset search
// with nothing.
func empty() []providertest.Rule {
	return []providertest.Rule{
		say("networks list", []any{}), say("subnets list", []any{}), say("routers list", []any{}), say("workload-identity-pools list", []any{}),
		say("service-accounts list", []any{}), say("roles list", []any{}), say("record-sets list", []any{}),
	}
}

func rules(first providertest.Rule, rest ...providertest.Rule) []providertest.Rule {
	return append([]providertest.Rule{first}, rest...)
}

func TestUnitLabResourcesListsLabelledResourcesOfEveryOwner(t *testing.T) {
	t.Parallel()
	kms := asset(ownerA, "cloudkms.googleapis.com/CryptoKey", "//cloudkms.googleapis.com/projects/"+project+"/locations/global/keyRings/r/cryptoKeys/k")
	disk := asset(ownerB, "compute.googleapis.com/Disk", "//compute.googleapis.com/projects/"+project+"/zones/z/disks/d")
	unowned := asset("", "run.googleapis.com/Service", "//run.googleapis.com/projects/"+project+"/locations/"+where+"/services/x")
	p, rec := adapter(t, rules(say("search-all-resources", []any{
		clusterAsset(ownerA),
		assetOf("run.googleapis.com", "Service", "projects/"+project+"/locations/"+where+"/services/web", ownerB),
		assetOf("storage.googleapis.com", "Bucket", "store", ownerB), kms, disk, unowned,
	}), empty()...)...)
	got, err := p.LabResources(t.Context(), zoned)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, r := range got {
		kinds[r.Kind] = r.Owner
	}
	want := map[string]string{
		"container:cluster": ownerA, "cloud-run-service": ownerB, "bucket": ownerB, "compute:disk": ownerB,
	}
	if len(kinds) != len(want) {
		t.Fatalf("LabResources = %+v", got)
	}
	for k, o := range want {
		if kinds[k] != o {
			t.Errorf("kind %s has owner %q, want %q", k, kinds[k], o)
		}
	}
	if got[0].ExpiresAt != "2026-12-08T12:00:00Z" || got[0].WorkflowRun != "12345" {
		t.Errorf("the first resource carries %q and %q", got[0].ExpiresAt, got[0].WorkflowRun)
	}
	if !strings.Contains(rec.Commands()[0], "labels.io_infraweave_lab_owner:*") {
		t.Errorf("the search is %q", rec.Commands()[0])
	}
}

func TestUnitLabResourcesAttributesUnlabelledKindsThroughTheOwnersDerivedNames(t *testing.T) {
	t.Parallel()
	cluster := "iw-workers-" + short(ownerA)
	platform := "iw-platform-" + short(ownerA)[:8]
	p, _ := adapter(t,
		say("search-all-resources", []any{clusterAsset(ownerA)}),
		say("networks list", []map[string]string{{"name": cluster}, {"name": platform}, {"name": "default"}}),
		say("vpc-peerings list --network "+platform, []map[string]string{{"peering": "servicenetworking-googleapis-com"}}),
		say("vpc-peerings list", []any{}),
		say("subnets list", []map[string]string{{"name": cluster, "region": "https://x/regions/" + where}, {"name": "default", "region": where}}),
		say("routers list", []map[string]string{{"name": cluster, "region": "https://x/regions/" + where}}),
		say("workload-identity-pools list", []map[string]string{
			{"name": "projects/" + number + "/locations/global/workloadIdentityPools/iwfed-" + short(ownerA), "state": "ACTIVE"},
			{"name": "projects/" + number + "/locations/global/workloadIdentityPools/infraweave-workers", "state": "ACTIVE"},
		}),
		say("service-accounts list", []map[string]string{
			{"email": platform + "@" + project + ".iam.gserviceaccount.com", "displayName": "infraweave platform " + ownerA},
			{"email": "other@" + project + ".iam.gserviceaccount.com", "displayName": "infraweave platform " + ownerA + "-x"},
		}),
		say("roles list", []map[string]string{
			{"name": "projects/" + project + "/roles/infraweavePlatform_" + short(ownerA)[:8]},
			{"name": "projects/" + project + "/roles/infraweavePlatform_00000000"},
		}),
		say("record-sets list", []map[string]string{
			{"name": "app." + short(ownerA) + ".zone.example.", "type": "A"},
			{"name": "app." + short(ownerA) + ".zone.example.", "type": "NS"},
			{"name": "app.other.zone.example.", "type": "A"},
		}),
	)
	got, err := p.LabResources(t.Context(), zoned)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, r := range got {
		if r.Owner != ownerA {
			t.Errorf("%+v has owner %q", r, r.Owner)
		}
		have[r.Kind+" "+r.ID[strings.LastIndex(r.ID, "/")+1:]] = true
	}
	for _, w := range []string{
		"compute:network " + cluster, "compute:network " + platform, "service-networking-connection " + platform,
		"compute:subnetwork " + cluster, "compute:router " + cluster,
		"service-account " + platform + "@" + project + ".iam.gserviceaccount.com",
		"custom-role infraweavePlatform_" + short(ownerA)[:8], "dns-record app." + short(ownerA) + ".zone.example.",
		"workload-identity-pool iwfed-" + short(ownerA),
	} {
		if !have[w] {
			t.Errorf("LabResources lacks %q; has %v", w, have)
		}
	}
	if len(got) != 10 {
		t.Errorf("LabResources returns %d resources: %+v", len(got), got)
	}
}

func TestUnitLabResourcesLeavesAnUnattributedNetworkWithoutAnOwner(t *testing.T) {
	t.Parallel()
	lost := "iw-workers-0123456789"
	p, rec := adapter(t, rules(say("search-all-resources", []any{}),
		say("networks list", []map[string]string{{"name": lost}}),
		say("subnets list", []any{}), say("routers list", []any{}), say("workload-identity-pools list", []any{}),
		say("service-accounts list", []any{}), say("roles list", []any{}))...)
	got, err := p.LabResources(t.Context(), ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Owner != "" || got[0].Kind != "compute:network" {
		t.Errorf("LabResources = %+v, want the network without an owner", got)
	}
	if err := p.Delete(t.Context(), ids, got[0]); !errors.Is(err, gcp.ErrRefused) {
		t.Errorf("Delete of it = %v, want ErrRefused", err)
	}
	for _, c := range rec.Commands() {
		if strings.Contains(c, " delete") {
			t.Errorf("a delete ran: %s", c)
		}
	}
}

func TestUnitLabResourcesReportsWhatItCannotRead(t *testing.T) {
	t.Parallel()
	for _, fail := range []string{
		"search-all-resources", "networks list", "vpc-peerings list", "subnets list", "routers list",
		"workload-identity-pools list", "service-accounts list", "roles list", "record-sets list",
	} {
		base := []providertest.Rule{
			deny(fail, "PERMISSION_DENIED"),
			say("search-all-resources", []any{clusterAsset(ownerA)}),
			say("networks list", []map[string]string{{"name": "iw-workers-" + short(ownerA)}}),
			say("vpc-peerings list", []map[string]string{{"peering": "x"}}),
		}
		p, _ := adapter(t, append(base, empty()...)...)
		if _, err := p.LabResources(t.Context(), zoned); !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("LabResources with %s denied = %v, want ErrUnavailable", fail, err)
		}
	}
	p := gcp.New(provider.CLI{})
	if _, err := p.LabResources(t.Context(), provider.Identifiers{}); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("LabResources without identifiers = %v", err)
	}
}

func TestUnitDeletionOrderIsTheFixedOrderOfEveryKind(t *testing.T) {
	t.Parallel()
	got := gcp.New(provider.CLI{}).DeletionOrder()
	want := []string{
		"container:cluster", "cloud-run-service", "forwarding-rule", "target-https-proxy", "url-map", "backend-service",
		"network-endpoint-group", "ssl-certificate", "global-address", "sql-instance", "service-networking-connection",
		"secret", "artifact-registry-repository", "bucket", "dns-record", "compute:router", "compute:subnetwork",
		"compute:network", "workload-identity-pool", "service-account", "custom-role",
	}
	if !slices.Equal(got, want) {
		t.Errorf("DeletionOrder = %v", got)
	}
	got[0] = "changed"
	if gcp.New(provider.CLI{}).DeletionOrder()[0] != "container:cluster" {
		t.Error("DeletionOrder shares its slice")
	}
}

func gid(host, path string) string { return "//" + host + "/projects/" + project + "/" + path }

func TestUnitDeleteRunsEachKindsCommand(t *testing.T) {
	t.Parallel()
	cluster := "iw-workers-" + short(ownerA)
	platform := "iw-platform-" + short(ownerA)[:8]
	email := platform + "@" + project + ".iam.gserviceaccount.com"
	tail := " --project " + project + " --quiet"
	cases := []struct {
		kind, id, want string
	}{
		{"container:cluster", gid("container.googleapis.com", "locations/"+where+"/clusters/c1"), "container clusters delete c1 --location " + where + " --async"},
		{"cloud-run-service", gid("run.googleapis.com", "locations/"+where+"/services/web"), "run services delete web --region " + where + " --async"},
		{"forwarding-rule", gid("compute.googleapis.com", "global/forwardingRules/fr"), "compute forwarding-rules delete fr --global"},
		{"target-https-proxy", gid("compute.googleapis.com", "global/targetHttpsProxies/px"), "compute target-https-proxies delete px --global"},
		{"url-map", gid("compute.googleapis.com", "global/urlMaps/um"), "compute url-maps delete um --global"},
		{"backend-service", gid("compute.googleapis.com", "global/backendServices/bs"), "compute backend-services delete bs --global"},
		{"network-endpoint-group", gid("compute.googleapis.com", "regions/"+where+"/networkEndpointGroups/neg"), "compute network-endpoint-groups delete neg --region " + where},
		{"ssl-certificate", gid("compute.googleapis.com", "global/sslCertificates/cert"), "compute ssl-certificates delete cert --global"},
		{"global-address", gid("compute.googleapis.com", "global/addresses/addr"), "compute addresses delete addr --global"},
		{"sql-instance", gid("sqladmin.googleapis.com", "instances/db1"), "sql instances delete db1 --async"},
		{
			"service-networking-connection",
			"projects/" + project + "/global/networks/" + platform,
			"services vpc-peerings delete --network " + platform + " --service servicenetworking.googleapis.com",
		},
		{"secret", gid("secretmanager.googleapis.com", "secrets/Config_1"), "secrets delete Config_1"},
		{"artifact-registry-repository", gid("artifactregistry.googleapis.com", "locations/"+where+"/repositories/ghcr"), "artifacts repositories delete ghcr --location " + where},
		{"bucket", "//storage.googleapis.com/" + project + "-iw-" + short(ownerA)[:8], "storage rm --recursive gs://" + project + "-iw-" + short(ownerA)[:8]},
		{"dns-record", "A/app." + short(ownerA) + ".zone.example.", "dns record-sets delete app." + short(ownerA) + ".zone.example. --type A --zone " + zone},
		{"compute:router", "projects/" + project + "/regions/" + where + "/routers/" + cluster, "compute routers delete " + cluster + " --region " + where},
		{"compute:subnetwork", "projects/" + project + "/regions/" + where + "/subnetworks/" + cluster, "compute networks subnets delete " + cluster + " --region " + where},
		{"compute:network", "projects/" + project + "/global/networks/" + cluster, "compute networks delete " + cluster},
		{
			"workload-identity-pool", "projects/" + project + "/locations/global/workloadIdentityPools/iwfed-" + short(ownerA),
			"iam workload-identity-pools delete iwfed-" + short(ownerA) + " --location global",
		},
		{"service-account", "projects/" + project + "/serviceAccounts/" + email, "iam service-accounts delete " + email},
		{"custom-role", "projects/" + project + "/roles/infraweavePlatform_" + short(ownerA)[:8], "iam roles delete infraweavePlatform_" + short(ownerA)[:8]},
	}
	if len(cases) != len(gcp.New(provider.CLI{}).DeletionOrder()) {
		t.Fatalf("%d table entries for %d kinds", len(cases), len(gcp.New(provider.CLI{}).DeletionOrder()))
	}
	for _, c := range cases {
		p, rec := adapter(t,
			say("service-accounts describe", map[string]string{"displayName": "infraweave platform " + ownerA}),
			deny("describe", "ERROR: The resource 'x' was not found"),
			providertest.Rule{CLI: "gcloud", Match: []string{" delete"}},
			providertest.Rule{CLI: "gcloud", Match: []string{" rm "}},
		)
		p.PollInterval = time.Millisecond
		r := provider.Resource{Kind: c.kind, ID: c.id, Owner: ownerA}
		if err := p.Delete(t.Context(), zoned, r); err != nil {
			t.Errorf("Delete %s = %v", c.kind, err)
			continue
		}
		if !slices.Contains(rec.Commands(), "gcloud "+c.want+tail) {
			t.Errorf("Delete %s ran %q, want %q", c.kind, rec.Commands(), c.want+tail)
		}
	}
}

func TestUnitDeleteWaitsForAClusterUntilItIsAbsent(t *testing.T) {
	t.Parallel()
	id := gid("container.googleapis.com", "locations/"+where+"/clusters/c1")
	p, rec := adapter(t,
		providertest.Rule{CLI: "gcloud", Match: []string{"clusters delete"}},
		say("clusters describe", map[string]string{"status": "STOPPING"}),
	)
	p.PollInterval = time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err := p.Delete(ctx, ids, provider.Resource{Kind: "container:cluster", ID: id, Owner: ownerA})
	if !errors.Is(err, gcp.ErrNotDeleted) {
		t.Errorf("Delete = %v, want ErrNotDeleted", err)
	}
	if n := len(rec.Commands()); n < 3 {
		t.Errorf("%d commands ran, want a delete and several readbacks", n)
	}
	p, _ = adapter(t,
		providertest.Rule{CLI: "gcloud", Match: []string{"clusters delete"}},
		deny("clusters describe", "PERMISSION_DENIED"),
	)
	if err := p.Delete(t.Context(), ids, provider.Resource{Kind: "container:cluster", ID: id, Owner: ownerA}); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Delete with an unreadable cluster = %v, want ErrUnavailable", err)
	}
}

func TestUnitDeleteNeverTouchesKMS(t *testing.T) {
	t.Parallel()
	p, rec := adapter(t)
	for _, kind := range []string{"kms-key-ring", "kms-crypto-key", "cloudkms:cryptokey", "cloudkms:keyring"} {
		r := provider.Resource{Kind: kind, ID: gid("cloudkms.googleapis.com", "locations/global/keyRings/r"), Owner: ownerA}
		if err := p.Delete(t.Context(), ids, r); !errors.Is(err, gcp.ErrDeletionOrder) {
			t.Errorf("Delete of %s = %v, want ErrDeletionOrder", kind, err)
		}
	}
	if len(rec.Commands()) != 0 {
		t.Errorf("commands ran: %v", rec.Commands())
	}
	for _, kind := range p.DeletionOrder() {
		if strings.Contains(kind, "kms") {
			t.Errorf("DeletionOrder holds %s", kind)
		}
	}
	p, _ = adapter(t, rules(say("search-all-resources", []any{
		asset(ownerA, "cloudkms.googleapis.com/CryptoKey", "//cloudkms.googleapis.com/projects/p/locations/global/keyRings/r/cryptoKeys/k"),
		asset(ownerA, "cloudkms.googleapis.com/KeyRing", "//cloudkms.googleapis.com/projects/p/locations/global/keyRings/r"),
	}), empty()...)...)
	got, err := p.LabResources(t.Context(), ids)
	if err != nil || len(got) != 0 {
		t.Errorf("LabResources = %+v, %v, want no KMS resource", got, err)
	}
}

func TestUnitDeleteOfAServiceAccountRequiresTheOwnersMark(t *testing.T) {
	t.Parallel()
	email := "iw-platform-abcdef12@" + project + ".iam.gserviceaccount.com"
	r := provider.Resource{Kind: "service-account", ID: "projects/" + project + "/serviceAccounts/" + email, Owner: ownerA}
	for _, tc := range []struct {
		name, display, desc string
		deleted             bool
	}{
		{"display name", "infraweave platform " + ownerA, "", true},
		{"description", "x", "run of " + ownerA, true},
		{"another owner", "infraweave platform " + ownerB, "", false},
		{"a longer owner", "infraweave platform " + ownerA + "-more", "", false},
		{"no mark", "workers", "", false},
	} {
		p, rec := adapter(t,
			say("service-accounts describe", map[string]string{"displayName": tc.display, "description": tc.desc}),
			providertest.Rule{CLI: "gcloud", Match: []string{"service-accounts delete"}},
		)
		err := p.Delete(t.Context(), ids, r)
		ran := slices.ContainsFunc(rec.Commands(), func(c string) bool { return strings.Contains(c, "service-accounts delete") })
		if tc.deleted && (err != nil || !ran) || !tc.deleted && (!errors.Is(err, gcp.ErrRefused) || ran) {
			t.Errorf("%s: Delete = %v, deleted %v", tc.name, err, ran)
		}
	}
	p, _ := adapter(t, deny("service-accounts describe", "PERMISSION_DENIED"))
	if err := p.Delete(t.Context(), ids, r); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Delete with an unreadable account = %v", err)
	}
	p, rec := adapter(t, deny("service-accounts describe", "NOT_FOUND"))
	if err := p.Delete(t.Context(), ids, r); err != nil || len(rec.Commands()) != 1 {
		t.Errorf("Delete of an absent account = %v after %v", err, rec.Commands())
	}
	for _, bad := range []string{
		"projects/" + project + "/serviceAccounts/x@other-main-project.iam.gserviceaccount.com",
		"projects/" + project + "/serviceAccounts/not-an-email", "projects/other/serviceAccounts/" + email,
	} {
		p, rec := adapter(t)
		if err := p.Delete(t.Context(), ids, provider.Resource{Kind: "service-account", ID: bad, Owner: ownerA}); !errors.Is(err, gcp.ErrRefused) || len(rec.Commands()) != 0 {
			t.Errorf("Delete of %s = %v", bad, err)
		}
	}
}

func TestUnitDeleteRefusesWhatItCannotAttributeToTheProjectAndOwner(t *testing.T) {
	t.Parallel()
	cluster := "iw-workers-" + short(ownerA)
	bad := []provider.Resource{
		{Kind: "compute:network", ID: "projects/" + project + "/global/networks/" + cluster, Owner: ownerB},
		{Kind: "compute:network", ID: "projects/" + project + "/global/networks/default", Owner: ownerA},
		{Kind: "compute:network", ID: "projects/" + project + "/global/networks/" + cluster + "x", Owner: ownerA},
		{Kind: "compute:network", ID: "projects/other/global/networks/" + cluster, Owner: ownerA},
		{Kind: "compute:subnetwork", ID: "projects/" + project + "/regions/" + where + "/subnetworks/default", Owner: ownerA},
		{Kind: "compute:router", ID: "projects/" + project + "/regions/" + where + "/routers/" + cluster + "/x", Owner: ownerA},
		{Kind: "service-networking-connection", ID: "projects/" + project + "/global/networks/default", Owner: ownerA},
		{Kind: "custom-role", ID: "projects/" + project + "/roles/infraweavePlatform_" + short(ownerB)[:8], Owner: ownerA},
		{Kind: "custom-role", ID: "projects/other/roles/infraweavePlatform_" + short(ownerA)[:8], Owner: ownerA},
		{Kind: "dns-record", ID: "A/app.other.zone.example.", Owner: ownerA},
		{Kind: "dns-record", ID: "NS/app." + short(ownerA) + ".zone.example.", Owner: ownerA},
		{Kind: "dns-record", ID: "A-app", Owner: ownerA},
		{Kind: "bucket", ID: "//storage.googleapis.com/-bad", Owner: ownerA},
		{Kind: "bucket", ID: "gs://name", Owner: ownerA},
		{Kind: "cloud-run-service", ID: gid("compute.googleapis.com", "locations/"+where+"/services/web"), Owner: ownerA},
		{Kind: "cloud-run-service", ID: "projects/" + project + "/locations/" + where + "/services/web", Owner: ownerA},
		{Kind: "cloud-run-service", ID: "//run.googleapis.com/projects/other/locations/" + where + "/services/web", Owner: ownerA},
		{Kind: "cloud-run-service", ID: gid("run.googleapis.com", "locations/"+where+"/services/-web"), Owner: ownerA},
		{Kind: "cloud-run-service", ID: gid("run.googleapis.com", "locations/-x/services/web"), Owner: ownerA},
		{Kind: "cloud-run-service", ID: gid("run.googleapis.com", "locations/"+where+"/jobs/web"), Owner: ownerA},
		{Kind: "cloud-run-service", ID: gid("run.googleapis.com", "locations/"+where+"/services/web"), Owner: ""},
		{Kind: "cloud-run-service", ID: gid("run.googleapis.com", "locations/"+where+"/services/web"), Owner: "../x"},
	}
	for _, r := range bad {
		p, rec := adapter(t)
		if err := p.Delete(t.Context(), zoned, r); !errors.Is(err, gcp.ErrRefused) || len(rec.Commands()) != 0 {
			t.Errorf("Delete %+v = %v after %v, want ErrRefused", r, err, rec.Commands())
		}
	}
	p, _ := adapter(t)
	r := provider.Resource{Kind: "dns-record", ID: "A/app." + short(ownerA) + ".zone.example.", Owner: ownerA}
	if err := p.Delete(t.Context(), ids, r); !errors.Is(err, gcp.ErrRefused) {
		t.Errorf("Delete of a record without a DNS zone = %v", err)
	}
	if err := p.Delete(t.Context(), provider.Identifiers{}, r); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("Delete without identifiers = %v", err)
	}
}

func TestUnitDeleteTreatsNotFoundAsDone(t *testing.T) {
	t.Parallel()
	id := gid("compute.googleapis.com", "global/urlMaps/um")
	r := provider.Resource{Kind: "url-map", ID: id, Owner: ownerA}
	for _, stderr := range []string{"ERROR: NOT_FOUND", "The resource 'x' was not found"} {
		p, _ := adapter(t, deny("url-maps delete", stderr))
		if err := p.Delete(t.Context(), ids, r); err != nil {
			t.Errorf("Delete with %q = %v", stderr, err)
		}
	}
	p, _ := adapter(t, deny("url-maps delete", "PERMISSION_DENIED"))
	if err := p.Delete(t.Context(), ids, r); !errors.Is(err, provider.ErrUnavailable) && err == nil {
		t.Errorf("Delete with a denied delete = %v, want an error", err)
	}
}

func TestUnitDeleteCommandsAreCoveredByTheReaperRole(t *testing.T) {
	t.Parallel()
	raw, err := repofiles.Read(t, reaperRole)
	if err != nil {
		t.Fatal(err)
	}
	var code []string
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			code = append(code, line)
		}
	}
	granted := map[string]bool{}
	for _, m := range regexp.MustCompile(`"([a-z]+\.[A-Za-z.]+)"`).FindAllStringSubmatch(strings.Join(code, "\n"), -1) {
		granted[m[1]] = true
	}
	if len(granted) < 20 {
		t.Fatalf("the role's permissions were not read: %v", granted)
	}
	for kind, perms := range gcp.RemoverPermissions() {
		if len(perms) == 0 {
			t.Errorf("%s declares no permission", kind)
		}
		for _, perm := range perms {
			if !granted[perm] {
				t.Errorf("%s needs %s, which the reaper role does not grant", kind, perm)
			}
		}
	}
	for _, perm := range gcp.ListPermissions() {
		if !granted[perm] {
			t.Errorf("LabResources needs %s, which the reaper role does not grant", perm)
		}
	}
}

func TestUnitProviderPassesTheReaperContract(t *testing.T) {
	t.Parallel()
	rec := providertest.NewRecorded(t)
	p := gcp.New(provider.CLI{Commands: rec})
	probe := provider.Resource{
		Kind: "url-map", ID: gid("compute.googleapis.com", "global/urlMaps/iw-lab-probe"), Owner: providertest.Owner,
	}
	arrange := func(t *testing.T, scene providertest.Scene) {
		t.Helper()
		switch scene {
		case providertest.OwnedSome:
			rec.Set(rules(say("search-all-resources", []any{clusterAsset(providertest.Owner), clusterAsset(providertest.OtherOwner)}), empty()...)...)
		case providertest.PresentNo:
			rec.Set(deny("url-maps delete", "NOT_FOUND"))
		}
	}
	providertest.RunReaper(t, providertest.Subject{Provider: p, Identifiers: ids, Other: other, Probe: probe, Arrange: arrange})
}

// say and deny match their argument as one substring of the command line,
// so adjacent words keep a subcommand apart from a flag.
func say(match string, body any) providertest.Rule {
	raw, _ := json.Marshal(body)
	return providertest.Rule{CLI: "gcloud", Match: []string{match}, Stdout: string(raw)}
}

func deny(match, stderr string) providertest.Rule {
	return providertest.Rule{CLI: "gcloud", Match: []string{match}, Exit: 1, Stderr: stderr}
}

func TestUnitOwnedNamesKindsAsDeleteDoesAndAddsTheOwnersDerivedKinds(t *testing.T) {
	t.Parallel()
	cluster := "iw-workers-" + short(ownerA)
	p, _ := adapter(t,
		say("search-all-resources", []any{
			assetOf("run.googleapis.com", "Service", "projects/"+project+"/locations/"+where+"/services/web", ownerA),
		}),
		say("networks list", []map[string]string{{"name": cluster}, {"name": "iw-workers-" + short(ownerB)}}),
		say("vpc-peerings list", []any{}),
		say("subnets list", []any{}), say("routers list", []any{}), say("workload-identity-pools list", []any{}),
		say("service-accounts list", []any{}), say("roles list", []any{}),
	)
	got, err := p.Owned(t.Context(), ids, ownerA)
	if err != nil {
		t.Fatal(err)
	}
	kinds := make([]string, 0, len(got))
	for _, r := range got {
		kinds = append(kinds, r.Kind)
		if r.Owner != ownerA {
			t.Errorf("Owned returns %+v for another owner", r)
		}
	}
	if !slices.Equal(kinds, []string{"cloud-run-service", "compute:network"}) {
		t.Errorf("Owned kinds = %v", kinds)
	}
	for _, k := range kinds {
		if !slices.Contains(p.DeletionOrder(), k) {
			t.Errorf("%s is not in DeletionOrder", k)
		}
	}
}

// federation answers the listings of a project that holds a dead run's
// relying parties, of owner, beside another owner's pool and an
// unattributable one, and the deletes a reap runs.
func federation(owner string) []providertest.Rule {
	bucket := func(key string) map[string]any {
		return assetOf("storage.googleapis.com", "Bucket", owner+"-fed-"+key, owner)
	}
	pool := func(id string) map[string]string {
		return map[string]string{"name": "projects/" + number + "/locations/global/workloadIdentityPools/" + id, "state": "ACTIVE"}
	}
	account := func(key, mark string) map[string]string {
		return map[string]string{"email": "iwfed-" + short(owner) + "-" + key + "@" + project + ".iam.gserviceaccount.com", "displayName": mark}
	}
	return []providertest.Rule{
		say("search-all-resources", []any{bucket("token-impersonated"), bucket("worker")}),
		say("networks list", []any{}), say("subnets list", []any{}), say("routers list", []any{}),
		say("workload-identity-pools list", []map[string]string{
			pool("iwfed-" + short(owner)), pool("iwfed-" + short(ownerB)), pool("iwfed-0123456789"), pool("infraweave-reaper"),
			{"name": "projects/" + number + "/locations/global/workloadIdentityPools/iwfed-" + short(owner) + "x", "state": "DELETED"},
		}),
		say("service-accounts list", []map[string]string{
			account("token", "infraweave federation token "+owner), account("worker", "infraweave federation worker "+owner),
			{"email": "infraweave-lab-reaper@" + project + ".iam.gserviceaccount.com", "displayName": "infraweave cloud resource reaper"},
		}),
		say("roles list", []any{}), say("record-sets list", []any{}),
		say("service-accounts describe iwfed-"+short(owner)+"-token", map[string]string{"displayName": "infraweave federation token " + owner}),
		say("service-accounts describe iwfed-"+short(owner)+"-worker", map[string]string{"displayName": "infraweave federation worker " + owner}),
		{CLI: "gcloud", Match: []string{" delete "}},
		{CLI: "gcloud", Match: []string{"storage rm"}},
	}
}

func TestUnitTheReaperDeletesAnOrphanedFederationPoolAccountsAndBuckets(t *testing.T) {
	t.Parallel()
	p, rec := adapter(t, federation(ownerA)...)
	listed, err := p.LabResources(t.Context(), zoned)
	if err != nil {
		t.Fatal(err)
	}
	poolID := "projects/" + project + "/locations/global/workloadIdentityPools/iwfed-" + short(ownerA)
	email := func(key string) string {
		return "iwfed-" + short(ownerA) + "-" + key + "@" + project + ".iam.gserviceaccount.com"
	}
	var mine []provider.Resource
	unowned := 0
	for _, r := range listed {
		switch r.Owner {
		case ownerA:
			mine = append(mine, provider.Resource{Kind: r.Kind, ID: r.ID, Scope: r.Scope, Owner: r.Owner})
		case "":
			unowned++
		default:
			t.Errorf("%+v names an owner no label does", r)
		}
	}
	want := []provider.Resource{
		{Kind: "bucket", ID: "//storage.googleapis.com/" + ownerA + "-fed-token-impersonated", Scope: where, Owner: ownerA},
		{Kind: "bucket", ID: "//storage.googleapis.com/" + ownerA + "-fed-worker", Scope: where, Owner: ownerA},
		{Kind: "workload-identity-pool", ID: poolID, Scope: "global", Owner: ownerA},
		{Kind: "service-account", ID: "projects/" + project + "/serviceAccounts/" + email("token"), Owner: ownerA},
		{Kind: "service-account", ID: "projects/" + project + "/serviceAccounts/" + email("worker"), Owner: ownerA},
	}
	if !slices.Equal(mine, want) {
		t.Fatalf("the owner's resources = %+v\nwant %+v", mine, want)
	}
	// Another owner's pool and one of no owner are listed without an
	// owner; the reaper pool and a deleted one are not listed.
	if unowned != 2 {
		t.Errorf("%d pools are listed without an owner, want the other owner's and iwfed-0123456789: %+v", unowned, listed)
	}
	listing := len(rec.Commands())
	for _, kind := range p.DeletionOrder() {
		for _, r := range mine {
			if r.Kind == kind {
				if err := p.Delete(t.Context(), zoned, r); err != nil {
					t.Errorf("Delete(%s) = %v", r.ID, err)
				}
			}
		}
	}
	tail := " --project " + project + " --quiet"
	wantCommands := []string{
		"gcloud storage rm --recursive gs://" + ownerA + "-fed-token-impersonated" + tail,
		"gcloud storage rm --recursive gs://" + ownerA + "-fed-worker" + tail,
		"gcloud iam workload-identity-pools delete iwfed-" + short(ownerA) + " --location global" + tail,
		"gcloud iam service-accounts describe " + email("token") + " --project " + project + " --format=json",
		"gcloud iam service-accounts delete " + email("token") + tail,
		"gcloud iam service-accounts describe " + email("worker") + " --project " + project + " --format=json",
		"gcloud iam service-accounts delete " + email("worker") + tail,
	}
	if got := rec.Commands()[listing:]; !slices.Equal(got, wantCommands) {
		t.Errorf("the reap's commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(wantCommands, "\n"))
	}
}

func TestUnitTheReaperNeverDeletesAFederationKindOfAnotherOwner(t *testing.T) {
	t.Parallel()
	pool := func(id string) string { return "projects/" + project + "/locations/global/workloadIdentityPools/" + id }
	email := func(owner, key string) string {
		return "projects/" + project + "/serviceAccounts/iwfed-" + short(owner) + "-" + key + "@" + project + ".iam.gserviceaccount.com"
	}
	t.Run("a pool that is not the owner's is refused before any command", func(t *testing.T) {
		t.Parallel()
		for _, r := range []provider.Resource{
			{Kind: "workload-identity-pool", ID: pool("iwfed-" + short(ownerB)), Owner: ownerA},
			{Kind: "workload-identity-pool", ID: pool("iwfed-" + short(ownerA) + "x"), Owner: ownerA},
			{Kind: "workload-identity-pool", ID: pool("infraweave-reaper"), Owner: ownerA},
			{Kind: "workload-identity-pool", ID: pool("iwfed-" + short(ownerA)), Owner: ""},
			{Kind: "workload-identity-pool", ID: "projects/other/locations/global/workloadIdentityPools/iwfed-" + short(ownerA), Owner: ownerA},
			{Kind: "workload-identity-pool", ID: "projects/" + project + "/locations/" + where + "/workloadIdentityPools/iwfed-" + short(ownerA), Owner: ownerA},
		} {
			p, rec := adapter(t)
			if err := p.Delete(t.Context(), zoned, r); !errors.Is(err, gcp.ErrRefused) || len(rec.Commands()) != 0 {
				t.Errorf("Delete(%+v) = %v after %q, want ErrRefused and no command", r, err, rec.Commands())
			}
		}
	})
	t.Run("an account of another owner's mark is refused", func(t *testing.T) {
		t.Parallel()
		p, rec := adapter(t, say("service-accounts describe", map[string]string{"displayName": "infraweave federation token " + ownerB}))
		err := p.Delete(t.Context(), zoned, provider.Resource{Kind: "service-account", ID: email(ownerA, "token"), Owner: ownerA})
		if !errors.Is(err, gcp.ErrRefused) || slices.ContainsFunc(rec.Commands(), func(c string) bool { return strings.Contains(c, " delete ") }) {
			t.Errorf("Delete = %v after %q, want ErrRefused and no delete", err, rec.Commands())
		}
	})
	t.Run("another owner's relying parties are not listed as the owner's", func(t *testing.T) {
		t.Parallel()
		p, _ := adapter(t, federation(ownerB)...)
		got, err := p.Owned(t.Context(), zoned, ownerA)
		if err != nil || len(got) != 0 {
			t.Errorf("Owned(%s) = %+v, %v; want nothing of %s's", ownerA, got, err, ownerB)
		}
	})
	t.Run("an account that lost its mark is listed and refused", func(t *testing.T) {
		t.Parallel()
		p, _ := adapter(t,
			say("search-all-resources", []any{assetOf("storage.googleapis.com", "Bucket", ownerA+"-fed-worker", ownerA)}),
			say("networks list", []any{}), say("subnets list", []any{}), say("routers list", []any{}),
			say("workload-identity-pools list", []any{}),
			say("service-accounts list", []map[string]string{{"email": "iwfed-" + short(ownerA) + "-token@" + project + ".iam.gserviceaccount.com"}}),
			say("roles list", []any{}), say("record-sets list", []any{}),
			say("service-accounts describe", map[string]string{"displayName": "renamed"}),
		)
		listed, err := p.LabResources(t.Context(), zoned)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(listed, func(r provider.Resource) bool { return r.Kind == "service-account" })
		if i < 0 || listed[i].Owner != ownerA || listed[i].ID != email(ownerA, "token") {
			t.Fatalf("LabResources = %+v, want the account listed for %s", listed, ownerA)
		}
		if err := p.Delete(t.Context(), zoned, listed[i]); !errors.Is(err, gcp.ErrRefused) {
			t.Errorf("Delete of an account without the owner's mark = %v, want ErrRefused", err)
		}
	})
}
