package managedcloudplatform

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
)

// A capability profile's go test gets every worker pool cloud's provider
// environment: its kubeconfigs' credential plugins run with the test's
// environment, so the aws plugin needs the web identity token file the aws
// provider keeps fresh, as a grant step needs azure's. The fake marks
// itself in its directories variable.
func TestUnitEachCapabilityProfileTestHoldsEveryWorkerPoolCloudsProviderEnvironment(t *testing.T) {
	h := newWholeRun(t, nil)
	if _, err := h.run(t); err != nil {
		t.Fatal(err)
	}
	want := h.env.env.ManagedCloudPlatform.WorkerPoolClouds
	for _, name := range standInProfiles {
		var directories map[string]string
		for _, kv := range h.profiles.env[name] {
			if v, ok := strings.CutPrefix(kv, "TF_VAR_"+fake.CloudDirectoriesVariable+"="); ok {
				if err := json.Unmarshal([]byte(v), &directories); err != nil {
					t.Fatal(err)
				}
			}
		}
		got := slices.Sorted(maps.Keys(directories))
		if !slices.Equal(got, slices.Sorted(slices.Values(want))) {
			t.Errorf("%s's go test holds the providers' environments of %v, want every worker pool cloud's: %v", name, got, want)
		}
	}
}

// keepFresh renews each worker pool cloud's credentials as it starts, and
// reports a renewal that failed rather than stopping the run.
func TestUnitTheCapabilityProfilesRenewTheCloudsCredentials(t *testing.T) {
	h := newWholeRun(t, nil)
	var out bytes.Buffer
	lab := h.lab
	lab.Progress = evidence.NewProgress(&out, &evidence.Redactor{})
	h.env.fakes.Providers["azure"].Unavailable("Refresh")
	w := &wholeRun{p: h.inv.platform, l: lab, env: h.env.env}
	w.keepFresh(t.Context())()
	if !strings.Contains(out.String(), "azure") || !strings.Contains(out.String(), "credential refresh failed") {
		t.Errorf("a failed renewal printed %q", out.String())
	}
}
