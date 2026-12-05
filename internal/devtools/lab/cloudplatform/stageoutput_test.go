package cloudplatform

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

func TestUnitWorkerOutputMustBelongToTheRecordedRun(t *testing.T) {
	t.Parallel()
	const cloud = "demo"
	const cluster = `{"id":"owned-cluster","name":"lab","owned":true}`
	j := &journal.Deployment{
		Suite: "demo-workers", Owner: journal.NewOwner(),
		Clouds: map[string]*journal.Cloud{cloud: {Cluster: []byte(cluster), Identifiers: map[string]string{"region": "fixture"}}},
	}
	hosting := fmt.Sprintf(`{"schema":1,"kind":"worker-hosting","batch":%q,"owner":%q,
  "cloud":{"provider":"demo","identifiers":{"region":"fixture"}},"cluster":%s}`, j.Suite, j.Owner, cluster)
	for _, tc := range []struct{ name, from, to string }{
		{"valid", "", ""},
		{"wrong owner", j.Owner, journal.NewOwner()},
		{"wrong suite", j.Suite, "other-suite"},
		{"wrong account", `"fixture"`, `"other"`},
		{"wrong cluster", `"owned-cluster"`, `"other-cluster"`},
		{"wrong lifecycle", `"worker-hosting"`, `"worker-cluster"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := strings.Replace(hosting, tc.from, tc.to, 1)
			_, err := validateOutput(j, cloud, Deployment, []byte(raw))
			if tc.from == "" && err != nil || tc.from != "" && !errors.Is(err, ErrStage) {
				t.Fatalf("validateOutput: %v", err)
			}
		})
	}
}

func TestUnitReadInventoryRefusesForeignResources(t *testing.T) {
	t.Parallel()
	owner := journal.NewOwner()
	fixture := fmt.Sprintf(`[{"scope":"region","kind":"cluster","id":"worker-1","owned":true,"owner":%q,"lifecycle":"cluster"}]`, owner)
	if values, err := readInventory([]byte(fixture), owner); err != nil || len(values) != 1 {
		t.Fatalf("valid inventory: %v", err)
	}
	if _, err := readInventory([]byte(fixture), journal.NewOwner()); !errors.Is(err, ErrStage) {
		t.Fatalf("foreign inventory accepted: %v", err)
	}
	if _, err := readInventory([]byte(`null`), owner); !errors.Is(err, ErrStage) {
		t.Fatalf("missing inventory accepted: %v", err)
	}
}
