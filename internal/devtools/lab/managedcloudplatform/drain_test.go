package managedcloudplatform

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
)

// drainingProvider is a fake cloud whose worker cluster's node pools are
// drained before its destroy, as gcp's are: each drain is an event, and
// settle is how long its instance groups take to be stable, past which
// the drain fails naming the group that is not.
type drainingProvider struct {
	*fake.Provider
	events *events
	settle time.Duration
	// asked is each drain's owner and how long its context had.
	asked []string
	bound []time.Duration
}

var _ provider.NodePoolDrainer = (*drainingProvider)(nil)

func (d *drainingProvider) DrainNodePools(ctx context.Context, _ provider.Identifiers, owner string) error {
	started := time.Now()
	deadline, _ := ctx.Deadline()
	d.asked, d.bound = append(d.asked, owner), append(d.bound, deadline.Sub(started))
	d.events.add(d.ID() + " drain")
	select {
	case <-time.After(d.settle):
		return nil
	case <-ctx.Done():
		return fmt.Errorf("the node pool instance groups are not stable: %s-a/gke-workers-grp: %w", d.ID(), ctx.Err())
	}
}

// draining makes gcp's provider in r drain its node pools in settle.
func draining(r *teardownRun, settle time.Duration) *drainingProvider {
	d := &drainingProvider{Provider: r.providers["gcp"], events: r.events, settle: settle}
	r.platform.Providers.Register(d)
	return d
}

// A cloud whose provider drains node pools has them drained, for the
// run's owner, before its worker cluster is destroyed and after its pool
// deployment; the destroy has what the drain left of the stage's bound,
// and a cloud that does not drain is destroyed as before.
func TestUnitAWorkerClustersNodePoolsAreDrainedBeforeItsDestroy(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	d := draining(r, 10*time.Minute)
	var c journal.Cleanup
	var err error
	synctest.Test(t, func(t *testing.T) {
		c, err = r.down(t, DownOptions{})
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.asked) != 1 || d.asked[0] != r.owner || d.bound[0] != gcpWorkerClusterDestroyBound {
		t.Errorf("drains %v within %v, want one for %s within %s", d.asked, d.bound, r.owner, gcpWorkerClusterDestroyBound)
	}
	pool, drain, destroy := r.events.index("gcp/pool-deployment destroy"), r.events.index("gcp drain"), r.events.index("gcp/cluster destroy")
	if pool < 0 || drain < pool || destroy < drain {
		t.Errorf("events %v, want the pool deployment's destroy, the drain, then the cluster's destroy", r.events.list)
	}
	bounds := r.router.destroyBounds()
	if got, want := bounds["gcp/cluster"], gcpWorkerClusterDestroyBound-10*time.Minute; got != want {
		t.Errorf("gcp's cluster destroyed within %s, want the %s the drain left", got, want)
	}
	if got := bounds["aws/cluster"]; got != 15*time.Minute {
		t.Errorf("aws's cluster destroyed within %s, want its whole bound", got)
	}
	if got := cloudOf(t, c, "gcp").Stages["worker-cluster"]; got.State != stages.Destroyed || !got.EmptyState {
		t.Errorf("gcp worker-cluster: %+v", got)
	}
	if !strings.Contains(r.progress.String(), "node pools: scaling the instance groups to 0") {
		t.Errorf("the progress does not name the drain: %s", r.progress.String())
	}
}

// Instance groups that never settle fail the worker cluster's stage once
// its bound ends, naming the group; the cluster is never destroyed but
// read back as kept, and the other clouds still pass.
func TestUnitInstanceGroupsThatNeverSettleFailTheClusterWithinItsBound(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	d := draining(r, 24*time.Hour)
	var c journal.Cleanup
	var err error
	var took time.Duration
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		c, err = r.down(t, DownOptions{})
		took = time.Since(started)
	})
	errorIs(t, err, ErrCleanup)
	if len(d.bound) != 1 || d.bound[0] != gcpWorkerClusterDestroyBound || took > LongestTeardown() {
		t.Errorf("the drain had %v and the teardown took %s, want %s within %s", d.bound, took, gcpWorkerClusterDestroyBound, LongestTeardown())
	}
	if r.events.index("gcp/cluster destroy") >= 0 {
		t.Error("the cluster was destroyed with its instance groups unstable")
	}
	gcp := cloudOf(t, c, "gcp")
	if !strings.Contains(gcp.Error, "gcp worker-cluster") || !strings.Contains(gcp.Error, "gcp-a/gke-workers-grp") {
		t.Errorf("gcp's failure %q does not name the stage and the group", gcp.Error)
	}
	if got := gcp.Stages["worker-cluster"]; got.State != stages.Kept || got.EmptyState {
		t.Errorf("gcp worker-cluster: %+v, want kept", got)
	}
	for _, cloud := range []string{"aws", "azure"} {
		if cc := cloudOf(t, c, cloud); !cc.Passed {
			t.Errorf("%s's cleanup %+v", cloud, cc)
		}
	}
}
