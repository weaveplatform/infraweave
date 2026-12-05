package cloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

func TestUnitWorkerTeardownPreservesDependenciesOnFailure(t *testing.T) {
	t.Parallel()
	failed := errors.New("fixture cleanup failed")
	for _, tc := range []struct {
		name, failAt string
		want         []string
	}{
		{name: "success", want: []string{"deployment", "setup", "cluster"}},
		{name: "deployment failed", failAt: "deployment", want: []string{"deployment"}},
		{name: "setup failed", failAt: "setup", want: []string{"deployment", "setup"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cloud := &journal.Cloud{
				Setup:  json.RawMessage(`{"namespace":"lab-workers"}`),
				Stages: map[string]string{"deployment": "applied", "cluster": "applied"},
			}
			var calls []string
			record := func(stage string) error {
				calls = append(calls, stage)
				if stage == tc.failAt {
					return failed
				}
				return nil
			}
			_, err := downCloud(t.Context(), "fixture", cloud,
				func(_ context.Context, _ string, stage Stage) (terraform.Destroyed, error) {
					return terraform.Destroyed{}, record(string(stage))
				}, func(context.Context, string, *journal.Cloud) error { return record("setup") })
			if !slices.Equal(calls, tc.want) || tc.failAt == "" && err != nil || tc.failAt != "" && !errors.Is(err, failed) {
				t.Fatalf("teardown ran %v, got error %v", calls, err)
			}
		})
	}
}
