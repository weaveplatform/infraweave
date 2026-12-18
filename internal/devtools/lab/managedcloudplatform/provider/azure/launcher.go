package azure

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// LauncherIdentityGroup and LauncherIdentity are the group and name of
// workers-identity/azure's launchers' identity, the identity every AKS
// worker pool's launchers run as. It outlives every run, so Delete never
// removes it, only a run's federated identity credential on it.
const (
	LauncherIdentityGroup = "infraweave-workers-ci-rg"
	LauncherIdentity      = "infraweave-lab-launcher"
)

// KindLauncherCredential is a run's federated identity credential on
// LauncherIdentity, by its ARM ID. A credential takes no tags: its name is
// the run's owner, which LabResources and Owned read as the resource's
// Owner.
const KindLauncherCredential = "microsoft.managedidentity/userassignedidentities/federatedidentitycredentials"

// launcherCredentialPrefix is the ARM ID of a credential on
// LauncherIdentity in subscription, without the credential's name.
func launcherCredentialPrefix(subscription string) string {
	return "/subscriptions/" + subscription + "/resourceGroups/" + LauncherIdentityGroup +
		"/providers/Microsoft.ManagedIdentity/userAssignedIdentities/" + LauncherIdentity + "/federatedIdentityCredentials/"
}

// launcherCredentials are the credentials on LauncherIdentity whose name
// is a run's owner. They are listed on that one identity alone, so a
// credential of any other identity, such as a relying party's, is never
// one. An identity not yet made holds none.
func (p *Provider) launcherCredentials(ctx context.Context, subscription string) ([]provider.Resource, error) {
	out, stderr, err := p.cli(p.Redactor).Run(ctx, "az", "identity", "federated-credential", "list", "--identity-name", LauncherIdentity,
		"--resource-group", LauncherIdentityGroup, "--subscription", subscription, "--output", "json")
	if err != nil {
		if absent(err, stderr) {
			return nil, nil
		}
		return nil, unavailable(err)
	}
	var listed []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(out, &listed); err != nil {
		return nil, fmt.Errorf("%w: az identity federated-credential list answered malformed JSON", provider.ErrUnavailable)
	}
	var found []provider.Resource
	for _, c := range listed {
		if journal.CheckOwner(c.Name) == nil {
			found = append(found, provider.Resource{Kind: KindLauncherCredential, ID: launcherCredentialPrefix(subscription) + c.Name, Scope: "global", Owner: c.Name})
		}
	}
	return found, nil
}

// launcherCredentialPresent reports whether the credential id names is
// still on LauncherIdentity.
func (p *Provider) launcherCredentialPresent(ctx context.Context, subscription, id string) (bool, error) {
	found, err := p.launcherCredentials(ctx, subscription)
	if err != nil {
		return false, err
	}
	for _, r := range found {
		if strings.EqualFold(r.ID, id) {
			return true, nil
		}
	}
	return false, nil
}

// removeLauncherCredential deletes the owner's credential on
// LauncherIdentity: the ID must name that identity in the subscription
// and a credential named exactly the owner, the attribution a credential
// without tags has.
func removeLauncherCredential(ctx context.Context, p *Provider, t target) error {
	prefix := launcherCredentialPrefix(t.subscription)
	if len(t.ID) <= len(prefix) || !strings.EqualFold(t.ID[:len(prefix)], prefix) || t.ID[len(prefix):] != t.Owner {
		return fmt.Errorf("%w: the credential is not its owner's on the launchers' identity", ErrRefused)
	}
	_, err := p.act(ctx, "identity", "federated-credential", "delete", "--identity-name", LauncherIdentity, "--resource-group", LauncherIdentityGroup,
		"--name", t.Owner, "--subscription", t.subscription, "--yes", "--output", "json")
	return err
}
