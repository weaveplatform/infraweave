package agenttest_test

import (
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/agent/agenttest"
)

func TestUnitMetricFaults(t *testing.T) {
	got := agenttest.Faults(map[string]float64{
		"infraweave.launcher.polls{outcome=ok}": 1, "infraweave.launcher.runs{reason=exited,run=x}": 1, "polls{}": 1,
	}, "infraweave.launcher.polls{outcome}", "infraweave.launcher.runs{reason}")
	want := []string{
		"infraweave.launcher.runs{reason,run} is not in the list",
		"polls{} is not named infraweave.<area>.<name>", "polls{} is not in the list",
		"infraweave.launcher.runs{reason} has no series",
	}
	if !slices.Equal(got, want) {
		t.Errorf("faults %q, want %q", got, want)
	}
}
