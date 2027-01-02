package external

import (
	"errors"
	"strings"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// TestUnitHold fails a run on its first FAILED dependency, holds it while
// one is PENDING, and releases it when each is FINISHED or SKIPPED, as it
// does a run with none.
func TestUnitHold(t *testing.T) {
	for _, c := range []struct {
		name     string
		statuses []Status
		failed   string
		settled  bool
	}{
		{"none", nil, "", true},
		{"done", []Status{Finished, Skipped}, "", true},
		{"pending", []Status{Finished, Pending}, "", false},
		{"failed", []Status{Pending, Failed, Failed}, "d1", false},
	} {
		deps := make([]Dependency, len(c.statuses))
		for i, s := range c.statuses {
			deps[i] = Dependency{ID: "d" + string(rune('0'+i)), Status: s}
		}
		if failed, settled := Hold(deps); failed != c.failed || settled != c.settled {
			t.Errorf("%s: Hold = %q, %t; want %q, %t", c.name, failed, settled, c.failed, c.settled)
		}
	}
}

// TestUnitStatusAndID takes the four statuses and IDs of 1 to MaxID
// characters, counting characters rather than bytes.
func TestUnitStatusAndID(t *testing.T) {
	for _, s := range []Status{Pending, Finished, Failed, Skipped} {
		if !s.Valid() {
			t.Errorf("%s is not valid", s)
		}
	}
	if Status("DONE").Valid() || Status("").Valid() {
		t.Error("an unknown status is valid")
	}
	for id, want := range map[string]bool{
		"":                                 false,
		"a":                                true,
		strings.Repeat("é", MaxID):         true,
		strings.Repeat("a", MaxID+1):       false,
		"ci-" + strings.Repeat("x", MaxID): false,
	} {
		if got := ValidID(id); got != want {
			t.Errorf("ValidID(%d characters) = %t", len([]rune(id)), got)
		}
	}
}

// TestUnitMarkRefusals refuses an ID or a status the operation does not
// take before any transaction, naming each field, and names the action a
// refusal by space lacks.
func TestUnitMarkRefusals(t *testing.T) {
	s := New(Deps{})
	_, err := s.Mark(t.Context(), kernel.Principal{}, "", "DONE")
	inv, ok := errors.AsType[*kernel.Invalid](err)
	if !ok || len(inv.Errors) != 2 || inv.Errors[0].Pointer != "#/path/dependencyId" ||
		inv.Errors[1].Pointer != "/status" {
		t.Fatalf("Mark = %v", err)
	}
	d := &Denied{Action: accessapi.ActionSpaceWrite}
	if !strings.Contains(d.Error(), "SPACE_WRITE") {
		t.Errorf("Denied = %q", d.Error())
	}
}
