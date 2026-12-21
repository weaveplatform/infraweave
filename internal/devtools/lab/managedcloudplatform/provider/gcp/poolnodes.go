package gcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// NodePoolLabel is the label GKE gives each node, valued with its node
// pool's name; the worker pool deployment selects the pool's nodes by it.
const NodePoolLabel = "cloud.google.com/gke-nodepool"

// ErrNodePool is a deployment object whose cluster names no node pool.
var ErrNodePool = errors.New("the deployment's cluster names no node pool")

// nodePoolName is a GKE node pool's name, which is also a valid label
// value.
var nodePoolName = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,38}[a-z0-9])?$`)

var _ provider.PoolNodeWaiter = (*Provider)(nil)

// PoolNodeSelector is NodePoolLabel valued with the deployment's
// cluster.node_pool. GKE creates an autoscaled pool without a node, and
// its autoscaler adds the first only after the create returns.
func (*Provider) PoolNodeSelector(deployment map[string]json.RawMessage) (string, error) {
	var cluster struct {
		NodePool string `json:"node_pool"` //nolint:tagliatelle // the root's variable
	}
	if err := json.Unmarshal(deployment["cluster"], &cluster); err != nil {
		return "", fmt.Errorf("%w: %w", ErrNodePool, err)
	}
	if !nodePoolName.MatchString(cluster.NodePool) {
		return "", fmt.Errorf("%w: cluster.node_pool %q is not a GKE node pool name", ErrNodePool, cluster.NodePool)
	}
	return NodePoolLabel + "=" + cluster.NodePool, nil
}
