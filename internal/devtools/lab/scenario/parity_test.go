package scenario_test

import (
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitMakeTargetsUseTheGoLab(t *testing.T) {
	raw, err := repofiles.Read(t, "Makefile")
	if err != nil {
		t.Fatal(err)
	}
	makefile := strings.ReplaceAll(string(raw), "\r\n", "\n")
	for target, parts := range map[string][]string{
		"accept":        {"$(LAB) run", "--plan", "PARTITION"},
		"accept-native": {"$(LAB) run native", "--packages"},
		"accept-stress": {"$(MAKE) accept", "INFRAWEAVE_ACCEPT_STRESS"},
	} {
		_, after, ok := strings.Cut(makefile, "\n"+target+":\n")
		recipe, _, _ := strings.Cut(after, "\n\n")
		if !ok || strings.Contains(recipe, "go test") {
			t.Errorf("%s must run through infraweave-lab", target)
		}
		for _, part := range parts {
			if !strings.Contains(recipe, part) {
				t.Errorf("%s omits %s", target, part)
			}
		}
	}
	for _, setting := range append([]string{"INFRAWEAVE_ACCEPT_STRESS ?= " + scenario.DefaultStress}, scenario.FIPSEnv...) {
		if !strings.Contains(strings.ReplaceAll(makefile, " := ", "="), setting) {
			t.Errorf("Makefile omits %s", setting)
		}
	}
}
