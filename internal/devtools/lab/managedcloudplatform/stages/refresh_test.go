package stages

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUnitKeepFreshRetriesAFailedRefresh(t *testing.T) {
	r := newRun(t, "east")
	r.engine.refreshInterval = time.Millisecond
	r.providers["east"].Unavailable("Refresh")
	stop := r.engine.KeepFresh(t.Context())
	eventually(t, "a refresh after the failed one", func() bool {
		return slices.Contains(r.events.all(), "refresh east")
	})
	stop()
	stop()
	got := r.events.all()
	if got[0] != "refresh east failed" {
		t.Errorf("refreshes %v, want the failure first", got)
	}
	printed := r.progress.String()
	if !strings.Contains(printed, "east     credential refresh failed, retried at the next refresh: cloud unavailable") {
		t.Errorf("the failure was not reported:\n%s", printed)
	}
	after := len(r.events.all())
	time.Sleep(5 * time.Millisecond)
	if n := len(r.events.all()); n != after {
		t.Errorf("refreshes went on after stop: %d, then %d", after, n)
	}
}

func TestUnitKeepFreshDefaultsToItsInterval(t *testing.T) {
	r := newRun(t, "east")
	stop := r.engine.KeepFresh(t.Context())
	stop()
	if got := r.events.all(); len(got) != 0 {
		t.Errorf("refreshed %v before the first interval passed", got)
	}
}
