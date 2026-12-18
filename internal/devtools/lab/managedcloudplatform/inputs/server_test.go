package inputs_test

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
)

// Made-up server values of the three clouds' workers-identity roots.
const (
	serverRoleARN   = "arn:aws:iam::123456789012:role/infraweave-workers/iw-workers-server"
	azureRoleARN    = "arn:aws:iam::123456789012:role/infraweave-azure/infraweave-azure-server"
	gcpRoleARN      = "arn:aws:iam::123456789012:role/infraweave-gcp/infraweave-gcp-server"
	issuer          = "https://0a1b2c3d-4e5f.tokens.sts.global.api.aws"
	identityID      = "/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/infraweave-workers-ci-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/infraweave-lab-server"
	identityClient  = "00000000-0000-0000-0000-000000000001"
	identityObject  = "00000000-0000-0000-0000-000000000002"
	tenant          = "00000000-0000-0000-0000-000000000003"
	operatorClient  = "00000000-0000-0000-0000-000000000004"
	platformAccount = "infraweave-workers-platform@fake-main-project.iam.gserviceaccount.com"
	labProject      = "fake-main-project"
	integration     = "fake-integration-project"
	installation    = "infraweave-lab-installation@fake-main-project.iam.gserviceaccount.com"
	awsProvider     = "projects/000000000000/locations/global/workloadIdentityPools/infraweave-lab-servers/providers/aws-server"
	azureProvider   = "projects/000000000000/locations/global/workloadIdentityPools/infraweave-lab-servers/providers/azure-server"
	serverRoleName  = "iw-workers-server"
	malformed       = "is malformed"
)

// serverKeys are each cloud's server_inputs output, as JSON values.
func serverKeys() map[string]map[string]any {
	return map[string]map[string]any{
		inputs.CloudAWS: {
			"serverIdentity": map[string]any{"roleName": serverRoleName, "roleArn": serverRoleARN},
			"serverTrust": map[string]any{
				"roleArns":          map[string]any{"azure": azureRoleARN, "gcp": gcpRoleARN},
				"webIdentityIssuer": issuer,
			},
		},
		inputs.CloudAzure: {
			"serverIdentity": map[string]any{"id": identityID, "clientId": identityClient, "principalId": identityObject},
			"serverTrust":    map[string]any{"tenantId": tenant, "operatorApplicationClientId": operatorClient},
		},
		inputs.CloudGCP: {
			"serverIdentity": map[string]any{"serviceAccount": platformAccount},
			"serverTrust": map[string]any{
				"project":                    labProject,
				"integrationProject":         integration,
				"installationServiceAccount": installation,
				"serverProviders":            map[string]any{"aws": awsProvider, "azure": azureProvider},
			},
		},
	}
}

// withServer is the fixture with cloud's server keys, changed by mutate.
func withServer(t *testing.T, cloud string, mutate func(map[string]any)) map[string]any {
	t.Helper()
	v := fixture(t)
	maps.Copy(v, serverKeys()[cloud])
	if mutate != nil {
		mutate(v)
	}
	return v
}

// clouds are the three clouds' inputs with every server key, less what
// drop names as "<cloud> <key> <field>".
func clouds(t *testing.T, drop ...string) inputs.Clouds {
	t.Helper()
	out := inputs.Clouds{}
	for _, cloud := range []string{inputs.CloudAWS, inputs.CloudAzure, inputs.CloudGCP} {
		v := withServer(t, cloud, func(v map[string]any) {
			for _, d := range drop {
				f := strings.Fields(d)
				if f[0] == cloud {
					delete(obj(v, f[1]), f[2])
				}
			}
		})
		c, err := inputs.Parse(encode(t, v), cloud, true, keys)
		if err != nil {
			t.Fatal(err)
		}
		out[cloud] = c
	}
	return out
}

