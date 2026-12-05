package cloudplatform

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

type fixtureResource struct {
	kind, field, prefix string
}

// Storage containers, keys inside the per-run Azure vault and IAM bindings
// are removed by Terraform and by their parent deletion. These resources
// need independent provider readback after state is empty.
var fixtureResources = map[string]fixtureResource{
	"aws_s3_bucket":           {kind: "s3:bucket", field: "arn"},
	"aws_kms_key":             {kind: "kms:key", field: "arn"},
	"azurerm_storage_account": {kind: "Microsoft.Storage/storageAccounts", field: "id"},
	"azurerm_key_vault":       {kind: "Microsoft.KeyVault/vaults", field: "id"},
	"google_storage_bucket":   {kind: "storage:bucket", field: "name", prefix: "projects/_/buckets/"},
	"google_kms_crypto_key":   {kind: "kms-crypto-key", field: "id"},
}

func checkpointFixtureResources(j *journal.Deployment, entry *journal.Cloud, resources []terraform.Resource) error {
	byID := make(map[string]json.RawMessage, len(entry.Inventory)+len(resources))
	for _, raw := range entry.Inventory {
		var recorded inventoryEntry
		if json.Unmarshal(raw, &recorded) != nil || recorded.ID == "" || recorded.Owner != j.Owner {
			return fmt.Errorf("%w: invalid saved fixture inventory", ErrStage)
		}
		byID[recorded.ID] = raw
	}
	for _, resource := range resources {
		checked, ok := fixtureResources[resource.Type]
		if !ok {
			continue
		}
		id, _ := resource.Values[checked.field].(string)
		if id == "" || !slices.Contains(terraform.StateOwners(resource.Values), j.Owner) {
			return fmt.Errorf("%w: the %s in state needs an ID and this run's ownership label", ErrStage, resource.Type)
		}
		owned := true
		item := inventoryEntry{
			Kind: checked.kind, ID: checked.prefix + id, Scope: j.Platform,
			Owned: &owned, Owner: j.Owner, Lifecycle: j.Suite,
		}
		raw, err := json.Marshal(item)
		if err != nil {
			return fmt.Errorf("encode fixture inventory: %w", err)
		}
		byID[item.ID] = raw
	}
	entry.Inventory = make([]json.RawMessage, 0, len(byID))
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		entry.Inventory = append(entry.Inventory, byID[id])
	}
	return nil
}
