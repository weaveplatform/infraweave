package stages

import (
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

func TestUnitKeepFreshRetriesAFailedRefresh(t *testing.T) {
	r := newRun(t, "east")
	r.engine.refreshInterval = 1
	r.providers["east"].Unavailable("Refresh")
	stop := r.engine.KeepFresh(t.Context())
	r.events.waitFor(t, "refresh east")
	stop()
	stop()
	if got := r.events.all(); got[0] != "refresh east failed" {
		t.Errorf("refreshes %v, want the failure first", got)
	}
	printed := r.progress.String()
	if !strings.Contains(printed, "east     credential refresh failed, retried at the next refresh: cloud unavailable") {
		t.Errorf("the failure was not reported:\n%s", printed)
	}
}

func TestUnitKeepFreshStopWaitsForTheRenewalInFlight(t *testing.T) {
	r := newRun(t, "east")
	r.engine.refreshInterval = 1
	r.engine.Providers = []provider.Provider{counting{Provider: r.providers["east"], events: r.events, hold: true}}
	stop := r.engine.KeepFresh(t.Context())
	r.events.waitFor(t, "refresh east")
	stop()
	// The held refresh ends only when stop cancels its context, so stop
	// returned after it ended, and no renewal started after it.
	if got := r.events.all(); len(got) != 2 || got[1] != "refresh east ended" {
		t.Errorf("events %v, want the one renewal to have ended before stop returned", got)
	}
	if printed := r.progress.String(); strings.Contains(printed, "credential refresh failed") {
		t.Errorf("a refresh cancelled by stop was reported as failed:\n%s", printed)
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
