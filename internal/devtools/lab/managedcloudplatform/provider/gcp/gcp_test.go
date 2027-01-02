package gcp_test

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	project = "iw-lab-test-project"
	number  = "123456789012"
	where   = "europe-west1"
)

var (
	ids = provider.Identifiers{
		gcp.ProjectIDKey: project, gcp.ProjectNumberKey: number, gcp.LocationKey: where,
	}
	other = provider.Identifiers{
		gcp.ProjectIDKey: "other-main-project", gcp.ProjectNumberKey: "987654321098", gcp.LocationKey: "us-central1",
	}
)

func answer(match string, body any) providertest.Rule {
	raw, _ := json.Marshal(body)
	return providertest.Rule{CLI: "gcloud", Match: strings.Fields(match), Stdout: string(raw)}
}

func refuse(match, stderr string) providertest.Rule {
	return providertest.Rule{CLI: "gcloud", Match: strings.Fields(match), Exit: 1, Stderr: stderr}
}

func adapter(t *testing.T, rules ...providertest.Rule) (*gcp.Provider, *providertest.Recorded) {
	t.Helper()
	rec := providertest.NewRecorded(t, rules...)
	return gcp.New(provider.CLI{Commands: rec}), rec
}

func asset(owner, assetType, name string) map[string]any {
	return map[string]any{
		"name": name, "assetType": assetType, "location": where,
		"labels": map[string]string{
			"io_infraweave_lab_owner": owner, "io_infraweave_lab_expires_at": "2026-12-08t12_00_00z",
			"io_infraweave_lab_workflow-run": "12345",
		},
	}
}

func clusterAsset(owner string) map[string]any {
	return asset(owner, "container.googleapis.com/Cluster", "//container.googleapis.com/projects/"+project+"/locations/"+where+"/clusters/"+owner)
}

func TestUnitProviderContract(t *testing.T) {
	p, rec := adapter(t)
	probe := provider.Resource{Kind: "compute:network", ID: "projects/" + project + "/global/networks/iw-lab-probe", Scope: "global"}
	arrange := func(t *testing.T, scene providertest.Scene) {
		t.Helper()
		switch scene {
		case providertest.IdentityMatches:
			rec.Set(answer("projects describe", map[string]string{"projectNumber": number, "lifecycleState": "ACTIVE"}))
		case providertest.IdentityDiffers:
			rec.Set(answer("projects describe", map[string]string{"projectNumber": "555555555555", "lifecycleState": "ACTIVE"}))
		case providertest.QuotaKnown:
			rec.Set(answer("regions describe", map[string]any{"quotas": []map[string]any{
				{"metric": "SSD_TOTAL_GB", "limit": 100.0, "usage": 1.0},
				{"metric": "CPUS", "limit": 100.0, "usage": 100 - providertest.Headroom},
			}}))
		case providertest.ClusterAbsent:
			rec.Set(refuse("clusters describe", "ERROR: (gcloud.container.clusters.describe) ResponseError: code=404, message=Not found: cluster."))
		case providertest.ClusterNotReady:
			rec.Set(answer("clusters describe", map[string]string{"status": "PROVISIONING"}))
		case providertest.ClusterReady:
			rec.Set(answer("clusters describe", map[string]string{"status": "RUNNING"}))
		case providertest.ClusterUnavailable:
			rec.Set(refuse("clusters describe", "PERMISSION_DENIED"))
		case providertest.OwnedNone:
			rec.Set(rules(answer("search-all-resources", []any{}), empty()...)...)
		case providertest.OwnedSome:
			rec.Set(rules(answer("search-all-resources", []any{clusterAsset(providertest.Owner), clusterAsset(providertest.OtherOwner)}), empty()...)...)
		case providertest.OwnedUnavailable:
			rec.Set(refuse("search-all-resources", "PERMISSION_DENIED"))
		case providertest.PresentYes:
			rec.Set(answer("networks describe", map[string]string{}))
		case providertest.PresentNo:
			rec.Set(refuse("networks describe", "The resource 'x' was not found"))
		case providertest.PresentUnavailable:
			rec.Set(refuse("networks describe", "PERMISSION_DENIED"))
		}
	}
	providertest.Run(t, providertest.Subject{Provider: p, Identifiers: ids, Other: other, Probe: probe, Arrange: arrange})
}

