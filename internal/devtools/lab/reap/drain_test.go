package reap_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
)

// drainingCloud is a fake cloud whose worker cluster's node pools are
// drained before the cluster goes, as gcp's are; settle is how long its
// instance groups take to be stable. Each drain records whether the
// cluster still stood when it began.
type drainingCloud struct {
	*fake.Provider
	cloud  *fake.Cloud
	settle time.Duration

	mu      sync.Mutex
	drained []string
	stood   []bool
}

var _ provider.NodePoolDrainer = (*drainingCloud)(nil)

func (d *drainingCloud) DrainNodePools(ctx context.Context, _ provider.Identifiers, owner string) error {
	records, err := d.cloud.List()
	if err != nil {
		return err //nolint:wrapcheck // the fake's own error
	}
	d.mu.Lock()
	d.drained = append(d.drained, owner)
	d.stood = append(d.stood, slices.ContainsFunc(records, func(r fake.Record) bool { return r.Kind == fake.KindCluster }))
	d.mu.Unlock()
	select {
	case <-time.After(d.settle):
		return nil
	case <-ctx.Done():
		return fmt.Errorf("the node pool instance groups are not stable: zone-a/gke-workers-grp: %w", ctx.Err())
	}
}

func drainingFixture(t *testing.T, settle time.Duration) (*fixture, *drainingCloud) {
	t.Helper()
	f := newFixture(t)
	cloud := clouds[0]
	d := &drainingCloud{Provider: f.providers[cloud], cloud: f.clouds[cloud], settle: settle}
	f.registry.Register(d)
	return f, d
}

// The reaper's teardown of a run drains its worker cluster's node pools
// while the cluster still stands, before its destroy, and the run is
// reaped.
func TestUnitReapDrainsAWorkerClustersNodePoolsBeforeItsDestroy(t *testing.T) {
	t.Parallel()
	f, d := drainingFixture(t, 5*time.Minute)
	owner := f.provision(t, "", pastTTL)
	var r reap.Report
	synctest.Test(t, func(t *testing.T) { r = f.reap(t) })
	reaped(t, f, r, owner)
	if !slices.Equal(d.drained, []string{owner}) || !slices.Equal(d.stood, []bool{true}) {
		t.Errorf("drains %v, the cluster standing %v; want one for %s before the cluster's destroy", d.drained, d.stood, owner)
	}
}

// Instance groups that never settle fail the reaped owner, naming the
// group, and the reap still ends within its bound.
func TestUnitReapOfInstanceGroupsThatNeverSettleFailsTheOwnerNamingThem(t *testing.T) {
	t.Parallel()
	f, _ := drainingFixture(t, 48*time.Hour)
	owner := f.provision(t, "", pastTTL)
	var r reap.Report
	var took time.Duration
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		r, _ = reap.Reap(t.Context(), f.settings, f.tools)
		took = time.Since(started)
	})
	o := ownerOf(t, r, owner)
	if !strings.Contains(o.Error, "zone-a/gke-workers-grp") {
		t.Errorf("the owner's failure %q does not name the instance group", o.Error)
	}
	if took > f.settings.Bound {
		t.Errorf("the reap took %s, past its bound %s", took, f.settings.Bound)
	}
}
