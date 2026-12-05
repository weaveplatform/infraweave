package cloudplatform

import (
	"errors"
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
	if err := checkpointFixtureResources(j, entry, []terraform.Resource{a, b}); err != nil {
		t.Fatal(err)
	}
	if err := checkpointFixtureResources(j, entry, []terraform.Resource{b}); err != nil {
		t.Fatal(err)
	}
	if got := len(entry.Inventory); got != 2 {
		t.Fatalf("partial retry kept %d keys, want both already recorded keys", got)
	}
	if err := checkpointFixtureResources(j, entry, []terraform.Resource{key("foreign", "iw-lab-other")}); !errors.Is(err, ErrStage) {
		t.Fatalf("foreign key: %v", err)
	}
}