func TestUnitNamesToolsAndKeys(t *testing.T) {
	p := gcp.New(provider.CLI{})
	if p.ID() != "gcp" {
		t.Errorf("ID = %q", p.ID())
	}
	if want := []string{"gcloud", "kubectl", "gke-gcloud-auth-plugin"}; !slices.Equal(p.Tools(), want) {
		t.Errorf("Tools = %v, want %v", p.Tools(), want)
	}
	keys := p.IdentifierKeys()
	zoned := provider.Identifiers{gcp.ProjectIDKey: project, gcp.ProjectNumberKey: number, gcp.LocationKey: where + "-b", gcp.DNSZoneKey: "run-zone"}
	if err := provider.CheckIdentifiers(keys, zoned); err != nil {
		t.Errorf("CheckIdentifiers with a zone and the DNS zone = %v", err)
	}
	for _, bad := range []provider.Identifiers{
		{gcp.ProjectIDKey: "Bad_Project", gcp.ProjectNumberKey: number, gcp.LocationKey: where},
		{gcp.ProjectIDKey: project, gcp.ProjectNumberKey: "12ab", gcp.LocationKey: where},
		{gcp.ProjectIDKey: project, gcp.ProjectNumberKey: number, gcp.LocationKey: "europe"},
	} {
		if err := provider.CheckIdentifiers(keys, bad); !errors.Is(err, provider.ErrIdentifiers) {
			t.Errorf("CheckIdentifiers(%v) = %v", bad, err)
		}
	}
	keys[0].Name = "changed"
	if p.IdentifierKeys()[0].Name != gcp.ProjectIDKey {
		t.Error("IdentifierKeys shares its slice")
	}
}

func TestUnitCredentialsRenewThemselves(t *testing.T) {
	p := gcp.New(provider.CLI{})
	base := []string{"PATH=/bin", "GOOGLE_APPLICATION_CREDENTIALS=/tmp/cred.json"}
	if got := p.Environment(base); !slices.Equal(got, base) {
		t.Errorf("Environment = %v, want it unchanged", got)
	}
	if err := p.Refresh(t.Context()); err != nil {
		t.Errorf("Refresh = %v", err)
	}
}

func TestUnitUnlabelledKindsAreTheKindsGCPCannotLabel(t *testing.T) {
	var p provider.Provider = gcp.New(provider.CLI{})
	u, ok := p.(provider.Unlabelled)
	if !ok {
		t.Fatal("the provider is not a provider.Unlabelled")
	}
	got := u.UnlabelledKinds()
	if !slices.Equal(got, gcp.Unlabelled) {
		t.Errorf("UnlabelledKinds = %v, want %v", got, gcp.Unlabelled)
	}
	got[0] = "changed"
	if u.UnlabelledKinds()[0] == "changed" {
		t.Error("UnlabelledKinds shares its slice")
	}
}

func TestUnitVerifyIdentityFailsClosed(t *testing.T) {
	tests := []struct {
		name  string
		rule  providertest.Rule
		want  error
		unavl bool
	}{
		{"credentials are missing", refuse("projects describe", "no credentials"), provider.ErrUnavailable, true},
		{"another number", answer("projects describe", map[string]string{"projectNumber": "1", "lifecycleState": "ACTIVE"}), gcp.ErrDifferentProject, false},
		{"a project being deleted", answer("projects describe", map[string]string{"projectNumber": number, "lifecycleState": "DELETE_REQUESTED"}), gcp.ErrDifferentProject, false},
		{"an incomplete answer", answer("projects describe", map[string]string{}), gcp.ErrDifferentProject, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, rec := adapter(t, tt.rule)
			err := p.VerifyIdentity(t.Context(), ids)
			if !errors.Is(err, tt.want) {
				t.Fatalf("VerifyIdentity = %v, want %v", err, tt.want)
			}
			if want := []string{"gcloud projects describe " + project + " --format=json"}; !slices.Equal(rec.Commands(), want) {
				t.Errorf("commands = %q, want %q", rec.Commands(), want)
			}
		})
	}
	p, _ := adapter(t)
	if err := p.VerifyIdentity(t.Context(), provider.Identifiers{}); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("VerifyIdentity without identifiers = %v", err)
	}
}

