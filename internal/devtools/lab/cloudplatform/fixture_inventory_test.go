package cloudplatform

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

func TestUnitFixtureInventorySurvivesPartialTeardown(t *testing.T) {
	t.Parallel()
	const owner = "iw-lab-fixture"
	j := &journal.Deployment{Owner: owner, Suite: "kek-cloud", Platform: "aws"}
	entry := &journal.Cloud{}
	key := func(id, tagged string) terraform.Resource {
		return terraform.Resource{Type: "aws_kms_key", Values: map[string]any{
			"arn": id, "tags": map[string]any{journal.OwnerLabel: tagged},
		}}
	}
	a, b := key("a", owner), key("b", owner)
	if err := checkpointReadbackResources(j, entry, []terraform.Resource{a, b}); err != nil {
		t.Fatal(err)
	}
	if err := checkpointReadbackResources(j, entry, []terraform.Resource{b}); err != nil {
		t.Fatal(err)
	}
	if got := len(entry.Inventory); got != 2 {
		t.Fatalf("partial retry kept %d keys, want both already recorded keys", got)
	}
	if err := checkpointReadbackResources(j, entry, []terraform.Resource{key("foreign", "iw-lab-other")}); !errors.Is(err, ErrStage) {
		t.Fatalf("foreign key: %v", err)
	}
}

func TestUnitHostReadbackRecoversUnlabelledKeysWithoutAdoptingAForeignRing(t *testing.T) {
	t.Parallel()
	const project = "lab-project"
	owner := journal.NewOwner()
	hash := sha256.Sum256([]byte(owner))
	id := fmt.Sprintf("projects/%s/locations/europe-west1/keyRings/iw-platform-%x/cryptoKeys/signing", project, hash[:4])
	j := &journal.Deployment{Kind: journal.KindManagedCloudWorkers, Platform: "google", Owner: owner}
	entry := &journal.Cloud{Identifiers: map[string]string{"project_id": project}}
	original := []byte(fmt.Sprintf(
		`{"kind":"network","id":"projects/lab-project/global/networks/standing","scope":"google","owned":false,"owner":%q,"lifecycle":"external"}`, owner))
	entry.PlatformInventory = []json.RawMessage{original}
	unlabelled := func(id string) terraform.Resource {
		return terraform.Resource{Type: "google_kms_crypto_key", Values: map[string]any{"id": id}}
	}
	if err := checkpointReadbackResources(j, entry, []terraform.Resource{unlabelled(id)}); err != nil {
		t.Fatal(err)
	}
	if len(entry.PlatformInventory) != 2 || len(entry.Inventory) != 0 ||
		string(entry.PlatformInventory[0]) != string(original) || !strings.Contains(string(entry.PlatformInventory[1]), id) {
		t.Fatalf("host inventory did not retain the external network and recovered key: %s", entry.PlatformInventory)
	}
	for _, foreign := range []string{
		strings.Replace(id, project, "other-project", 1),
		strings.Replace(id, "/iw-platform-", "/foreign-", 1),
	} {
		if err := checkpointReadbackResources(j, entry, []terraform.Resource{unlabelled(foreign)}); !errors.Is(err, ErrStage) {
			t.Fatalf("foreign host key was accepted: %v", err)
		}
	}
}

func TestUnitHostReadbackRecoversAWSIngressAndItsDatabaseSecret(t *testing.T) {
	t.Parallel()
	const region = "eu-north-1"
	const gateway = "arn:aws:apigateway:" + region + "::"
	const databaseSecret = "arn:aws:secretsmanager:" + region + ":123456789012:secret:database-test"
	owner := journal.NewOwner()
	j := &journal.Deployment{Kind: journal.KindManagedCloudWorkers, Platform: "aws", Owner: owner}
	entry := &journal.Cloud{Identifiers: map[string]string{"region": region}}
	tags := map[string]any{journal.OwnerLabel: owner}
	state := []terraform.Resource{
		{Type: "aws_apigatewayv2_api", Values: map[string]any{"arn": gateway + "/apis/abc123", "tags": tags}},
		{Type: "aws_apigatewayv2_vpc_link", Values: map[string]any{"id": "def456", "tags": tags}},
		{Type: "aws_db_instance", Values: map[string]any{"tags": tags, "master_user_secret": []any{
			map[string]any{"secret_arn": databaseSecret},
		}}},
	}
	if err := checkpointReadbackResources(j, entry, state); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"apigateway:api": gateway + "/apis/abc123", "apigateway:vpc-link": gateway + "/vpclinks/def456",
		"secretsmanager:secret": databaseSecret,
	}
	for _, raw := range entry.PlatformInventory {
		var item inventoryEntry
		if err := json.Unmarshal(raw, &item); err != nil || want[item.Kind] != item.ID || item.Owner != owner {
			t.Fatalf("unexpected recovered resource %s (%v)", raw, err)
		}
		delete(want, item.Kind)
	}
	if len(want) != 0 {
		t.Fatalf("missing recovered resource kinds: %v", want)
	}
}
