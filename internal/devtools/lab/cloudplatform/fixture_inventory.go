package cloudplatform

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

type readbackResource struct {
	kind, field, prefix string
}

// Storage containers, keys inside the per-run Azure vault and IAM bindings
// are removed by Terraform and by their parent deletion. These resources
// need independent provider readback after state is empty.
var readbackResources = map[string]readbackResource{
	"aws_s3_bucket":           {kind: "s3:bucket", field: "arn"},
	"aws_kms_key":             {kind: "kms:key", field: "arn"},
	"azurerm_storage_account": {kind: "Microsoft.Storage/storageAccounts", field: "id"},
	"azurerm_key_vault":       {kind: "Microsoft.KeyVault/vaults", field: "id"},
	"google_storage_bucket":   {kind: "storage:bucket", field: "name", prefix: "projects/_/buckets/"},
	"google_kms_crypto_key":   {kind: "kms-crypto-key", field: "id"},
	"aws_apigatewayv2_api":    {kind: "apigateway:api", field: "arn"},
}

// checkpointReadbackResources keeps the IDs needed for direct verification
// even when Terraform failed before writing the final outputs.
func checkpointReadbackResources(j *journal.Deployment, entry *journal.Cloud, resources []terraform.Resource) error {
	host := j.Kind == journal.KindManagedCloudWorkers
	inventory := &entry.Inventory
	lifecycle := j.Suite
	if host {
		inventory = &entry.PlatformInventory
		lifecycle = "deployment"
	}
	byID := make(map[string]json.RawMessage, len(*inventory)+len(resources))
	for _, raw := range *inventory {
		var recorded inventoryEntry
		if json.Unmarshal(raw, &recorded) != nil || recorded.ID == "" || recorded.Owner != j.Owner {
			return fmt.Errorf("%w: invalid saved readback inventory", ErrStage)
		}
		byID[recorded.ID] = raw
	}
	for _, resource := range resources {
		kind, id := readbackIdentity(resource, entry.Identifiers)
		if kind == "" {
			continue
		}
		if _, exists := byID[id]; exists {
			continue
		}
		owners := terraform.StateOwners(resource.Values)
		owned := slices.Contains(owners, j.Owner)
		if host && resource.Type == "google_kms_crypto_key" && len(owners) == 0 {
			owned = hostGoogleKey(j.Owner, entry.Identifiers["project_id"], id)
		}
		if id == "" || !owned {
			return fmt.Errorf("%w: the %s in state needs an ID and this run's ownership label", ErrStage, resource.Type)
		}
		item := inventoryEntry{
			Kind: kind, ID: id, Scope: j.Platform,
			Owned: &owned, Owner: j.Owner, Lifecycle: lifecycle,
		}
		raw, err := json.Marshal(item)
		if err != nil {
			return fmt.Errorf("encode readback inventory: %w", err)
		}
		byID[item.ID] = raw
	}
	*inventory = make([]json.RawMessage, 0, len(byID))
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		*inventory = append(*inventory, byID[id])
	}
	return nil
}

func readbackIdentity(resource terraform.Resource, identifiers map[string]string) (kind, id string) {
	switch resource.Type {
	case "aws_apigatewayv2_vpc_link":
		id, _ := resource.Values["id"].(string)
		region := identifiers["region"]
		if id == "" || region == "" {
			return "apigateway:vpc-link", ""
		}
		return "apigateway:vpc-link", "arn:aws:apigateway:" + region + "::/vpclinks/" + id
	case "aws_db_instance":
		secrets, _ := resource.Values["master_user_secret"].([]any)
		if len(secrets) == 0 {
			return "", ""
		}
		secret, _ := secrets[0].(map[string]any)
		id, _ := secret["secret_arn"].(string)
		return "secretsmanager:secret", id
	default:
		spec, ok := readbackResources[resource.Type]
		if !ok {
			return "", ""
		}
		id, _ := resource.Values[spec.field].(string)
		if id == "" {
			return spec.kind, ""
		}
		return spec.kind, spec.prefix + id
	}
}

// Google keeps CryptoKey metadata and its labels even after every version
// is destroyed. The host leaves the owner label off these keys and uses its
// owner-derived key ring to identify them.
func hostGoogleKey(owner, project, id string) bool {
	parts := strings.Split(id, "/")
	hash := sha256.Sum256([]byte(owner))
	ring := fmt.Sprintf("iw-platform-%x", hash[:4])
	return project != "" && len(parts) == 8 && parts[0] == "projects" && parts[1] == project &&
		parts[2] == "locations" && parts[3] != "" && parts[4] == "keyRings" && parts[5] == ring &&
		parts[6] == "cryptoKeys" && (parts[7] == "kek" || parts[7] == "signing" || parts[7] == "federation")
}