func TestUnitAvailableVCPUsReadsTheRegionOfAZone(t *testing.T) {
	quotas := func(entries ...map[string]any) providertest.Rule {
		return answer("regions describe", map[string]any{"quotas": entries})
	}
	cpus := func(limit, usage float64) map[string]any {
		return map[string]any{"metric": "CPUS", "limit": limit, "usage": usage}
	}
	zoned := provider.Identifiers{gcp.ProjectIDKey: project, gcp.ProjectNumberKey: number, gcp.LocationKey: where + "-b"}
	p, rec := adapter(t, quotas(cpus(24, 8)))
	if got, err := p.AvailableVCPUs(t.Context(), zoned); err != nil || got != 16 {
		t.Fatalf("AvailableVCPUs = %d, %v; want 16", got, err)
	}
	if want := []string{"gcloud compute regions describe " + where + " --project " + project + " --format=json"}; !slices.Equal(rec.Commands(), want) {
		t.Errorf("commands = %q, want %q", rec.Commands(), want)
	}
	p, _ = adapter(t, quotas(cpus(8, 20)))
	if got, err := p.AvailableVCPUs(t.Context(), ids); err != nil || got != 0 {
		t.Errorf("AvailableVCPUs over the limit = %d, %v; want 0", got, err)
	}
	for name, rule := range map[string]providertest.Rule{
		"no CPUS quota":      quotas(map[string]any{"metric": "DISKS_TOTAL_GB", "limit": 1.0, "usage": 0.0}),
		"two CPUS quotas":    quotas(cpus(8, 0), cpus(8, 0)),
		"an enormous quota":  quotas(cpus(1e18, 0)),
		"a refused describe": refuse("regions describe", "PERMISSION_DENIED"),
	} {
		p, _ := adapter(t, rule)
		if _, err := p.AvailableVCPUs(t.Context(), ids); !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("AvailableVCPUs with %s = %v, want ErrUnavailable", name, err)
		}
	}
	p, _ = adapter(t)
	if _, err := p.AvailableVCPUs(t.Context(), provider.Identifiers{}); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("AvailableVCPUs without identifiers = %v", err)
	}
}

func pool(machine string, zones []string, nodes int) map[string]json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"machine_type": machine, "node_locations": zones, "total_max_nodes": nodes})
	return map[string]json.RawMessage{"node_pool": raw}
}

func TestUnitDeclaredVCPUsMultipliesTheMachineTypeByTheMaximumNodes(t *testing.T) {
	p, rec := adapter(t, answer("machine-types describe e2-standard-4", map[string]any{"guestCpus": 4}))
	got, declared, err := p.DeclaredVCPUs(t.Context(), ids, pool("e2-standard-4", []string{"europe-west1-b", "europe-west1-c", "europe-west1-d"}, 6))
	if err != nil || !declared || got != 24 {
		t.Fatalf("DeclaredVCPUs = %d, %t, %v; want 24, true", got, declared, err)
	}
	if want := []string{"gcloud compute machine-types describe e2-standard-4 --zone europe-west1-b --project " + project + " --format=json"}; !slices.Equal(rec.Commands(), want) {
		t.Errorf("commands = %q, want %q", rec.Commands(), want)
	}
	if got, declared, err := p.DeclaredVCPUs(t.Context(), ids, map[string]json.RawMessage{}); got != 0 || declared || err != nil {
		t.Errorf("DeclaredVCPUs without node_pool = %d, %t, %v; want none declared", got, declared, err)
	}
}

func TestUnitDeclaredVCPUsRefusesWhatItCannotRead(t *testing.T) {
	describe := answer("machine-types describe", map[string]any{"guestCpus": 2})
	zones := []string{"europe-west1-b", "europe-west1-c", "europe-west1-d"}
	tests := []struct {
		name    string
		cluster map[string]json.RawMessage
		rule    providertest.Rule
		want    error
	}{
		{"node_pool that is not an object", map[string]json.RawMessage{"node_pool": json.RawMessage(`"x"`)}, describe, gcp.ErrMalformed},
		{"a negative node count", pool("e2-standard-4", zones, -1), describe, gcp.ErrMalformed},
		{"no node location", pool("e2-standard-4", nil, 1), describe, gcp.ErrMalformed},
		{"a malformed machine type", pool("--evil", zones, 1), describe, gcp.ErrMalformed},
		{"a malformed zone", pool("e2-standard-4", []string{"nowhere", zones[1], zones[2]}, 1), describe, gcp.ErrMalformed},
		{"two zones", pool("e2-standard-4", zones[:2], 1), describe, gcp.ErrMalformed},
		{"a zone listed twice", pool("e2-standard-4", []string{zones[0], zones[1], zones[1]}, 1), describe, gcp.ErrMalformed},
		{"a refused describe", pool("e2-standard-4", zones, 1), refuse("machine-types describe", "PERMISSION_DENIED"), provider.ErrUnavailable},
		{"a machine type without CPUs", pool("e2-standard-4", zones, 1), answer("machine-types describe", map[string]any{}), provider.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _ := adapter(t, tt.rule)
			if _, _, err := p.DeclaredVCPUs(t.Context(), ids, tt.cluster); !errors.Is(err, tt.want) {
				t.Errorf("DeclaredVCPUs = %v, want %v", err, tt.want)
			}
		})
	}
	p, _ := adapter(t)
	if _, _, err := p.DeclaredVCPUs(t.Context(), provider.Identifiers{}, pool("e2-standard-4", zones, 1)); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("DeclaredVCPUs without identifiers = %v", err)
	}
}

