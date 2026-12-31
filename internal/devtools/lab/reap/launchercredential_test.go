package reap_test

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
)

// launcherIdentity is an azure subscription whose launchers' identity
// holds federated identity credentials by name, and whose run group holds
// a relying party's token identity with credentials of its own.
type launcherIdentity struct {
	mu          sync.Mutex
	credentials []string
	others      []string
}

func (l *launcherIdentity) cloud() *cloudFake {
	c := &cloudFake{}
	c.handle = func(args []string) (string, bool) {
		l.mu.Lock()
		defer l.mu.Unlock()
		argv := strings.Join(args, " ")
		value := func(flag string) string {
			if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		names := func(list []string) (string, bool) {
			out := make([]map[string]string, 0, len(list))
			for _, n := range list {
				out = append(out, map[string]string{"name": n})
			}
			raw, _ := json.Marshal(out)
			return string(raw), true
		}
		launcher := value("--identity-name") == azure.LauncherIdentity && value("--resource-group") == azure.LauncherIdentityGroup
		switch {
		case strings.HasPrefix(argv, "identity federated-credential list") && launcher:
			return names(l.credentials)
		case strings.HasPrefix(argv, "identity federated-credential list"):
			return names(l.others)
		case strings.HasPrefix(argv, "identity federated-credential delete") && launcher:
			l.credentials = slices.DeleteFunc(l.credentials, func(n string) bool { return n == value("--name") })
			return "", true
		case strings.HasPrefix(argv, "resource list"),
			strings.HasPrefix(argv, "group list"),
			strings.HasPrefix(argv, "role definition list"),
			strings.HasPrefix(argv, "network dns record-set list"):
			return "[]", true
		case strings.HasPrefix(argv, "account get-access-token --resource-type ms-graph"):
			return `{"accessToken":"graph-token"}`, true
		}
		return "", false
	}
	return c
}

func (l *launcherIdentity) left() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.credentials)
}

// credentialDeletes are the commands c ran that delete a credential.
func credentialDeletes(c *cloudFake) []string {
	var out []string
	for _, ran := range c.commands() {
		if strings.Contains(ran, "federated-credential delete") {
			out = append(out, ran)
		}
	}
	return out
}

func azureReaper(t *testing.T, c *cloudFake) *azure.Provider {
	t.Helper()
	return &azure.Provider{Commands: c, Environ: func() []string { return []string{"PATH=/bin"} }, PollInterval: time.Millisecond, Graph: emptyTenant(t)}
}

// A run whose state is gone left its federated identity credential on the
// launchers' identity, named for its owner, which is the reaper's to
// delete.
func TestUnitTheReaperDeletesADeadRunsCredentialOnTheLauncherIdentity(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0060"
	identity := &launcherIdentity{credentials: []string{owner}}
	cloud := identity.cloud()
	r := reapWith(t, f, azureReaper(t, cloud), "azure", azIdentifiers())
	o := ownerOf(t, r, owner)
	want := "/subscriptions/" + azSubscription + "/resourceGroups/" + azure.LauncherIdentityGroup +
		"/providers/Microsoft.ManagedIdentity/userAssignedIdentities/" + azure.LauncherIdentity + "/federatedIdentityCredentials/" + owner
	if o.Decision != reap.DecisionReaped || !r.Passed || len(o.Deleted) != 1 || o.Deleted[0].Kind != azure.KindLauncherCredential || o.Deleted[0].ID != want {
		t.Errorf("%+v passed=%t; want %s deleted", o, r.Passed, want)
	}
	if left := identity.left(); len(left) != 0 {
		t.Errorf("the launchers' identity holds %q, want the dead run's credential gone", left)
	}
	if ran := credentialDeletes(cloud); len(ran) != 1 || !strings.Contains(ran[0], "--name "+owner+" ") {
		t.Errorf("the reap ran %q, want the owner's credential deleted alone", ran)
	}
}

// A run whose workflow run is active keeps its credential on the
// launchers' identity, whatever its expiry.
func TestUnitTheReaperLeavesALiveRunsCredentialOnTheLauncherIdentity(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0061"
	d := &journal.Deployment{
		Schema: journal.Schema, Owner: owner, HostingEnvironment: "azure", Terraform: "terraform", WorkflowRun: "78", ExpiresAt: pastTTL,
	}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Put(t.Context(), runstate.JournalKey(owner), raw); err != nil {
		t.Fatal(err)
	}
	f.gh.set("78", "in_progress")
	identity := &launcherIdentity{credentials: []string{owner}}
	cloud := identity.cloud()
	r := reapWith(t, f, azureReaper(t, cloud), "azure", azIdentifiers())
	if o := ownerOf(t, r, owner); o.Decision != reap.DecisionSkippedRunActive || len(o.Deleted) != 0 || !r.Passed {
		t.Errorf("%+v passed=%t", o, r.Passed)
	}
	if left := identity.left(); !slices.Equal(left, []string{owner}) {
		t.Errorf("the launchers' identity holds %q, want the live run's credential kept", left)
	}
	if ran := credentialDeletes(cloud); len(ran) != 0 {
		t.Errorf("the reap ran %q", ran)
	}
}

// Only the launchers' identity's credentials are runs' credentials: one
// named for a run on another identity, such as a relying party's token
// identity, is never listed, and one on the launchers' identity that names
// no run is never an owner.
func TestUnitTheReaperListsCredentialsOnTheLauncherIdentityOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner, elsewhere := "iw-lab-0062", "iw-lab-0063"
	identity := &launcherIdentity{credentials: []string{owner, "github-managed-cloud-platform"}, others: []string{elsewhere}}
	cloud := identity.cloud()
	r := reapWith(t, f, azureReaper(t, cloud), "azure", azIdentifiers())
	for _, o := range r.Owners {
		if o.Owner != owner {
			t.Errorf("the reap names owner %s: %+v", o.Owner, o)
		}
	}
	if o := ownerOf(t, r, owner); o.Decision != reap.DecisionReaped || !r.Passed {
		t.Errorf("%+v passed=%t", o, r.Passed)
	}
	if left := identity.left(); !slices.Equal(left, []string{"github-managed-cloud-platform"}) {
		t.Errorf("the launchers' identity holds %q, want only the credential that names no run", left)
	}
	for _, ran := range cloud.commands() {
		if strings.Contains(ran, "federated-credential") && !strings.Contains(ran, "--identity-name "+azure.LauncherIdentity+" --resource-group "+azure.LauncherIdentityGroup+" ") {
			t.Errorf("the reap read or deleted credentials of another identity: %q", ran)
		}
	}
}
