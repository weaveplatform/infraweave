package port

import (
	"slices"
	"testing"
)

func TestUnitCompareVersions(t *testing.T) {
	want := []string{"1.0", "alpha", "v1", "v1.0.0-rc.1", "v1.0.0-rc.2", "v1.0.0", "v1.0.0+build", "v1.9.0", "v1.10.0", "v01.10.0", "v2"}
	got := slices.Clone(want)
	slices.Reverse(got)
	slices.SortFunc(got, CompareVersions)
	want[8], want[9] = want[9], want[8]
	if !slices.Equal(got, want) {
		t.Errorf("sorted = %v, want %v", got, want)
	}
	if CompareVersions("v1", "v1") != 0 || CompareVersions("v1-rc", "v1") != -1 || CompareVersions("v1", "v1-rc") != 1 {
		t.Error("equal names or a pre-release are out of order")
	}
}
