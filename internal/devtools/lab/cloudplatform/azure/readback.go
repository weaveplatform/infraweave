package azure

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/internal/cloudcli"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

var _ cloudplatform.ReadbackProvider = Provider{}

var (
	armMissing = regexp.MustCompile(`(?m)^(?:ERROR: \((?:ResourceNotFound|ResourceGroupNotFound)\)|Code: (?:ResourceNotFound|ResourceGroupNotFound)\s*$)`)
	vaultID    = regexp.MustCompile(`(?i)^/subscriptions/([^/]+)/resourceGroups/([^/]+)/providers/Microsoft\.KeyVault/vaults/([a-z][a-z0-9-]{2,23})$`)
	storageID  = regexp.MustCompile(`(?i)^/subscriptions/([^/]+)/resourceGroups/([^/]+)/providers/Microsoft\.Storage/storageAccounts/(?:iwobj[a-f0-9]{18}|iwp[a-f0-9]{16})$`)
	groupID    = regexp.MustCompile(`(?i)^/subscriptions/([^/]+)/resourceGroups/([^/]+)$`)
)

// FindOwned searches both resources and resource groups by the run's tag.
func (p Provider) FindOwned(ctx context.Context, ids map[string]string, owner string) ([]string, error) {
	if err := journal.CheckOwner(owner); err != nil {
		return nil, fmt.Errorf("invalid owner filter: %w", err)
	}
	var owned []string
	kinds := []string{"resource", "group"}
	scope := "/subscriptions/" + ids["subscription_id"] + "/"
	if p.FixtureResourceGroup {
		if !resourceGroup.MatchString(ids["resource_group_name"]) {
			return nil, fmt.Errorf("%w: an exact resource group is required for fixture readback", cloudcli.ErrReply)
		}
		kinds = []string{"resource"}
		scope += "resourcegroups/" + strings.ToLower(ids["resource_group_name"]) + "/"
	}
	for _, kind := range kinds {
		var reply []struct {
			ID string `json:"id"`
		}
		args := []string{kind, "list", "--subscription", ids["subscription_id"], "--tag", journal.OwnerLabel + "=" + owner}
		if p.FixtureResourceGroup {
			args = append(args, "--resource-group", ids["resource_group_name"])
		}
		if err := p.read(ctx, &reply, args...); err != nil {
			return nil, err
		}
		if reply == nil {
			return nil, fmt.Errorf("%w: incomplete Azure owner search", cloudcli.ErrReply)
		}
		for _, resource := range reply {
			if !strings.HasPrefix(strings.ToLower(resource.ID), scope) {
				return nil, fmt.Errorf("%w: unexpected resource in Azure owner search", cloudcli.ErrReply)
			}
			owned = append(owned, resource.ID)
		}
	}
	return owned, nil
}

// ClusterPresent reads the exact AKS cluster independently of its tags.
func (p Provider) ClusterPresent(ctx context.Context, ids map[string]string, name string) (bool, error) {
	var reply struct {
		ID string `json:"id"`
	}
	present, err := p.probe(ctx, &reply, "aks", "show", "--subscription", ids["subscription_id"],
		"--resource-group", ids["resource_group_name"], "--name", name)
	parts := aksID.FindStringSubmatch(reply.ID)
	if present && (parts == nil || !strings.EqualFold(parts[1], ids["subscription_id"]) ||
		!strings.EqualFold(parts[2], ids["resource_group_name"]) || !strings.EqualFold(parts[3], name)) {
		return false, fmt.Errorf("%w: the AKS response did not identify the cluster", cloudcli.ErrReply)
	}
	return present, err
}