func TestUnitRunningVCPUsSumsEachInstancesMachineType(t *testing.T) {
	instance := func(machine, zone string) map[string]string {
		return map[string]string{
			"machineType": "https://www.googleapis.com/compute/v1/projects/" + project + "/zones/" + zone + "/machineTypes/" + machine,
			"zone":        "https://www.googleapis.com/compute/v1/projects/" + project + "/zones/" + zone,
		}
	}
	p, rec := adapter(t,
		answer("instances list", []map[string]string{
			instance("e2-standard-4", "europe-west1-b"), instance("e2-standard-4", "europe-west1-b"), instance("e2-medium", "europe-west1-c"),
		}),
		answer("machine-types describe e2-standard-4", map[string]any{"guestCpus": 4}),
		answer("machine-types describe e2-medium", map[string]any{"guestCpus": 2}),
	)
	got, err := p.RunningVCPUs(t.Context(), ids, "iw-lab-abc")
	if err != nil || got != 10 {
		t.Fatalf("RunningVCPUs = %d, %v; want 10", got, err)
	}
	want := []string{
		"gcloud compute instances list --project " + project + " --filter labels.io_infraweave_lab_owner=iw-lab-abc AND status=RUNNING --format=json",
		"gcloud compute machine-types describe e2-standard-4 --zone europe-west1-b --project " + project + " --format=json",
		"gcloud compute machine-types describe e2-medium --zone europe-west1-c --project " + project + " --format=json",
	}
	if !slices.Equal(rec.Commands(), want) {
		t.Errorf("commands = %q, want %q", rec.Commands(), want)
	}
}

func TestUnitRunningVCPUsRefusesWhatItCannotRead(t *testing.T) {
	p, _ := adapter(t)
	if _, err := p.RunningVCPUs(t.Context(), provider.Identifiers{}, "iw-lab-abc"); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("RunningVCPUs without identifiers = %v", err)
	}
	if _, err := p.RunningVCPUs(t.Context(), ids, "x' OR true"); !errors.Is(err, gcp.ErrMalformed) {
		t.Errorf("RunningVCPUs of a malformed owner = %v", err)
	}
	p, _ = adapter(t, refuse("instances list", "PERMISSION_DENIED"))
	if _, err := p.RunningVCPUs(t.Context(), ids, "iw-lab-abc"); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("RunningVCPUs on a refused list = %v", err)
	}
	p, _ = adapter(t, answer("instances list", []map[string]string{{"machineType": ".../machineTypes/e2-medium", "zone": ".../zones/nowhere"}}))
	if _, err := p.RunningVCPUs(t.Context(), ids, "iw-lab-abc"); !errors.Is(err, gcp.ErrMalformed) {
		t.Errorf("RunningVCPUs of an instance in a malformed zone = %v", err)
	}
}

