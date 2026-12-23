package azure_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
)

const workspaceCustomer = "0f1e2d3c-4b5a-4968-8776-a5b4c3d2e1f0"

var workspaceID = "/subscriptions/" + subscription + "/resourceGroups/" + appGroup + "/providers/Microsoft.OperationalInsights/workspaces/infraweave"

// serverLogDeployment is the coverage deployment with its Log Analytics
// workspace, as the inventory lists it.
func serverLogDeployment(t *testing.T) provider.Deployment {
	t.Helper()
	d := coverageDeployment(t)
	raw, err := json.Marshal(map[string]any{"kind": "Microsoft.OperationalInsights/workspaces", "id": workspaceID, "owned": true, "owner": d.Owner})
	if err != nil {
		t.Fatal(err)
	}
	d.Inventory = append(d.Inventory, raw)
	return d
}

// A workspace whose query answers the staged start lines holds to the
// providers' server log contract.
func TestUnitServerLogContract(t *testing.T) {
	refused := false
	a := &apps{answer: func(args []string, _ int) (string, string, int) {
		switch {
		case refused:
			return "", "ERROR: (AuthorizationFailed) the client may not read the workspace", 1
		case slices.Equal(args[:4], []string{"monitor", "log-analytics", "workspace", "show"}):
			return `"` + workspaceCustomer + `"`, "", 0
		case slices.Equal(args[:3], []string{"monitor", "log-analytics", "query"}):
			raw, _ := json.Marshal([]any{
				map[string]any{"Log_s": providertest.ServerStartLine, "TableName": "PrimaryResult"},
				map[string]any{"Log_s": providertest.OtherServerStartLine + "\n", "TableName": "PrimaryResult"},
			})
			return string(raw), "", 0
		}
		t.Errorf("unexpected az %v", args)
		return "", "", 2
	}}
	providertest.RunServerLog(t, providertest.ServerLogSubject{
		Provider: coverageAdapter(a), Deployment: serverLogDeployment(t),
		Arrange: func(_ *testing.T, r bool) { refused = r },
		Whole: func(since time.Time) bool {
			q := flag(a.calls[len(a.calls)-1], "--analytics-query")
			return strings.Contains(q, "TimeGenerated >= datetime("+since.Format(time.RFC3339)+")") && !strings.Contains(q, "has '")
		},
	})
	if flag(a.calls[0], "--ids") != workspaceID || flag(a.calls[1], "--workspace") != workspaceCustomer {
		t.Errorf("az %q then %q", a.calls[0], a.calls[1])
	}
	if q := flag(a.calls[1], "--analytics-query"); !strings.Contains(q, "ContainerAppName_s == 'infraweave'") ||
		!strings.Contains(q, "ContainerName_s == 'infraweave'") || !strings.Contains(q, "has 'server starting'") {
		t.Errorf("the query %q", q)
	}
}

func TestUnitAServerLogNeedsAWorkspaceAndItsCustomerID(t *testing.T) {
	a := &apps{answer: func([]string, int) (string, string, int) { return `""`, "", 0 }}
	if _, err := coverageAdapter(a).ServerLog(t.Context(), coverageDeployment(t), time.Time{}); !errors.Is(err, azure.ErrServerLogDeployment) || len(a.calls) != 0 {
		t.Errorf("ServerLog without a workspace = %v after %v", err, a.calls)
	}
	if _, err := coverageAdapter(a).ServerLog(t.Context(), serverLogDeployment(t), time.Time{}); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("ServerLog of a workspace without a customer ID = %v", err)
	}
}