func TestUnitServerIdentityInputsAreValidatedForForm(t *testing.T) {
	t.Run("each cloud's server_inputs are read", func(t *testing.T) {
		got := clouds(t)
		if s := got[inputs.CloudAWS]; s.ServerIdentity.RoleName != serverRoleName || s.ServerIdentity.RoleARN != serverRoleARN ||
			s.ServerTrust.RoleARNs.Azure != azureRoleARN || s.ServerTrust.RoleARNs.GCP != gcpRoleARN || s.ServerTrust.WebIdentityIssuer != issuer {
			t.Errorf("aws: %+v %+v", s.ServerIdentity, s.ServerTrust)
		}
		if s := got[inputs.CloudAzure]; s.ServerIdentity.ID != identityID || s.ServerIdentity.ClientID != identityClient ||
			s.ServerIdentity.PrincipalID != identityObject || s.ServerTrust.TenantID != tenant || s.ServerTrust.OperatorApplicationClientID != operatorClient {
			t.Errorf("azure: %+v %+v", s.ServerIdentity, s.ServerTrust)
		}
		if s := got[inputs.CloudGCP]; s.ServerIdentity.ServiceAccount != platformAccount || s.ServerTrust.Project != labProject ||
			s.ServerTrust.IntegrationProject != integration || s.ServerTrust.InstallationServiceAccount != installation ||
			s.ServerTrust.ServerProviders.AWS != awsProvider || s.ServerTrust.ServerProviders.Azure != azureProvider {
			t.Errorf("gcp: %+v %+v", s.ServerIdentity, s.ServerTrust)
		}
	})
	t.Run("a null field is absent", func(t *testing.T) {
		v := withServer(t, inputs.CloudAWS, func(v map[string]any) { obj(v, "serverTrust", "roleArns")["azure"] = nil })
		c, err := inputs.Parse(encode(t, v), inputs.CloudAWS, true, keys)
		if err != nil || c.ServerTrust.RoleARNs.Azure != "" || c.ServerTrust.RoleARNs.GCP != gcpRoleARN {
			t.Errorf("Parse = %+v, %v", c.ServerTrust, err)
		}
	})
	refused := map[string]struct {
		cloud  string
		mutate func(map[string]any)
		want   string
	}{
		"a malformed role name": {inputs.CloudAWS, func(v map[string]any) { obj(v, "serverIdentity")["roleName"] = "a role" }, "serverIdentity.roleName " + malformed},
		"a malformed role ARN": {
			inputs.CloudAWS,
			func(v map[string]any) { obj(v, "serverIdentity")["roleArn"] = "arn:aws:iam::12:role/x" },
			"serverIdentity.roleArn " + malformed,
		},
		"another role's ARN":    {inputs.CloudAWS, func(v map[string]any) { obj(v, "serverIdentity")["roleName"] = "iw-workers-other" }, "names another role"},
		"a malformed trust ARN": {inputs.CloudAWS, func(v map[string]any) { obj(v, "serverTrust", "roleArns")["gcp"] = "role/x" }, "serverTrust.roleArns.gcp " + malformed},
		"a malformed issuer": {
			inputs.CloudAWS,
			func(v map[string]any) { obj(v, "serverTrust")["webIdentityIssuer"] = "http://example.com" },
			"serverTrust.webIdentityIssuer " + malformed,
		},
		"a malformed identity ID": {inputs.CloudAzure, func(v map[string]any) { obj(v, "serverIdentity")["id"] = "infraweave-lab-server" }, "serverIdentity.id " + malformed},
		"an uppercase client ID": {
			inputs.CloudAzure,
			func(v map[string]any) { obj(v, "serverIdentity")["clientId"] = "ABCDEF00-0000-0000-0000-000000000001" },
			"serverIdentity.clientId " + malformed,
		},
		"a malformed tenant": {inputs.CloudAzure, func(v map[string]any) { obj(v, "serverTrust")["tenantId"] = "not-a-tenant" }, "serverTrust.tenantId " + malformed},
		"a malformed account": {
			inputs.CloudGCP,
			func(v map[string]any) { obj(v, "serverIdentity")["serviceAccount"] = "platform@example.com" },
			"serverIdentity.serviceAccount " + malformed,
		},
		"a malformed project": {inputs.CloudGCP, func(v map[string]any) { obj(v, "serverTrust")["project"] = "Main" }, "serverTrust.project " + malformed},
		"a malformed integration project": {
			inputs.CloudGCP,
			func(v map[string]any) { obj(v, "serverTrust")["integrationProject"] = "Integration" },
			"serverTrust.integrationProject " + malformed,
		},
		"a malformed installation account": {
			inputs.CloudGCP,
			func(v map[string]any) {
				obj(v, "serverTrust")["installationServiceAccount"] = "installation@example.com"
			},
			"serverTrust.installationServiceAccount " + malformed,
		},
		"a malformed provider": {
			inputs.CloudGCP,
			func(v map[string]any) { obj(v, "serverTrust", "serverProviders")["aws"] = "aws" },
			"serverTrust.serverProviders.aws " + malformed,
		},
		"another cloud's field": {
			inputs.CloudAWS,
			func(v map[string]any) { obj(v, "serverIdentity")["clientId"] = identityClient },
			"serverIdentity.clientId is not a field of serverIdentity",
		},
		"a field of another key": {inputs.CloudGCP, func(v map[string]any) { obj(v, "serverIdentity")["project"] = labProject }, "serverIdentity.project is not a field"},
		"a number": {
			inputs.CloudAzure,
			func(v map[string]any) { obj(v, "serverTrust")["tenantId"] = 3 },
			"serverTrust must be an object of strings: tenantId is not a string",
		},
		"a list":        {inputs.CloudAWS, func(v map[string]any) { v["serverTrust"] = []any{} }, "serverTrust must be an object of strings"},
		"a nested list": {inputs.CloudAWS, func(v map[string]any) { obj(v, "serverTrust")["roleArns"] = []any{azureRoleARN} }, "roleArns is not a string"},
	}
	for name, c := range refused {
		v := withServer(t, c.cloud, c.mutate)
		_, err := inputs.Parse(encode(t, v), c.cloud, true, keys)
		if !errors.Is(err, inputs.ErrInputs) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want ErrInputs saying %q", name, err, c.want)
		}
		for _, secret := range []string{"123456789012", tenant, identityClient, labProject, integration} {
			if err != nil && strings.Contains(err.Error(), secret) {
				t.Errorf("%s: the error prints a value: %v", name, err)
			}
		}
	}
	v := withServer(t, inputs.CloudAWS, nil)
	if _, err := inputs.Parse(encode(t, v), "fixture", true, keys); !errors.Is(err, inputs.ErrInputs) ||
		!strings.Contains(err.Error(), "serverIdentity is for the aws, azure and gcp inputs alone") {
		t.Errorf("a cloud without a server identity: %v", err)
	}
}

