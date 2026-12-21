package gcp_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
)

func deploymentWith(cluster string) map[string]json.RawMessage {
	return map[string]json.RawMessage{"cluster": json.RawMessage(cluster)}
}

// GKE labels each node with its pool's name, which the deployment's
// kubernetes_nodes data source selects by, so the lab waits on the same
// label.
func TestUnitThePoolNodeSelectorIsTheDeploymentsNodePoolLabel(t *testing.T) {
	var p provider.PoolNodeWaiter = gcp.New(provider.CLI{})
	got, err := p.PoolNodeSelector(deploymentWith(`{"mode":"create","node_pool":"workers"}`))
	if err != nil || got != "cloud.google.com/gke-nodepool=workers" {
		t.Errorf("PoolNodeSelector = %q, %v", got, err)
	}
	for name, d := range map[string]map[string]json.RawMessage{
		"no cluster":         {},
		"no node_pool":       deploymentWith(`{"mode":"create"}`),
		"not a label":        deploymentWith(`{"node_pool":"workers,other=x"}`),
		"not an object":      deploymentWith(`"workers"`),
		"an empty node pool": deploymentWith(`{"node_pool":""}`),
	} {
		if _, err := p.PoolNodeSelector(d); !errors.Is(err, gcp.ErrNodePool) {
			t.Errorf("%s: PoolNodeSelector = %v, want ErrNodePool", name, err)
		}
	}
}
