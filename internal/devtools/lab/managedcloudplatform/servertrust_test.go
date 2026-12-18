package managedcloudplatform_test

import (
	"errors"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// serverInputs are made-up server_inputs outputs of the three clouds'
// workers-identity roots, as each inputs file takes them.
func serverInputs() map[string]map[string]any {
	return map[string]map[string]any{
		"aws": {
			"serverIdentity": map[string]any{
				"roleName": "iw-workers-server", "roleArn": "arn:aws:iam::123456789012:role/infraweave-workers/iw-workers-server",
			},
			"serverTrust": map[string]any{
				"roleArns": map[string]any{
					"azure": "arn:aws:iam::123456789012:role/infraweave-azure/infraweave-azure-server",
					"gcp":   "arn:aws:iam::123456789012:role/infraweave-gcp/infraweave-gcp-server",
				},
				"webIdentityIssuer": "https://0a1b2c3d-4e5f.tokens.sts.global.api.aws",
			},
		},
		"azure": {
			"serverIdentity": map[string]any{
				"id":          "/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/infraweave-workers-ci-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/infraweave-lab-server",
				"clientId":    "00000000-0000-0000-0000-000000000001",
				"principalId": "00000000-0000-0000-0000-000000000002",
			},
			"serverTrust": map[string]any{
				"tenantId": "00000000-0000-0000-0000-000000000003", "operatorApplicationClientId": "00000000-0000-0000-0000-000000000004",
			},
		},
		"gcp": {
			"serverIdentity": map[string]any{"serviceAccount": "infraweave-workers-platform@fake-main-project.iam.gserviceaccount.com"},
			"serverTrust": map[string]any{
				"project":                    "fake-main-project",
				"integrationProject":         "fake-integration-project",
				"installationServiceAccount": "infraweave-lab-installation@fake-main-project.iam.gserviceaccount.com",
				"serverProviders": map[string]any{
					"aws":   "projects/000000000000/locations/global/workloadIdentityPools/infraweave-lab-servers/providers/aws-server",
					"azure": "projects/000000000000/locations/global/workloadIdentityPools/infraweave-lab-servers/providers/azure-server",
				},
			},
		},
	}
}

// withServerInputs gives each cloud's inputs file its server keys, less
// the serverTrust field drop names for cloud.
func (l *preflightPlatform) withServerInputs(t *testing.T, cloud, drop string) {
	t.Helper()
	for path := range l.files {
		c := strings.TrimSuffix(filepath.Base(path), ".json")
		l.files[path] = cloudFile(t, c, c == "aws", func(v map[string]any) {
			maps.Copy(v, serverInputs()[c])
			if c == cloud {
				delete(v["serverTrust"].(map[string]any), drop) //nolint:forcetypeassert // the fixture's shape
			}
		})
	}
}

func TestUnitServerCloudTrustPreflightNamesTheMissingInput(t *testing.T) {
	l := newLab(t)
	l.withoutIdentities(t)
	l.env.ManagedCloudPlatform.Prerequisites = append(l.env.ManagedCloudPlatform.Prerequisites,
		capabilityprofile.Prerequisite{Name: capabilityprofile.PrerequisiteServerCloudTrust, CapabilityProfiles: []string{"cross-cloud-workers"}})
	l.platform.Prerequisites[capabilityprofile.PrerequisiteServerCloudTrust] = managedcloudplatform.Registered()[capabilityprofile.PrerequisiteServerCloudTrust]
	l.platform.Settings.CapabilityProfiles = []string{"cross-cloud-workers"}

	rv := l.review(t)
	got := rv.Prerequisites[capabilityprofile.PrerequisiteServerCloudTrust]
	for _, want := range []string{
		"aws: serverIdentity.roleName", "azure: serverTrust.tenantId", "gcp: serverTrust.serverProviders.aws",
		"terraform output -json server_inputs", "workers-identity", "docs/testing/bootstrap.md",
	} {
		if rv.Passed || !strings.Contains(got, want) {
			t.Errorf("no server inputs: server-cloud-trust = %q, passed %t; want it naming %q", got, rv.Passed, want)
		}
	}
	if _, err := l.platform.Preflight(t.Context(), l.run); err == nil {
		t.Error("Preflight passed a run without its server's cloud trust")
	}

	l.withServerInputs(t, "gcp", "serverProviders")
	rv = l.review(t)
	got = rv.Prerequisites[capabilityprofile.PrerequisiteServerCloudTrust]
	if rv.Passed || !strings.Contains(got, "the inputs lack gcp: serverTrust.serverProviders.aws;") {
		t.Errorf("no gcp provider: server-cloud-trust = %q; want it naming gcp's serverTrust.serverProviders.aws alone", got)
	}

	l.withServerInputs(t, "", "")
	if rv := l.review(t); !rv.Passed || rv.Prerequisites[capabilityprofile.PrerequisiteServerCloudTrust] != managedcloudplatform.OK {
		t.Errorf("every server input: %v, passed %t", rv.Prerequisites, rv.Passed)
	}

	if err := (managedcloudplatform.ServerCloudTrust{}).Check(t.Context(), nil); !errors.Is(err, managedcloudplatform.ErrPrerequisite) {
		t.Errorf("Check without the run = %v", err)
	}
	err := managedcloudplatform.ServerCloudTrust{}.CheckRun(t.Context(), managedcloudplatform.PrerequisiteRun{HostingEnvironment: "local-machine"})
	if !errors.Is(err, managedcloudplatform.ErrPrerequisite) {
		t.Errorf("CheckRun of a hosting environment without a server identity = %v", err)
	}
}