func TestUnitClusterReadsBackByLocationAndProject(t *testing.T) {
	p, rec := adapter(t, answer("clusters describe", map[string]string{"status": "RUNNING"}))
	if got, err := p.Cluster(t.Context(), ids, "run-workers"); err != nil || got != provider.ClusterReady {
		t.Fatalf("Cluster = %s, %v", got, err)
	}
	if want := []string{"gcloud container clusters describe run-workers --location " + where + " --project " + project + " --format=json"}; !slices.Equal(rec.Commands(), want) {
		t.Errorf("commands = %q, want %q", rec.Commands(), want)
	}
	if got, err := p.Cluster(t.Context(), ids, "-bad"); !errors.Is(err, gcp.ErrMalformed) || got != provider.ClusterAbsent {
		t.Errorf("Cluster of a malformed name = %s, %v", got, err)
	}
	if _, err := p.Cluster(t.Context(), provider.Identifiers{}, "run-workers"); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("Cluster without identifiers = %v", err)
	}
	p, _ = adapter(t, providertest.Rule{CLI: "gcloud", Match: []string{"clusters describe"}, Stdout: "not json"})
	if _, err := p.Cluster(t.Context(), ids, "run-workers"); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Cluster on malformed JSON = %v", err)
	}
	p, _ = adapter(t, refuse("clusters describe", "ERROR: NOT_FOUND: cluster"))
	if got, err := p.Cluster(t.Context(), ids, "run-workers"); err != nil || got != provider.ClusterAbsent {
		t.Errorf("Cluster on NOT_FOUND = %s, %v", got, err)
	}
}

func TestUnitClusterIDIsTheGKEResourceName(t *testing.T) {
	p := gcp.New(provider.CLI{})
	if got, want := p.ClusterID(ids, "run-workers"), "projects/"+project+"/locations/"+where+"/clusters/run-workers"; got != want {
		t.Errorf("ClusterID = %q, want %q", got, want)
	}
}

