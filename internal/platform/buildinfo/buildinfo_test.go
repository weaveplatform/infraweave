package buildinfo

import (
	"crypto/fips140"
	"testing"
)

func TestUnitDefaults(t *testing.T) {
	if Version() != "devel" || Commit() != "" || BuildDate() != "" {
		t.Fatalf("unexpected defaults: %q %q %q", Version(), Commit(), BuildDate())
	}
}

func TestUnitProvenanceNamesTheCommitAndTheFIPSModeAndModule(t *testing.T) {
	got := Provenance()
	if len(got) != 6 || got[0] != "commit" || got[2] != "fips140" || got[4] != "fips140_module" {
		t.Fatalf("provenance = %v", got)
	}
	if got[1] != Commit() {
		t.Errorf("commit = %v, want %q", got[1], Commit())
	}
	want := "off"
	if fips140.Enforced() {
		want = "only"
	} else if fips140.Enabled() {
		want = "on"
	}
	if got[3] != want {
		t.Errorf("fips140 = %v, want %q", got[3], want)
	}
	if got[5] != fips140.Version() {
		t.Errorf("fips140_module = %v, want %q", got[5], fips140.Version())
	}
}

func TestUnitFIPSModeNamesWhatTheRuntimeReports(t *testing.T) {
	for _, tc := range []struct {
		enforced, enabled bool
		want              string
	}{{false, false, "off"}, {false, true, "on"}, {true, true, "only"}} {
		if got := fipsMode(tc.enforced, tc.enabled); got != tc.want {
			t.Errorf("fipsMode(%v, %v) = %q, want %q", tc.enforced, tc.enabled, got, tc.want)
		}
	}
}
