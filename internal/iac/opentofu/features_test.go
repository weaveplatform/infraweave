package opentofu

import (
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/iac/version"
)

// TestUnitCheckFeatures counts the features the lowest release of each
// constraint has: all seven when nothing is constrained, and none when
// the constraints admit no release.
func TestUnitCheckFeatures(t *testing.T) {
	t.Parallel()
	for s, want := range map[string]int{
		"": 7, "1.12.0": 7, "1.11.0": 6, "~> 1.10.0": 4, "1.9.1": 2, ">= 1.0": 0, "> 2.0, < 1.0": 0,
	} {
		var cs version.Constraints
		if s != "" {
			var err error
			if cs, err = version.ParseConstraints(s); err != nil {
				t.Fatal(err)
			}
		}
		got := 0
		for _, f := range CheckFeatures(cs) {
			if f.Supported {
				got++
			}
		}
		if got != want {
			t.Errorf("%q supports %d features, want %d", s, got, want)
		}
	}
}

// TestUnitCheckFeaturesOrder checks the order and the releases the
// features are answered with.
//
// ref: Spacelift as observed, 2026-12-24
func TestUnitCheckFeaturesOrder(t *testing.T) {
	t.Parallel()
	want := []string{
		"CONCISE 1.10.0", "CONCISE_PLAN 1.7.0", "CPU_PROFILING 1.11.0", "EPHEMERAL_RESOURCES 1.11.0",
		"JSON_INTO 1.12.0", "OTEL_TRACING 1.10.0", "STATE_ENCRYPTION 1.7.0",
	}
	features := CheckFeatures(nil)
	got := make([]string, 0, len(features))
	for _, f := range features {
		got = append(got, string(f.Feature)+" "+f.Required.String())
	}
	if !slices.Equal(got, want) {
		t.Errorf("features = %q, want %q", got, want)
	}
}
