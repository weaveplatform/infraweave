package managedcloudplatform

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
)

// serverKeys are made-up server_inputs outputs of the three clouds'
// workers-identity roots.
var serverKeys = map[string]map[string]any{
	"aws": {
		"serverIdentity": map[string]any{"roleName": "iw-workers-server", "roleArn": "arn:aws:iam::123456789012:role/infraweave-workers/iw-workers-server"},
		"serverTrust": map[string]any{"roleArns": map[string]any{
			"azure": "arn:aws:iam::123456789012:role/infraweave-azure/infraweave-azure-server",
			"gcp":   "arn:aws:iam::123456789012:role/infraweave-gcp/infraweave-gcp-server",
		}},
	},
	"azure": {
		"serverIdentity": map[string]any{"clientId": "00000000-0000-0000-0000-000000000001"},
		"serverTrust":    map[string]any{"tenantId": "00000000-0000-0000-0000-000000000003", "operatorApplicationClientId": "00000000-0000-0000-0000-000000000004"},
	},
	"gcp": {
		"serverIdentity": map[string]any{"serviceAccount": "infraweave-workers-platform@fake-main-project.iam.gserviceaccount.com"},
		"serverTrust": map[string]any{
			"project":                    "fake-main-project",
			"integrationProject":         "fake-integration-project",
			"installationServiceAccount": "infraweave-lab-installation@fake-main-project.iam.gserviceaccount.com",
			"serverProviders":            map[string]any{"aws": "projects/000000000000/locations/global/workloadIdentityPools/infraweave-lab-servers/providers/aws-server"},
		},
	},
}

// withServer gives h's aws inputs, and the azure and gcp inputs it adds,
// the server keys.
func (h *hosting) withServer(t *testing.T) {
	t.Helper()
	parse := func(cloud string, hosting bool, extra map[string]any) inputs.Cloud {
		t.Helper()
		v := map[string]any{
			"cloud":   map[string]string{fake.AccountKey: "run-account"},
			"cluster": map[string]any{"cluster": map[string]string{"mode": "create"}},
			"deployment": map[string]any{
				"cluster": map[string]string{"mode": "create"},
				"pools":   []any{map[string]any{"resource_name": "stable", "mode": "Managed", "capacity": 1}},
			},
		}
		maps.Copy(v, extra)
		if hosting {
			v["hosting"] = map[string]any{"zone_name": labZone, "provider_name": "aws"}
		}
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		in, err := inputs.Parse(raw, cloud, hosting, fake.New(cloud, nil).IdentifierKeys())
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	h.inputs = parse("aws", true, serverKeys["aws"])
	h.others = inputs.Clouds{"azure": parse("azure", false, serverKeys["azure"]), "gcp": parse("gcp", false, serverKeys["gcp"])}
}

func TestUnitTheHostingStageReceivesTheServerIdentity(t *testing.T) {
	t.Run("the three clouds' server inputs", func(t *testing.T) {
		h := newHosting(t)
		h.withServer(t)
		if _, err := h.host(t); err != nil {
			t.Fatal(err)
		}
		v, _ := h.variables(t)
		var role string
		if err := json.Unmarshal(v["task_role_name"], &role); err != nil || role != "iw-workers-server" {
			t.Errorf("task_role_name = %s, %v", v["task_role_name"], err)
		}
		if _, ok := v["identity_id"]; ok {
			t.Errorf("an aws hosting stage received identity_id %s", v["identity_id"])
		}
		var got map[string]map[string]string
		if err := json.Unmarshal(v["cloud_identity"], &got); err != nil {
			t.Fatal(err)
		}
		want := map[string]map[string]string{
			"aws":   {"identity": "default"},
			"azure": {"identity": "aws", "tenant_id": "00000000-0000-0000-0000-000000000003", "client_id": "00000000-0000-0000-0000-000000000004"},
			"gcp": {
				"identity": "aws", "project": "fake-integration-project",
				"workload_identity_provider": "projects/000000000000/locations/global/workloadIdentityPools/infraweave-lab-servers/providers/aws-server",
				"service_account":            "infraweave-lab-installation@fake-main-project.iam.gserviceaccount.com",
			},
		}
		if !maps.EqualFunc(got, want, maps.Equal) {
			t.Errorf("cloud_identity = %v\nwant %v", got, want)
		}
	})
	t.Run("no server inputs", func(t *testing.T) {
		h := newHosting(t)
		if _, err := h.host(t); err != nil {
			t.Fatal(err)
		}
		v, _ := h.variables(t)
		for _, name := range []string{"task_role_name", "identity_id", "cloud_identity"} {
			if _, ok := v[name]; ok {
				t.Errorf("a run without server inputs set %s = %s", name, v[name])
			}
		}
	})
}
