package reap_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
)

const (
	azSubscription = "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"
	azGroup        = "run-group"
	azZone         = "runs.example.com"
	azZoneGroup    = "dns-group"
)

func azIdentifiers() map[string]string {
	return map[string]string{
		azure.TenantKey: "7b6a5948-3726-4150-9e8d-7c6b5a493827", azure.SubscriptionKey: azSubscription, azure.LocationKey: "uksouth",
		azure.ResourceGroupKey: azGroup, azure.DNSZoneNameKey: azZone, azure.DNSZoneResourceGroup: azZoneGroup,
		azure.OperatorPrincipalKey: "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d",
	}
}

// azureCloud holds one resource the owner's tag names, a role assignment
// on it, and a DNS zone's record sets.
type azureState struct {
	resource    bool
	assignments []string
	sets        [][2]string
}

func azureCloud(owner, identity string, st *azureState) *cloudFake {
	resourceID := "/subscriptions/" + azSubscription + "/resourceGroups/" + azGroup + "/providers/Microsoft.ManagedIdentity/userAssignedIdentities/" + identity
	assignmentID := func(n string) string {
		return resourceID + "/providers/Microsoft.Authorization/roleAssignments/" + n
	}
	setID := func(typ, name string) string {
		return "/subscriptions/" + azSubscription + "/resourceGroups/" + azZoneGroup + "/providers/Microsoft.Network/dnszones/" + azZone + "/" + typ + "/" + name
	}
	marshal := func(v any) string { out, _ := json.Marshal(v); return string(out) }
	c := &cloudFake{}
	c.handle = func(args []string) (string, bool) {
		argv := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(argv, "resource list"):
			if !st.resource {
				return "[]", true
			}
			return marshal([]map[string]any{{
				"id": resourceID, "type": "Microsoft.ManagedIdentity/userAssignedIdentities", "location": "uksouth",
				"tags": map[string]string{journal.OwnerLabel: owner},
			}}), true
		case strings.HasPrefix(argv, "group list"), strings.HasPrefix(argv, "role definition list"), strings.HasPrefix(argv, "identity federated-credential list"):
			return "[]", true
		case strings.HasPrefix(argv, "account get-access-token --resource-type ms-graph"):
			return `{"accessToken":"graph-token"}`, true
		case strings.HasPrefix(argv, "resource show"):
			return marshal(map[string]string{journal.OwnerLabel: owner}), true
		case strings.HasPrefix(argv, "role assignment list"):
			var out []map[string]string
			for _, a := range st.assignments {
				out = append(out, map[string]string{"id": assignmentID(a)})
			}
			return marshal(out), true
		case strings.HasPrefix(argv, "role assignment delete"):
			id := args[slices.Index(args, "--ids")+1]
			st.assignments = slices.DeleteFunc(st.assignments, func(a string) bool { return assignmentID(a) == id })
			return "null", true
		case strings.HasPrefix(argv, "resource delete"):
			st.resource = false
			return "null", true
		case strings.HasPrefix(argv, "network dns record-set list"):
			var out []map[string]string
			for _, s := range st.sets {
				out = append(out, map[string]string{"id": setID(s[1], s[0]), "type": "Microsoft.Network/dnszones/" + s[1]})
			}
			return marshal(out), true
		case strings.HasPrefix(argv, "network dns record-set"):
			name, typ := args[slices.Index(args, "--name")+1], args[3]
			st.sets = slices.DeleteFunc(st.sets, func(s [2]string) bool { return s[0] == name && strings.EqualFold(s[1], typ) })
			return "null", true
		}
		return "", false
	}
	return c
}

// A role assignment and a DNS record set carry no tags, so an orphaned
// one is the owner's through the resource it is assigned on and the name
// its run derives.
func TestUnitReapDeletesAnOrphanedRoleAssignmentAndRecordSetOfTheOwnerAndNoOthers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner, other := "iw-lab-0042", "iw-lab-0043"
	short := journal.ShortID(owner)
	kept := [][2]string{
		{journal.ShortID(other), "A"}, {short + "x", "A"}, {"x" + short, "A"}, {short[:8], "A"}, {short, "NS"},
	}
	st := &azureState{resource: true, assignments: []string{"a1"}, sets: slices.Concat([][2]string{{short, "A"}, {"verify." + short, "TXT"}}, kept)}
	cloud := azureCloud(owner, "identity", st)
	p := &azure.Provider{Commands: cloud, Environ: func() []string { return []string{"PATH=/bin"} }, PollInterval: time.Millisecond, Graph: emptyTenant(t)}
	r := reapWith(t, f, p, "azure", azIdentifiers(), owner)
	o := ownerOf(t, r, owner)
	kinds := make([]string, 0, len(o.Deleted))
	for _, d := range o.Deleted {
		kinds = append(kinds, d.Kind)
	}
	slices.Sort(kinds)
	want := []string{"microsoft.authorization/roleassignments", "microsoft.managedidentity/userassignedidentities", "network:dns-record", "network:dns-record"}
	if o.Decision != reap.DecisionReaped || !slices.Equal(kinds, want) || !r.Passed {
		t.Errorf("%+v (%v) passed=%t, ran %v", o, kinds, r.Passed, cloud.commands())
	}
	if len(st.assignments) != 0 || !slices.Equal(st.sets, kept) {
		t.Errorf("the cloud holds assignments %v and record sets %v, want only %v", st.assignments, st.sets, kept)
	}
}

// emptyTenant is the endpoint of a Microsoft Graph whose tenant holds no
// application, so the principal sweep finds nothing to delete.
func emptyTenant(t *testing.T) string {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/v1.0/applications", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"value":[]}`))
	})
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	return s.URL + "/v1.0"
}
