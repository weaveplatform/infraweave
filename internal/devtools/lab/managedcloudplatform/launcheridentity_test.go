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

// launcherInputs are made-up launcher_inputs outputs of the three clouds'
// workers-identity roots, as each inputs file takes them.
func launcherInputs() map[string]map[string]any {
	return map[string]map[string]any{
		"aws": {"launcherIdentity": map[string]any{
			"roleName": "iw-workers-launcher", "roleArn": "arn:aws:iam::123456789012:role/infraweave-launcher/iw-workers-launcher",
			"hostRoleArns": map[string]any{
				"azure": "arn:aws:iam::123456789012:role/infraweave-azure/infraweave-azure-launcher",
				"gcp":   "arn:aws:iam::123456789012:role/infraweave-gcp/infraweave-gcp-launcher",
			},
		}},
		"azure": {"launcherIdentity": map[string]any{
			"id":          "/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/infraweave-workers-ci-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/infraweave-lab-launcher",
			"clientId":    "00000000-0000-0000-0000-000000000005",
			"principalId": "00000000-0000-0000-0000-000000000006",
		}},
		"gcp": {"launcherIdentity": map[string]any{
			"serviceAccount": "infraweave-lab-launcher@fake-lab-project.iam.gserviceaccount.com", "uniqueId": "100000000000000000002",
		}},
	}
}

// withLauncherInputs gives each cloud's inputs file its server and
// launcher keys, less the launcherIdentity field drop names for cloud.
func (l *preflightPlatform) withLauncherInputs(t *testing.T, cloud, drop string) {
	t.Helper()
	for path := range l.files {
		c := strings.TrimSuffix(filepath.Base(path), ".json")
		l.files[path] = cloudFile(t, c, c == "aws", func(v map[string]any) {
			maps.Copy(v, serverInputs()[c])
			maps.Copy(v, launcherInputs()[c])
			if c == cloud {
				delete(v["launcherIdentity"].(map[string]any), drop) //nolint:forcetypeassert // the fixture's shape
			}
		})
	}
}

func TestUnitLauncherIdentityPreflightNamesTheMissingInput(t *testing.T) {
	l := newLab(t)
	l.withoutIdentities(t)
	l.env.ManagedCloudPlatform.Prerequisites = append(l.env.ManagedCloudPlatform.Prerequisites,
		capabilityprofile.Prerequisite{Name: capabilityprofile.PrerequisiteLauncherCloudIdentity, CapabilityProfiles: []string{"cross-cloud-workers"}})
	l.platform.Prerequisites[capabilityprofile.PrerequisiteLauncherCloudIdentity] = managedcloudplatform.Registered()[capabilityprofile.PrerequisiteLauncherCloudIdentity]
	l.platform.Settings.CapabilityProfiles = []string{"cross-cloud-workers"}

	rv := l.review(t)
	got := rv.Prerequisites[capabilityprofile.PrerequisiteLauncherCloudIdentity]
	for _, want := range []string{
		"aws: launcherIdentity.roleArn", "aws: launcherIdentity.hostRoleArns.azure", "aws: serverTrust.webIdentityIssuer",
		"azure: launcherIdentity.principalId", "azure: serverTrust.operatorApplicationClientId", "gcp: launcherIdentity.uniqueId",
		"terraform output -json launcher_inputs", "workers-identity", "docs/testing/bootstrap.md",
	} {
		if rv.Passed || !strings.Contains(got, want) {
			t.Errorf("no launcher inputs: launcher-cloud-identity = %q, passed %t; want it naming %q", got, rv.Passed, want)
		}
	}
	if _, err := l.platform.Preflight(t.Context(), l.run); err == nil {
		t.Error("Preflight passed a run without its launchers' cloud identity")
	}

	l.withLauncherInputs(t, "gcp", "uniqueId")
	rv = l.review(t)
	got = rv.Prerequisites[capabilityprofile.PrerequisiteLauncherCloudIdentity]
	if rv.Passed || !strings.Contains(got, "the inputs lack gcp: launcherIdentity.uniqueId;") {
		t.Errorf("no gcp unique ID: launcher-cloud-identity = %q; want it naming gcp's launcherIdentity.uniqueId alone", got)
	}

	l.withLauncherInputs(t, "", "")
	if rv := l.review(t); !rv.Passed || rv.Prerequisites[capabilityprofile.PrerequisiteLauncherCloudIdentity] != managedcloudplatform.OK {
		t.Errorf("every launcher input: %v, passed %t", rv.Prerequisites, rv.Passed)
	}

	if err := (managedcloudplatform.LauncherCloudIdentity{}).Check(t.Context(), nil); !errors.Is(err, managedcloudplatform.ErrPrerequisite) {
		t.Errorf("Check without the run = %v", err)
	}
	err := managedcloudplatform.LauncherCloudIdentity{}.CheckRun(t.Context(), managedcloudplatform.PrerequisiteRun{WorkerPoolClouds: []string{"local-machine"}})
	if !errors.Is(err, managedcloudplatform.ErrPrerequisite) {
		t.Errorf("CheckRun of a cloud without a launcher identity = %v", err)
	}
}
