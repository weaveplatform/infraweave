package auth

import (
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// TestUnitSCIMDepartures checks the recorded departures cover the failed
// checks they name alone, and that a report of no check, a failed check
// no departure covers or a line that is not JSON fails the step.
func TestUnitSCIMDepartures(t *testing.T) {
	departures, err := readDepartures(scimDepartures)
	if err != nil || len(departures) == 0 {
		t.Fatalf("departures = %v, %v", departures, err)
	}
	for _, d := range departures {
		if d.Name == "" || d.Reason == "" || d.ResourceType == "" || len(d.Checks) == 0 || len(d.Attributes) == 0 {
			t.Errorf("departure %+v names no reason or check", d)
		}
	}
	line := func(title, typ, attr, outcome string) string {
		return `{"id":"x","title":"` + title + `","resource_type":"` + typ + `","attribute":"` + attr +
			`","outcome":"` + outcome + `","reason":"r"}` + "\n"
	}
	recorded := line("object_replacement", "User", "nickName", "FAILED") + line("object_creation", "User", "", "PASSED")
	if err := judge([]byte(recorded), departures); err != nil {
		t.Errorf("a recorded departure fails: %v", err)
	}
	for name, report := range map[string]string{
		"no check":       "",
		"unrecorded":     line("object_replacement", "User", "userName", "FAILED"),
		"another type":   line("object_replacement", "Group", "nickName", "FAILED"),
		"not JSON":       "Error: no\n",
		"another check":  line("object_creation", "User", "nickName", "FAILED"),
		"a recorded one": recorded + line("check_remove_attribute", "User", "userName", "FAILED"),
	} {
		if err := judge([]byte(report), departures); !errors.Is(err, harness.ErrStep) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := judge([]byte(strings.Repeat("x", 2<<20)), departures); !errors.Is(err, harness.ErrStep) {
		t.Errorf("a line past the bound = %v", err)
	}
}

// The embedded departures decode strictly: a member the file format does
// not know, at the top or in a departure, and bytes that are not JSON fail
// the step rather than leaving a departure unread.
func TestUnitReadDeparturesDecodesTheEmbeddedFile(t *testing.T) {
	if _, err := readDepartures(scimDepartures); err != nil {
		t.Fatalf("the embedded departures: %v", err)
	}
	for name, raw := range map[string]string{
		"an unknown top member":       `{"departures":[],"extra":true}`,
		"an unknown departure member": `{"departures":[{"name":"n","reason":"r","resourceType":"User","checks":[],"attributes":[],"note":"x"}]}`,
		"not JSON":                    `departures`,
	} {
		if _, err := readDepartures([]byte(raw)); !errors.Is(err, harness.ErrStep) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
