package workers

import (
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

func TestUnitAnAttachedPoolStepFailsNamingTheCloudWithoutAPool(t *testing.T) {
	t.Parallel()
	manifest := &deployment.Manifest{Workers: []deployment.WorkerHosting{
		{Provider: "aws", Pools: []string{"01JPOOLAWS0000000000000000"}, Kubeconfig: "/run/aws/kubeconfig.json"},
		{Provider: "azure", Pools: []string{"01JPOOLAZURE00000000000000", "01JPOOLAZURE00000000000001"}, Kubeconfig: "/run/azure/kubeconfig.json"},
	}}
	for _, tc := range []struct {
		name     string
		manifest *deployment.Manifest
		n        int
		cloud    string
		want     string
	}{
		{"no workers section", nil, 1, "aws", "this run deployed no managed cloud workers"},
		{"no entry for the cloud", manifest, 1, "gcp", "the run attached no pool on the worker pool cloud gcp, so no pool 1"},
		{"no such pool", manifest, 3, "azure", "the worker pool cloud azure attached 2 pools, so no pool 3"},
		{"pool zero", manifest, 0, "aws", "the worker pool cloud aws attached 1 pools, so no pool 0"},
	} {
		w := &harness.World{Suite: &harness.Suite{Deployment: tc.manifest}, IDs: map[string]string{}}
		err := (&attachedSteps{w: w}).attached("pool", tc.n, tc.cloud)
		if !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), tc.cloud) {
			t.Errorf("%s: %v; want %q", tc.name, err, tc.want)
		}
		if len(w.IDs) != 0 {
			t.Errorf("%s kept %v", tc.name, w.IDs)
		}
	}
	w := &harness.World{Suite: &harness.Suite{Deployment: manifest}}
	if err := (&attachedSteps{w: w}).attached("second", 2, "azure"); err != nil {
		t.Fatal(err)
	}
	if w.IDs["second"] != "01JPOOLAZURE00000000000001" || w.IDs["second.kubeconfig"] != "/run/azure/kubeconfig.json" {
		t.Errorf("kept %v", w.IDs)
	}
	if got := w.Resolve("{second} {second.kubeconfig}"); got != "01JPOOLAZURE00000000000001 /run/azure/kubeconfig.json" {
		t.Errorf("resolved %q", got)
	}
	if err := (&attachedSteps{w: w}).connected(t.Context(), "h", 1, "absent", "A"); !errors.Is(err, harness.ErrStep) ||
		!strings.Contains(err.Error(), `no pool "absent"`) {
		t.Errorf("an unkept pool = %v", err)
	}
}
