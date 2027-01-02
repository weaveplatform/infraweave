package reap_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// rolesCloud is an azure subscription that holds a resource of the run
// active, started in the workflow run 77, and answers roles as its custom
// roles; an empty roles is a refused listing.
func rolesCloud(t *testing.T, active, roles string) *cloudFake {
	t.Helper()
	resources, err := json.Marshal([]map[string]any{{
		"id":   "/subscriptions/" + azSubscription + "/resourceGroups/" + azGroup + "/providers/Microsoft.KeyVault/vaults/v",
		"type": "Microsoft.KeyVault/vaults", "location": "uksouth",
		"tags": map[string]string{journal.OwnerLabel: active, journal.WorkflowRunLabel: "77"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return &cloudFake{handle: func(args []string) (string, bool) {
		argv := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(argv, "role definition list --custom-role-only true --subscription "+azSubscription) && roles != "":
			return roles, true
		case strings.HasPrefix(argv, "role definition list"):
			return "ERROR: (AuthorizationFailed) refused", false
		case strings.HasPrefix(argv, "resource list"):
			return string(resources), true
		case strings.HasPrefix(argv, "group list"), strings.HasPrefix(argv, "identity federated-credential list"):
			return "[]", true
		case strings.HasPrefix(argv, "account get-access-token --resource-type ms-graph"):
			return `{"accessToken":"graph-token"}`, true
		}
		return "", false
	}}
}

// customRole is a role definition as az lists it, defined on a vault.
func customRole(name string, created time.Time) map[string]any {
	vault := "/subscriptions/" + azSubscription + "/resourceGroups/" + azGroup + "/providers/Microsoft.KeyVault/vaults/v"
	return map[string]any{
		"id":       "/subscriptions/" + azSubscription + "/providers/Microsoft.Authorization/roleDefinitions/" + name,
		"roleName": name, "createdOn": created.Format(time.RFC3339Nano), "roleType": "CustomRole", "assignableScopes": []string{vault},
	}
}

func TestUnitTheReaperReportsLeftCustomRoles(t *testing.T) {
	t.Parallel()
	const left, active = "iw-lab-0071", "iw-lab-0072"
	old := now.Add(-13 * time.Hour)
	unreported := []map[string]any{
		customRole("infraweave platform vault-keys iw-lab-0073", now.Add(-time.Hour)),
		customRole("infraweave platform vault-keys "+active, old),
		customRole("infraweave lab reaper", old),
		customRole("infraweave platform vault-keys", old),
		customRole("infraweave platform "+left, old),
		customRole("infraweave platform vault-keys someone", old),
		customRole("other platform vault-keys "+left, old),
	}
	list := func(roles ...map[string]any) string {
		raw, err := json.Marshal(slices.Concat(unreported, roles))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	undated := customRole("infraweave platform vault-keys "+left, old)
	delete(undated, "createdOn")
	name := "infraweave platform vault-keys " + left
	for title, tc := range map[string]struct {
		roles  string
		left   []string
		failed string
	}{
		"a role past the age bound":           {roles: list(customRole(name, old)), left: []string{name}, failed: "1 custom roles remain, which a person deletes: " + name},
		"a role of no known age":              {roles: list(undated), left: []string{name}, failed: "1 custom roles remain, which a person deletes: " + name},
		"recent, active and other names only": {roles: list()},
		"a refused listing":                   {failed: "az role"},
		"an answer that is no list":           {roles: "null", failed: "answered no list"},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.gh.set("77", "in_progress")
			cloud := rolesCloud(t, active, tc.roles)
			r := reapWith(t, f, azureReaper(t, cloud), "azure", azIdentifiers())
			if o := ownerOf(t, r, active); o.Decision != reap.DecisionSkippedRunActive {
				t.Fatalf("the active run is %s: %s", o.Decision, o.Error)
			}
			got := r.Clouds[0].CustomRoles
			if got == nil || !got.Cutoff.Equal(now.Add(-12*time.Hour)) {
				t.Fatalf("the report holds %+v", got)
			}
			names := make([]string, 0, len(got.Left))
			for _, role := range got.Left {
				names = append(names, role.Name)
				if role.Owner != left {
					t.Errorf("%s is recorded as %s's", role.Name, role.Owner)
				}
			}
			if !slices.Equal(names, tc.left) || r.Passed != (tc.failed == "") {
				t.Errorf("reported %v (%s) passed=%t, want %v", names, got.Error, r.Passed, tc.left)
			}
			if tc.left == nil && !strings.Contains(got.Error, tc.failed) {
				t.Errorf("the listing failed with %q, want %q", got.Error, tc.failed)
			}
			var result journal.Result
			f.read(t, reap.ResultFile, &result)
			i := slices.IndexFunc(result.Phases, func(p journal.Phase) bool { return p.Name == "custom roles azure" })
			if i < 0 || result.Phases[i].Passed != r.Passed || !strings.Contains(result.Phases[i].Error, tc.failed) {
				t.Errorf("result.json holds %+v", result.Phases)
			}
			if raw := f.read(t, reap.ReportFile, nil); strings.Contains(raw, azSubscription) {
				t.Error("reap.json names the subscription")
			}
			for _, ran := range cloud.commands() {
				if strings.Contains(ran, "delete") {
					t.Errorf("the reaper ran %s", ran)
				}
			}
		})
	}
}

// The reaper finds a run's roles by the name the hosting root gives them.
func TestUnitTheHostingRootNamesItsRolesAsTheReaperReadsThem(t *testing.T) {
	t.Parallel()
	raw, err := repofiles.Read(t, filepath.Join(repofiles.Root(t), "test", "terraform", "cloud", "azure", "main.tf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"infraweave platform ${each.key} ${local.owner}"`) {
		t.Error("the hosting root's custom roles have another name")
	}
}
