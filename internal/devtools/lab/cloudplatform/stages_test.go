package cloudplatform

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

func TestUnitWorkerJournalIncludesOneHostAndEveryCloudsExpectedCluster(t *testing.T) {
	t.Parallel()
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := catalog.Suite("workers-multicloud")
	if err != nil {
		t.Fatal(err)
	}
	w := WorkerStages{Revision: strings.Repeat("a", 40), Terraform: "terraform"}
	inputs := make(map[string]Inputs, len(s.Clouds))
	for _, cloud := range s.Clouds {
		inputs[cloud] = Inputs{Identifiers: map[string]string{"region": "example"}, ClusterRequest: ClusterRequest{Name: "lab", Mode: "create"}}
	}
	owner := journal.NewOwner()
	j, err := w.newJournal(owner, s, inputs)
	if err != nil || j.Platform != s.PlatformCloud() || j.Revision != w.Revision || len(j.Clouds) != len(s.Clouds) {
		t.Fatalf("journal = %+v, %v", j, err)
	}
	for name, cloud := range j.Clouds {
		var cluster clusterRecord
		_, host := cloud.Stages[string(Host)]
		if err := json.Unmarshal(cloud.Cluster, &cluster); err != nil || cluster.Name != "lab" || !cluster.Owned ||
			cloud.Stages[string(Cluster)] != "pending" || cloud.Stages[string(Deployment)] != "pending" || host != (name == j.Platform) {
			t.Fatalf("%s has an invalid initial cluster or stages: %+v, %+v, %v", name, cluster, cloud.Stages, err)
		}
	}
	cloud := s.PlatformCloud()
	vars, err := stageVariables(j, cloud, Cluster, Variables{"cluster": json.RawMessage(`{"name":"lab"}`)})
	if err != nil || vars["cloud"].(cloudIdentity).Provider != cloud || vars["ownership"].(journal.Ownership).Owner != owner {
		t.Fatalf("cluster variables lack durable identity: %+v, %v", vars, err)
	}
	if _, err := stageVariables(j, cloud, Cluster, Variables{"cloud": json.RawMessage(`{}`)}); !errors.Is(err, ErrStage) {
		t.Fatalf("a caller set Terraform's cloud identity: %v", err)
	}
	delete(inputs, cloud)
	if _, err := w.newJournal(owner, s, inputs); !errors.Is(err, ErrStage) {
		t.Fatalf("started a run without every cloud's input: %v", err)
	}
}
