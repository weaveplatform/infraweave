package managedcloudplatform

import (
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// Made-up launcher values of the three clouds' workers-identity roots.
const (
	testLauncherRole    = "arn:aws:iam::123456789012:role/infraweave-launcher/iw-workers-launcher"
	testAzureHostRole   = "arn:aws:iam::123456789012:role/infraweave-azure/infraweave-azure-launcher"
	testGCPHostRole     = "arn:aws:iam::123456789012:role/infraweave-gcp/infraweave-gcp-launcher"
	testIssuer          = "https://0a1b2c3d-4e5f.tokens.sts.global.api.aws"
	testLauncherID      = "/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/infraweave-workers-ci-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/infraweave-lab-launcher"
	testLauncherClient  = "00000000-0000-0000-0000-000000000005"
	testLauncherObject  = "00000000-0000-0000-0000-000000000006"
	testOperatorClient  = "00000000-0000-0000-0000-000000000004"
	testLauncherAccount = "infraweave-lab-launcher@fake-lab-project.iam.gserviceaccount.com"
	testLauncherUnique  = "100000000000000000002"
)

// withLauncherInputs gives each cloud's inputs the keys its
// workers-identity root's launcher_inputs and server_inputs print that a
// launcher identity reads, less those drop names as "<cloud> <key>".
func withLauncherInputs(drop ...string) attachmentOption {
	return func(cloud string, v map[string]any) {
		switch cloud {
		case "aws":
			v["launcherIdentity"] = map[string]any{
				"roleArn": testLauncherRole, "hostRoleArns": map[string]any{"azure": testAzureHostRole, "gcp": testGCPHostRole},
			}
			v["serverTrust"] = map[string]any{"webIdentityIssuer": testIssuer}
		case "azure":
			v["launcherIdentity"] = map[string]any{"id": testLauncherID, "clientId": testLauncherClient, "principalId": testLauncherObject}
			v["serverTrust"] = map[string]any{"operatorApplicationClientId": testOperatorClient}
		case "gcp":
			v["launcherIdentity"] = map[string]any{"serviceAccount": testLauncherAccount, "uniqueId": testLauncherUnique}
		}
		for _, d := range drop {
			if f := strings.Fields(d); f[0] == cloud {
				delete(v, f[1])
			}
		}
	}
}

func TestUnitAttachRecordsEachPoolsLauncherIdentity(t *testing.T) {
	a := newAttachment(t, withLauncherInputs())
	if err := a.attach(t); err != nil {
		t.Fatal(err)
	}
	wantLauncher := map[string]map[string]string{
		"aws": {"role_arn": testLauncherRole, "web_identity_issuer": testIssuer},
		"azure": {
			"identity_id": testLauncherID, "client_id": testLauncherClient, "principal_id": testLauncherObject,
			"aws_role_arn": testAzureHostRole, "aws_audience": testOperatorClient,
		},
		"gcp": {"service_account": testLauncherAccount, "unique_id": testLauncherUnique, "aws_role_arn": testGCPHostRole},
	}
	wantIdentity := map[string]deployment.WorkerIdentity{
		"aws": {Provider: "AWS_IAM_ROLE", Issuer: testIssuer, Subject: testLauncherRole, AWSPrincipalARN: testLauncherRole},
		"azure": {
			Provider:        "KUBERNETES_SERVICE_ACCOUNT",
			Issuer:          "https://oidc.example.test/fake/",
			Subject:         "system:serviceaccount:iw-workers:workers-worker-controller",
			AWSPrincipalARN: testAzureHostRole,
		},
		"gcp": {Provider: "GCP_SERVICE_ACCOUNT", Issuer: "https://accounts.google.com", Subject: testLauncherUnique, AWSPrincipalARN: testGCPHostRole},
	}
	d, _ := a.journal(t)
	for cloud, want := range wantIdentity {
		var launcher map[string]string
		if err := json.Unmarshal(a.variables(t, cloud, capabilityprofile.RootWorkerPoolDeployment)["launcher"], &launcher); err != nil ||
			!maps.Equal(launcher, wantLauncher[cloud]) {
			t.Errorf("%s's deployment was given the launcher %v, %v; want %v", cloud, launcher, err, wantLauncher[cloud])
		}
		var got HostingRecord
		if err := json.Unmarshal(d.Clouds[cloud].Hosting, &got); err != nil || got.Identity == nil || *got.Identity != want {
			t.Errorf("%s's journalled hosting = %s, %v; want the identity %+v", cloud, d.Clouds[cloud].Hosting, err, want)
		}
	}

	// The manifest carries each journalled identity in its workers entry.
	f := newManifestFixture(t)
	for _, w := range f.attach(t).Workers {
		if w.Identity == nil || w.Identity.Provider != launcherProviders[w.Provider] || w.Identity.Subject != "launcher-"+w.Provider {
			t.Errorf("the %s workers entry declares %+v", w.Provider, w.Identity)
		}
	}
}

func TestUnitAttachGivesALauncherWithoutAnIdentityNone(t *testing.T) {
	// The azure launcher lacks its identity and so runs with none; the
	// others keep theirs.
	a := newAttachment(t, withLauncherInputs("azure launcherIdentity"))
	if err := a.attach(t); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.variables(t, "azure", capabilityprofile.RootWorkerPoolDeployment)["launcher"]; ok {
		t.Error("the azure deployment was given a launcher variable")
	}
	d, _ := a.journal(t)
	for cloud, declared := range map[string]bool{"aws": true, "azure": false, "gcp": true} {
		var got HostingRecord
		if err := json.Unmarshal(d.Clouds[cloud].Hosting, &got); err != nil || (got.Identity != nil) != declared {
			t.Errorf("%s's journalled hosting = %s, %v", cloud, d.Clouds[cloud].Hosting, err)
		}
	}
}

func TestUnitALauncherIdentityOutputIsHeldToItsDeclaration(t *testing.T) {
	const pools = `{"namespace":{"name":"iw-workers","uid":"u1"},"pools":[{"resource_name":"a"}]}`
	identity := `{"provider":"KUBERNETES_SERVICE_ACCOUNT","issuer":"https://oidc.example.test/t/","subject":"s","aws_principal_arn":"arn:aws:iam::123456789012:role/r"}`
	for name, c := range map[string]struct {
		identity, cloud string
		declared        bool
		want            string
	}{
		"given and printed none":          {"null", "azure", true, "printed none"},
		"printed and not given":           {identity, "azure", false, "it was not given"},
		"another cloud's provider":        {identity, "gcp", true, "provider is not gcp's"},
		"a managed identity on AKS":       {strings.Replace(identity, "KUBERNETES_SERVICE_ACCOUNT", "AZURE_MANAGED_IDENTITY", 1), "azure", true, "provider is not azure's"},
		"a missing key":                   {`{"provider":"AWS_IAM_ROLE","issuer":"https://i","subject":"s"}`, "aws", true, "exactly the keys"},
		"an empty subject":                {strings.Replace(identity, `"subject":"s"`, `"subject":""`, 1), "azure", true, "subject is not a string"},
		"a number for the issuer":         {strings.Replace(identity, `"https://oidc.example.test/t/"`, "1", 1), "azure", true, "issuer is not a string"},
		"an output that is not an object": {`[]`, "azure", true, "is not an object"},
	} {
		if _, err := hostingRecord(json.RawMessage(pools), json.RawMessage(c.identity), c.cloud, c.declared); !errors.Is(err, ErrWorkers) ||
			!strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want ErrWorkers saying %q", name, err, c.want)
		}
	}
	raw, err := hostingRecord(json.RawMessage(pools), json.RawMessage(identity), "azure", true)
	var got HostingRecord
	if err == nil {
		err = json.Unmarshal(raw, &got)
	}
	if err != nil || got.Identity == nil || got.Identity.Subject != "s" || got.Identity.AWSPrincipalARN != "arn:aws:iam::123456789012:role/r" {
		t.Errorf("hostingRecord = %s, %v", raw, err)
	}
}