func TestUnitClusterCredentialUsesTheGKEPluginWithoutAStoredToken(t *testing.T) {
	got := gcp.New(provider.CLI{}).ClusterCredential(ids, "run-workers")
	want := kube.Credential{Command: "gke-gcloud-auth-plugin", ProvideClusterInfo: true}
	if got.Command != want.Command || len(got.Args) != 0 || got.ProvideClusterInfo != want.ProvideClusterInfo {
		t.Errorf("ClusterCredential = %+v, want %+v", got, want)
	}
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := kube.WriteKubeconfig(path, kube.Cluster{Endpoint: "https://203.0.113.1", CACertificate: "ca"}, got); err != nil {
		t.Fatalf("WriteKubeconfig = %v", err)
	}
	raw, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Users []struct {
			User map[string]any `json:"user"`
		} `json:"users"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	wantUser := map[string]any{"exec": map[string]any{
		"apiVersion": "client.authentication.k8s.io/v1beta1", "command": "gke-gcloud-auth-plugin", "args": []any{},
		"provideClusterInfo": true, "interactiveMode": "Never",
	}}
	if len(doc.Users) != 1 || !reflect.DeepEqual(doc.Users[0].User, wantUser) {
		t.Errorf("the kubeconfig user = %v, want %v", doc.Users, wantUser)
	}
}

func TestUnitOwnedDropsKMSRecords(t *testing.T) {
	keyRing := asset("iw-lab-abc", "cloudkms.googleapis.com/KeyRing", "//cloudkms.googleapis.com/projects/"+project+"/locations/"+where+"/keyRings/ring")
	key := asset("iw-lab-abc", "cloudkms.googleapis.com/CryptoKey", "//cloudkms.googleapis.com/projects/"+project+"/locations/"+where+"/keyRings/ring/cryptoKeys/key")
	instance := asset("iw-lab-abc", "compute.googleapis.com/Instance", "//compute.googleapis.com/projects/"+project+"/zones/"+where+"-b/instances/node")
	bare := map[string]any{"name": "//storage.googleapis.com/bucket", "assetType": "noslashtype", "location": "global"}
	p, rec := adapter(t, rules(answer("search-all-resources", []any{keyRing, key, instance, bare, clusterAsset("iw-lab-other")}), empty()...)...)
	got, err := p.Owned(t.Context(), ids, "iw-lab-abc")
	if err != nil {
		t.Fatalf("Owned = %v", err)
	}
	want := []provider.Resource{
		{
			Kind: "compute:instance", ID: instance["name"].(string), Scope: where, Owner: "iw-lab-abc",
			ExpiresAt: "2026-12-08T12:00:00Z", WorkflowRun: "12345",
		},
		{Kind: "noslashtype", ID: "//storage.googleapis.com/bucket", Scope: "global", Owner: "iw-lab-abc"},
	}
	if len(got) != len(want) {
		t.Fatalf("Owned = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Owned[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if wantCmd := "gcloud asset search-all-resources --scope=projects/" + project + " --query=labels.io_infraweave_lab_owner=iw-lab-abc --format=json"; rec.Commands()[0] != wantCmd {
		t.Errorf("first command = %q, want %q", rec.Commands()[0], wantCmd)
	}
}

func TestUnitOwnedKeepsAnExpiryOfAnotherFormAsStored(t *testing.T) {
	a := clusterAsset("iw-lab-abc")
	a["labels"].(map[string]string)["io_infraweave_lab_expires_at"] = "tomorrow"
	p, _ := adapter(t, rules(answer("search-all-resources", []any{a}), empty()...)...)
	got, err := p.Owned(t.Context(), ids, "iw-lab-abc")
	if err != nil || len(got) != 1 || got[0].ExpiresAt != "tomorrow" {
		t.Errorf("Owned = %+v, %v", got, err)
	}
}

func TestUnitOwnedRefusesWhatItCannotRead(t *testing.T) {
	p, _ := adapter(t)
	if _, err := p.Owned(t.Context(), provider.Identifiers{}, "iw-lab-abc"); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("Owned without identifiers = %v", err)
	}
	if _, err := p.Owned(t.Context(), ids, "x y"); !errors.Is(err, gcp.ErrMalformed) {
		t.Errorf("Owned of a malformed owner = %v", err)
	}
}

// accounts answers a project's service account listing with emails. A
// service account is read from that listing, every other kind by a
// describe.
func accounts(emails ...string) providertest.Rule {
	listed := make([]map[string]string, 0, len(emails))
	for _, e := range emails {
		listed = append(listed, map[string]string{"email": e})
	}
	return answer("service-accounts list", listed)
}

func TestUnitPresentReadsEachUnlabelledKindByItsID(t *testing.T) {
	base := "projects/" + project
	tests := []struct {
		kind, id string
		command  string
	}{
		{
			"compute:network", base + "/global/networks/run-workers",
			"gcloud compute networks describe run-workers --project " + project + " --format=json",
		},
		{
			"compute:subnetwork", base + "/regions/" + where + "/subnetworks/run-workers",
			"gcloud compute networks subnets describe run-workers --project " + project + " --region " + where + " --format=json",
		},
		{
			"compute:router", base + "/regions/" + where + "/routers/run-workers",
			"gcloud compute routers describe run-workers --project " + project + " --region " + where + " --format=json",
		},
		{
			"container:node-pool", base + "/locations/" + where + "/clusters/run-cluster/nodePools/workers",
			"gcloud container node-pools describe workers --project " + project + " --cluster run-cluster --location " + where + " --format=json",
		},
		{
			"workload-identity-pool", base + "/locations/global/workloadIdentityPools/iwfed-0123456789",
			"gcloud iam workload-identity-pools describe iwfed-0123456789 --location global --project " + project + " --format=json",
		},
		{
			"service-account", base + "/serviceAccounts/iwfed-0123456789-token@" + project + ".iam.gserviceaccount.com",
			"gcloud iam service-accounts list --project " + project + " --format=json",
		},
	}
	if got := make([]string, 0, len(tests)); len(tests) != len(gcp.Unlabelled) {
		t.Fatalf("the sub-tests cover %v, Unlabelled is %v", got, gcp.Unlabelled)
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			if !slices.Contains(gcp.Unlabelled, tt.kind) {
				t.Fatalf("%s is not in Unlabelled", tt.kind)
			}
			r := provider.Resource{Kind: tt.kind, ID: tt.id}
			p, rec := adapter(t, answer("describe", map[string]string{}), accounts(tt.id[strings.LastIndex(tt.id, "/")+1:]))
			if here, err := p.Present(t.Context(), ids, r); err != nil || !here {
				t.Fatalf("Present on a described resource = %t, %v", here, err)
			}
			if want := []string{tt.command}; !slices.Equal(rec.Commands(), want) {
				t.Errorf("commands = %q, want %q", rec.Commands(), want)
			}
			for _, stderr := range []string{
				"ERROR: Could not fetch resource:\n - The resource 'x' was not found",
				"ERROR: ResponseError: code=404, message=Not found: node pool",
				"ERROR: NOT_FOUND",
			} {
				p, _ := adapter(t, refuse("describe", stderr), accounts())
				if here, err := p.Present(t.Context(), ids, r); err != nil || here {
					t.Errorf("Present on %q = %t, %v; want absent", stderr, here, err)
				}
			}
			p, _ = adapter(t, refuse("describe", "PERMISSION_DENIED"), refuse("service-accounts list", "PERMISSION_DENIED"))
			if _, err := p.Present(t.Context(), ids, r); !errors.Is(err, provider.ErrUnavailable) {
				t.Errorf("Present on a refusal = %v, want ErrUnavailable", err)
			}
		})
	}
}

// Google Cloud keeps a deleted workload identity pool for 30 days, and a describe
// answers it then in its DELETED state.
func TestUnitPresentReadsADeletedIdentityPoolAsAbsent(t *testing.T) {
	r := provider.Resource{Kind: "workload-identity-pool", ID: "projects/" + project + "/locations/global/workloadIdentityPools/iwfed-0123456789"}
	for state, want := range map[string]bool{"DELETED": false, "ACTIVE": true} {
		p, _ := adapter(t, answer("workload-identity-pools describe", map[string]string{"name": "x", "state": state}))
		if here, err := p.Present(t.Context(), ids, r); err != nil || here != want {
			t.Errorf("Present of a pool %s = %t, %v; want %t", state, here, err, want)
		}
	}
	p, _ := adapter(t, providertest.Rule{CLI: "gcloud", Match: []string{"workload-identity-pools describe"}, Stdout: "not json"})
	if _, err := p.Present(t.Context(), ids, r); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Present on an unreadable answer = %v, want ErrUnavailable", err)
	}
}

func TestUnitPresentRefusesAnIDItCannotTrust(t *testing.T) {
	base := "projects/" + project
	p, _ := adapter(t)
	for name, r := range map[string]provider.Resource{
		"another project":      {Kind: "compute:network", ID: "projects/another-project/global/networks/n"},
		"a wrong layout":       {Kind: "compute:network", ID: base + "/regions/" + where + "/networks/n"},
		"too few segments":     {Kind: "compute:network", ID: base + "/global"},
		"a flag as a name":     {Kind: "compute:network", ID: base + "/global/networks/--evil"},
		"a malformed region":   {Kind: "compute:router", ID: base + "/regions/Bad Region/routers/r"},
		"not under projects":   {Kind: "compute:network", ID: "folders/" + project + "/global/networks/n"},
		"a malformed pool":     {Kind: "container:node-pool", ID: base + "/locations/" + where + "/clusters/c/nodePools/"},
		"a missing cluster ID": {Kind: "container:node-pool", ID: base + "/locations/" + where + "/clusters//nodePools/p"},
		"a regional identity pool": {
			Kind: "workload-identity-pool", ID: base + "/locations/" + where + "/workloadIdentityPools/iwfed-0123456789",
		},
		"another project's identity pool": {
			Kind: "workload-identity-pool", ID: "projects/another-project/locations/global/workloadIdentityPools/iwfed-0123456789",
		},
		"a flag as an identity pool":  {Kind: "workload-identity-pool", ID: base + "/locations/global/workloadIdentityPools/--evil"},
		"another project's account":   {Kind: "service-account", ID: base + "/serviceAccounts/a-name@another-project.iam.gserviceaccount.com"},
		"an account that is no email": {Kind: "service-account", ID: base + "/serviceAccounts/--evil"},
		"an account of no project":    {Kind: "service-account", ID: "projects/another-project/serviceAccounts/a-name@" + project + ".iam.gserviceaccount.com"},
	} {
		if _, err := p.Present(t.Context(), ids, r); !errors.Is(err, gcp.ErrMalformed) {
			t.Errorf("Present of %s = %v, want ErrMalformed", name, err)
		}
	}
	if here, err := p.Present(t.Context(), ids, provider.Resource{Kind: "compute:instance", ID: "anything"}); err != nil || !here {
		t.Errorf("Present of a kind with no readback = %t, %v; want present", here, err)
	}
	if _, err := p.Present(t.Context(), provider.Identifiers{}, provider.Resource{Kind: "compute:network"}); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("Present without identifiers = %v", err)
	}
}

func TestUnitTerraformNameIsTheCloudID(t *testing.T) {
	p := gcp.New(provider.CLI{})
	if p.TerraformName() != "gcp" || p.ID() != p.TerraformName() {
		t.Errorf("ID = %q, TerraformName = %q; want both gcp", p.ID(), p.TerraformName())
	}
}