func TestUnitTheApplicationOwnerIsTheOperatorApplicationOnEveryHost(t *testing.T) {
	c := clouds(t)
	for _, host := range []string{inputs.CloudAWS, inputs.CloudAzure, inputs.CloudGCP} {
		if got, err := c.ApplicationOwnerClientID(host); err != nil || got != operatorClient {
			t.Errorf("ApplicationOwnerClientID(%s) = %q, %v; want the operator application %q", host, got, err, operatorClient)
		}
		if _, err := clouds(t, "azure serverTrust operatorApplicationClientId").ApplicationOwnerClientID(host); !errors.Is(err, inputs.ErrInputs) ||
			!strings.Contains(err.Error(), "serverTrust.operatorApplicationClientId") {
			t.Errorf("%s without the operator application: %v", host, err)
		}
	}
	// The azure server's own identity owns no application, so the owner
	// needs none of its fields.
	if got, err := clouds(t, "azure serverIdentity clientId").ApplicationOwnerClientID(inputs.CloudAzure); err != nil || got != operatorClient {
		t.Errorf("without the server identity's client ID: %q, %v; want the operator application", got, err)
	}
	if _, err := c.ApplicationOwnerClientID("local-machine"); !errors.Is(err, inputs.ErrInputs) {
		t.Errorf("a hosting environment without a server identity: %v", err)
	}
}

func TestUnitTheServerPrincipalIsTheHostRoleOffAWS(t *testing.T) {
	c := clouds(t)
	for host, want := range map[string]string{inputs.CloudAWS: serverRoleARN, inputs.CloudAzure: azureRoleARN, inputs.CloudGCP: gcpRoleARN} {
		if got, err := c.ServerPrincipalARN(host, inputs.CloudAWS); err != nil || got != want {
			t.Errorf("ServerPrincipalARN(%s, aws) = %q, %v; want %q", host, got, err, want)
		}
	}
	if _, err := c.ServerPrincipalARN(inputs.CloudAWS, inputs.CloudAzure); !errors.Is(err, inputs.ErrInputs) {
		t.Errorf("a principal on azure: %v", err)
	}
	if _, err := c.ServerPrincipalARN("local-machine", inputs.CloudAWS); !errors.Is(err, inputs.ErrInputs) {
		t.Errorf("a hosting environment without a server identity: %v", err)
	}
	for host, drop := range map[string]string{
		inputs.CloudAWS: "aws serverIdentity roleArn", inputs.CloudAzure: "aws serverTrust roleArns", inputs.CloudGCP: "aws serverTrust roleArns",
	} {
		if _, err := clouds(t, drop).ServerPrincipalARN(host, inputs.CloudAWS); !errors.Is(err, inputs.ErrInputs) {
			t.Errorf("%s without %s: %v", host, drop, err)
		}
	}
}

