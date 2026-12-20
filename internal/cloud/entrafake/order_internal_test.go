package entrafake

import (
	"slices"
	"testing"
	"time"
)

// A host clock as coarse as Windows' gives applications created in quick
// succession the same createdDateTime; they still list in creation order.
func TestUnitApplicationsCreatedAtOneInstantListInCreationOrder(t *testing.T) {
	f := New()
	names := []string{"first", "second", "third", "fourth", "fifth"}
	want := make([]string, 0, len(names))
	for _, name := range names {
		want = append(want, f.AddOwned("owner", name).DisplayName)
	}
	instant := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	f.mu.Lock()
	for _, a := range f.apps {
		a.CreatedDateTime = instant
	}
	f.mu.Unlock()
	got := make([]string, 0, len(want))
	for _, a := range f.Applications() {
		got = append(got, a.DisplayName)
	}
	if !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}
}
