package stages

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

const notReadableYet = `example_cluster.workers: Creating...

Error: GET https://cloud.example/clusters/workers: 404 Not Found

  with example_cluster.workers,
  on main.tf line 6, in resource "example_cluster" "workers":
`

// instant gives r's engine a clock its waits advance.
func (r *run) instant() {
	at := time.Unix(0, 0)
	r.engine.now = func() time.Time { return at }
	r.engine.wait = func(_ context.Context, d time.Duration) error { at = at.Add(d); return nil }
}

func TestUnitAnApplyThatMeetsAResourceNotReadableYetRunsAgain(t *testing.T) {
	r := newRun(t, "east")
	r.instant()
	r.terraform.FailNextApplies("cluster", notReadableYet)
	if err := r.apply(t.Context(), clusterStage("east")); err != nil {
		t.Fatal(err)
	}
	applies := r.terraform.verb("apply")
	if len(applies) != 2 || applies[0].spec.Bound != 1200*time.Second || applies[1].spec.Bound != 1170*time.Second {
		t.Errorf("applies %+v, want two within the one bound", applies)
	}
	if got := r.statuses(t)["east"]["worker-cluster"]; got != StatusApplied {
		t.Errorf("the stage is %s", got)
	}
	if !strings.Contains(r.progress.String(), "east worker-cluster: attempt 1 of 3 failed: a resource this apply created is not readable yet; trying again in 30s") {
		t.Errorf("progress:\n%s", r.progress.String())
	}
}

func TestUnitAnApplyWhoseStateWasNotSavedNeverRunsAgain(t *testing.T) {
	r := newRun(t, "east")
	r.instant()
	r.store.refuseKeys(terraform.StateFile)
	r.terraform.FailNextApplies("cluster", notReadableYet)
	if err := r.apply(t.Context(), clusterStage("east")); !errors.Is(err, terraform.ErrFailed) || !errors.Is(err, errRefused) {
		t.Fatalf("err = %v", err)
	}
	if n := len(r.terraform.verb("apply")); n != 1 {
		t.Errorf("%d applies", n)
	}
}

func TestUnitAVersionControlProvidersStageIsLeftToItsCallersRetry(t *testing.T) {
	r := newRun(t, "east")
	r.instant()
	n := 0
	err := r.engine.retry(t.Context(), Stage{Cloud: "github", Role: capabilityprofile.RootVersionControlProvider}, time.Minute, func(time.Duration) error {
		n++
		return &terraform.Failure{Summary: "503 Service Unavailable"}
	})
	if err == nil || n != 1 {
		t.Errorf("%d attempts: %v", n, err)
	}
}

func TestUnitADestroyTheServiceFailedRunsAgain(t *testing.T) {
	r := newRun(t, "east")
	r.instant()
	if err := r.apply(t.Context(), clusterStage("east")); err != nil {
		t.Fatal(err)
	}
	r.terraform.FailNextDestroys(fake.RootCluster, "Error: 503 Service Unavailable")
	got, err := r.engine.Destroy(t.Context(), clusterStage("east"), Destroy{Bound: 10 * time.Minute})
	if err != nil || !got.EmptyState || got.State != Destroyed {
		t.Errorf("destroyed %+v: %v", got, err)
	}
	if n := len(r.terraform.verb("destroy")); n != 2 {
		t.Errorf("%d destroys", n)
	}
}

func TestUnitAWaitEndsWithItsContext(t *testing.T) {
	if err := pause(t.Context(), time.Nanosecond); err != nil {
		t.Error(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := pause(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}