// ResourceState verifies vaults, storage accounts and worker resource groups directly.
func (p Provider) ResourceState(ctx context.Context, ids map[string]string, kind, id string) (cloudplatform.DeletionState, error) {
	switch strings.ToLower(kind) {
	case "microsoft.storage/storageaccounts":
		parts := storageID.FindStringSubmatch(id)
		if parts == nil || !strings.EqualFold(parts[1], ids["subscription_id"]) || !resourceGroup.MatchString(parts[2]) ||
			p.FixtureResourceGroup && !strings.EqualFold(parts[2], ids["resource_group_name"]) {
			return "", fmt.Errorf("%w: storage account is outside the explicit subscription or resource group", cloudcli.ErrReply)
		}
		return p.armResourceState(ctx, ids["subscription_id"], id)
	case "microsoft.keyvault/vaults":
		parts := vaultID.FindStringSubmatch(id)
		if parts == nil || !strings.EqualFold(parts[1], ids["subscription_id"]) || !resourceGroup.MatchString(parts[2]) {
			return "", fmt.Errorf("%w: vault is outside the explicit subscription", cloudcli.ErrReply)
		}
		return p.vaultState(ctx, ids["subscription_id"], id)
	case "resources:group", "microsoft.resources/resourcegroups":
		parts := groupID.FindStringSubmatch(id)
		if parts == nil || !strings.EqualFold(parts[1], ids["subscription_id"]) || !resourceGroup.MatchString(parts[2]) {
			return "", fmt.Errorf("%w: resource group is outside the explicit subscription", cloudcli.ErrReply)
		}
		return p.groupState(ctx, ids["subscription_id"], parts[2], id)
	default:
		return cloudplatform.ByOwnerTag, nil
	}
}

func (p Provider) groupState(ctx context.Context, subscription, name, id string) (cloudplatform.DeletionState, error) {
	var reply struct {
		ID string `json:"id"`
	}
	present, err := p.probe(ctx, &reply, "group", "show", "--subscription", subscription, "--name", name)
	if err != nil {
		return "", err
	}
	if !present {
		return cloudplatform.Absent, nil
	}
	if !strings.EqualFold(reply.ID, id) {
		return "", fmt.Errorf("%w: resource group response did not identify the group", cloudcli.ErrReply)
	}
	return cloudplatform.Present, nil
}

func (p Provider) armResourceState(ctx context.Context, subscription, id string) (cloudplatform.DeletionState, error) {
	var reply struct {
		ID string `json:"id"`
	}
	present, err := p.probe(ctx, &reply, "resource", "show", "--subscription", subscription, "--ids", id)
	if err != nil {
		return "", err
	}
	if !present {
		return cloudplatform.Absent, nil
	}
	if !strings.EqualFold(reply.ID, id) {
		return "", fmt.Errorf("%w: ARM response did not identify the resource", cloudcli.ErrReply)
	}
	return cloudplatform.Present, nil
}

func (p Provider) vaultState(ctx context.Context, subscription, id string) (cloudplatform.DeletionState, error) {
	state, err := p.armResourceState(ctx, subscription, id)
	if err != nil || state == cloudplatform.Present {
		return state, err
	}
	var deleted []struct {
		Properties struct {
			VaultID   string    `json:"vaultId"`
			PurgeDate time.Time `json:"scheduledPurgeDate"`
		} `json:"properties"`
	}
	if err := p.read(ctx, &deleted, "keyvault", "list-deleted", "--subscription", subscription, "--resource-type", "vault"); err != nil {
		return "", err
	}
	if deleted == nil {
		return "", fmt.Errorf("%w: incomplete deleted vault search", cloudcli.ErrReply)
	}
	for _, vault := range deleted {
		if strings.EqualFold(vault.Properties.VaultID, id) {
			if vault.Properties.PurgeDate.IsZero() {
				return "", fmt.Errorf("%w: deleted vault has no scheduled purge date", cloudcli.ErrReply)
			}
			return cloudplatform.Scheduled, nil
		}
	}
	return cloudplatform.Absent, nil
}

func (p Provider) probe(ctx context.Context, reply any, args ...string) (bool, error) {
	args = append(args, "--output", "json", "--only-show-errors")
	return cloudcli.Probe(ctx, p.Runner, "az", armMissing, reply, args...) //nolint:wrapcheck // Probe names the provider and command
}
