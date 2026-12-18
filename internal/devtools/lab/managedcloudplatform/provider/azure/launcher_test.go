package azure_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
)

// launcherCredential is the ID of owner's credential on the launchers'
// identity.
func launcherCredential(owner string) string {
	return "/subscriptions/" + subscription + "/resourceGroups/" + azure.LauncherIdentityGroup +
		"/providers/Microsoft.ManagedIdentity/userAssignedIdentities/" + azure.LauncherIdentity + "/federatedIdentityCredentials/" + owner
}

// credentialList is az identity federated-credential list's command line
// for the launchers' identity.
var credentialList = az("identity federated-credential list --identity-name " + azure.LauncherIdentity + " --resource-group " +
	azure.LauncherIdentityGroup + " --subscription " + subscription + " --output json")

func TestUnitOwnedListsTheOwnersCredentialOnTheLauncherIdentity(t *testing.T) {
	p, rec := reaper(
		t,
		rule("az", 0, `[{"name":"`+reapOwner+`"},{"name":"iw-lab-fedcba9876543210"},{"name":"github-x"}]`, "", "federated-credential", "list"),
		rule("az", 0, "[]", "", "resource", "list"),
		rule("az", 0, "[]", "", "group", "list"),
		rule("az", 0, "[]", "", "record-set", "list"),
	)
	got, err := p.Owned(t.Context(), labIDs, reapOwner)
	want := []provider.Resource{{Kind: azure.KindLauncherCredential, ID: launcherCredential(reapOwner), Scope: "global", Owner: reapOwner}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("Owned = %+v, %v; want %+v", got, err, want)
	}
	if !slices.Contains(rec.Commands(), credentialList) {
		t.Errorf("commands = %q, want the launchers' identity's credentials listed", rec.Commands())
	}
}

func TestUnitALauncherIdentityNotYetMadeHoldsNoCredential(t *testing.T) {
	p, _ := reaper(
		t,
		rule("az", 3, "", "(ResourceGroupNotFound) gone", "federated-credential", "list"),
		rule("az", 0, "[]", "", "resource", "list"),
		rule("az", 0, "[]", "", "group", "list"),
	)
	got, err := p.LabResources(t.Context(), labIDs)
	if err != nil || len(got) != 0 {
		t.Errorf("LabResources = %+v, %v; want none", got, err)
	}
}

func TestUnitAnUnreadableLauncherIdentityIsUnavailable(t *testing.T) {
	for name, answer := range map[string][2]string{"refused": {"", "(AuthorizationFailed) no"}, "malformed": {"{", ""}} {
		t.Run(name, func(t *testing.T) {
			exit := 0
			if answer[1] != "" {
				exit = 3
			}
			p, _ := reaper(
				t,
				rule("az", exit, answer[0], answer[1], "federated-credential", "list"),
				rule("az", 0, "[]", "", "resource", "list"),
				rule("az", 0, "[]", "", "group", "list"),
			)
			if _, err := p.LabResources(t.Context(), labIDs); !errors.Is(err, provider.ErrUnavailable) {
				t.Errorf("LabResources = %v, want ErrUnavailable", err)
			}
			r := provider.Resource{Kind: azure.KindLauncherCredential, ID: launcherCredential(reapOwner), Owner: reapOwner}
			if _, err := p.Present(t.Context(), labIDs, r); !errors.Is(err, provider.ErrUnavailable) {
				t.Errorf("Present = %v, want ErrUnavailable", err)
			}
		})
	}
}

func TestUnitPresentReadsACredentialFromTheLauncherIdentity(t *testing.T) {
	p, _ := reaper(t, rule("az", 0, `[{"name":"`+reapOwner+`"}]`, "", "federated-credential", "list"))
	for owner, want := range map[string]bool{reapOwner: true, "iw-lab-fedcba9876543210": false} {
		r := provider.Resource{Kind: azure.KindLauncherCredential, ID: launcherCredential(owner), Owner: owner}
		if got, err := p.Present(t.Context(), labIDs, r); err != nil || got != want {
			t.Errorf("Present(%s) = %t, %v; want %t", owner, got, err, want)
		}
	}
}

func TestUnitDeleteRemovesOnlyTheOwnersCredentialOnTheLauncherIdentity(t *testing.T) {
	p, rec := reaper(t, rule("az", 0, "", "", "federated-credential", "delete"))
	if err := p.Delete(t.Context(), labIDs, owned(azure.KindLauncherCredential, launcherCredential(reapOwner))); err != nil {
		t.Fatalf("Delete = %v", err)
	}
	want := []string{az("identity federated-credential delete --identity-name " + azure.LauncherIdentity + " --resource-group " + azure.LauncherIdentityGroup +
		" --name " + reapOwner + " --subscription " + subscription + " --yes --output json")}
	if !slices.Equal(rec.Commands(), want) {
		t.Errorf("commands = %q, want %q", rec.Commands(), want)
	}

	another := "/subscriptions/" + subscription + "/resourceGroups/" + runGroup +
		"/providers/Microsoft.ManagedIdentity/userAssignedIdentities/" + reapOwner + "-fed-token/federatedIdentityCredentials/" + reapOwner
	for name, id := range map[string]string{
		"another identity":      another,
		"another owner's name":  launcherCredential("iw-lab-fedcba9876543210"),
		"no name":               launcherCredential(""),
		"another subscription":  "/subscriptions/00000000-0000-4000-8000-000000000000" + launcherCredential(reapOwner)[len("/subscriptions/"+subscription):],
		"a name below the name": launcherCredential(reapOwner + "/x"),
	} {
		t.Run(name, func(t *testing.T) {
			p, rec := reaper(t)
			if err := p.Delete(t.Context(), labIDs, owned(azure.KindLauncherCredential, id)); !errors.Is(err, azure.ErrRefused) || len(rec.Commands()) != 0 {
				t.Errorf("Delete = %v after %q, want ErrRefused and no command", err, rec.Commands())
			}
		})
	}
}

func TestUnitAGoneCredentialIsDeleted(t *testing.T) {
	p, _ := reaper(t, rule("az", 3, "", "(ResourceNotFound) gone", "federated-credential", "delete"))
	if err := p.Delete(t.Context(), labIDs, owned(azure.KindLauncherCredential, launcherCredential(reapOwner))); err != nil {
		t.Errorf("Delete = %v, want a gone credential deleted", err)
	}
}
