package managedcloudplatform

import (
	"regexp"
	"testing"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

// databaseMebibytes is the memory of each managed database size a hosting
// root may default to.
// ref: https://aws.amazon.com/rds/instance-types/
// ref: https://learn.microsoft.com/azure/postgresql/compute-storage/concepts-compute
// ref: https://docs.cloud.google.com/sql/docs/postgres/machine-series-overview
var databaseMebibytes = map[string]int{
	"db.t4g.micro": 1024, "db.t4g.small": 2048, "db.t4g.medium": 4096,
	"B_Standard_B1ms": 2048, "B_Standard_B2s": 4096,
	"db-custom-1-3840": 3840,
}

// Both replicas' pools hold 40 backends, whose caches grow with the
// statements they prepare. A database that swaps answers ordinary reads in
// seconds and resets new connections, which a scenario reports as a server
// that timed out.
func TestUnitEachHostingRootsDatabaseHoldsBothReplicasBackendsInMemory(t *testing.T) {
	t.Parallel()
	const enough = 3840
	for root, name := range map[string]string{"aws": "db_instance_class", "azure": "postgres_sku", "gcp": "database_tier"} {
		path := "test/terraform/cloud/" + root + "/variables.tf"
		raw, err := repofiles.Read(t, path)
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`(?s)variable "` + name + `" \{.*?default\s*=\s*"([^"]+)"`).FindStringSubmatch(uncommented(string(raw)))
		if m == nil {
			t.Fatalf("%s: %s has no default", path, name)
		}
		if got, known := databaseMebibytes[m[1]]; !known || got < enough {
			t.Errorf("%s: %s defaults to %s with %d MiB of memory; want a known size of at least %d MiB", path, name, m[1], got, enough)
		}
	}
}
