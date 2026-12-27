package api

import (
	"strings"
	"testing"
)

// TestUnitSampleDenialNamesTheGrant checks that a refusal tells the caller
// what would open the evidence, and names the root space only where its
// administration would.
func TestUnitSampleDenialNamesTheGrant(t *testing.T) {
	for action, want := range map[string]struct {
		text string
		root bool
	}{
		"POLICY_SIMULATE": {"POLICY_SIMULATE", true},
		"SPACE_ADMIN":     {"administration", true},
		"SPACE_READ":      {"SPACE_READ", false},
	} {
		got := (&SampleDenied{Action: action}).Detail()
		if !strings.Contains(got, want.text) || strings.Contains(got, "root space") != want.root {
			t.Errorf("%s: %q", action, got)
		}
	}
}