func TestUnitServerComposesEachHostingEnvironmentsRow(t *testing.T) {
	c := clouds(t)
	want := map[string]map[string]any{
		inputs.CloudAWS: {
			"task_role_name": serverRoleName,
			"cloud_identity": map[string]map[string]string{
				"aws":   {"identity": "default"},
				"azure": {"identity": "aws", "tenant_id": tenant, "client_id": operatorClient},
				"gcp":   {"identity": "aws", "project": integration, "workload_identity_provider": awsProvider, "service_account": installation},
			},
		},
		inputs.CloudAzure: {
			"identity_id": identityID,
			"cloud_identity": map[string]map[string]string{
				"aws":   {"identity": "azure", "role_arn": azureRoleARN, "audience": operatorClient},
				"azure": {"identity": "azure", "tenant_id": tenant, "client_id": operatorClient},
				"gcp": {
					"identity": "azure", "project": integration, "workload_identity_provider": azureProvider,
					"service_account": installation, "audience": operatorClient,
				},
			},
		},
		inputs.CloudGCP: {
			"cloud_identity": map[string]map[string]string{
				"aws":   {"identity": "gcp", "role_arn": gcpRoleARN},
				"azure": {"identity": "gcp", "tenant_id": tenant, "client_id": operatorClient},
				"gcp":   {"identity": "default", "project": integration},
			},
		},
	}
	for host, w := range want {
		s, err := c.Server(host)
		if err != nil {
			t.Fatal(err)
		}
		got := s.Variables()
		if !slices.Equal(slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(w))) || got["task_role_name"] != w["task_role_name"] || got["identity_id"] != w["identity_id"] {
			t.Errorf("%s: Variables = %v, want %v", host, got, w)
		}
		gotCloud, _ := got["cloud_identity"].(map[string]map[string]string)
		wantCloud, _ := w["cloud_identity"].(map[string]map[string]string)
		if !maps.EqualFunc(gotCloud, wantCloud, maps.Equal) {
			t.Errorf("%s: cloud_identity = %v, want %v", host, gotCloud, wantCloud)
		}
		if missing, err := c.Missing(host); err != nil || len(missing) != 0 {
			t.Errorf("%s: Missing = %q, %v", host, missing, err)
		}
	}
	t.Run("a section with a value missing is left out and named", func(t *testing.T) {
		partial := clouds(t, "gcp serverTrust serverProviders")
		delete(partial, inputs.CloudAzure)
		s, err := partial.Server(inputs.CloudAWS)
		if err != nil || s.TaskRoleName != serverRoleName || !slices.Equal(slices.Sorted(maps.Keys(s.CloudIdentity)), []string{"aws"}) {
			t.Errorf("Server = %+v, %v; want the role and cloud.aws alone", s, err)
		}
		missing, err := partial.Missing(inputs.CloudAWS)
		if want := []string{"azure: the inputs file", "gcp: serverTrust.serverProviders.aws"}; err != nil || !slices.Equal(missing, want) {
			t.Errorf("Missing = %q, %v; want %q", missing, err, want)
		}
		none, err := inputs.Clouds{}.Server(inputs.CloudGCP)
		if err != nil || len(none.Variables()) != 0 {
			t.Errorf("no inputs: %+v, %v", none, err)
		}
	})
	if _, err := c.Server("local-machine"); !errors.Is(err, inputs.ErrInputs) {
		t.Errorf("Server(local-machine) = %v", err)
	}
	if _, err := c.Missing("local-machine"); !errors.Is(err, inputs.ErrInputs) {
		t.Errorf("Missing(local-machine) = %v", err)
	}
}
