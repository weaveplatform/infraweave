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

// Each read of a stage's outputs renews every provider's credentials
// before Terraform reads the backend, so a read long after the last apply
// still carries a fresh token; a renewal that fails stops the read.
func TestUnitOutputReadsRenewTheCredentialsFirst(t *testing.T) {
	r := newRun(t, "east")
	st := hostingStage()
	if err := r.apply(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	reads := map[string]func() error{
		"output":  func() error { _, err := r.engine.Output(t.Context(), st, "inventory"); return err },
		"outputs": func() error { _, err := r.engine.Outputs(t.Context(), st); return err },
		"values":  func() error { _, err := r.engine.Values(t.Context(), st); return err },
	}
	for name, read := range reads {
		before := len(r.events.all())
		if err := read(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := r.events.all()[before:]; len(got) != 2 || got[0] != "refresh east" || got[1] != "hosting output" {
			t.Errorf("%s ran %v, want the refresh and then the output", name, got)
		}
	}
	for name, read := range reads {
		r.providers["east"].Unavailable("Refresh")
		if err := read(); err == nil || !strings.Contains(err.Error(), "refresh east credentials") {
			t.Errorf("%s with a failed renewal = %v", name, err)
		}
	}
}
