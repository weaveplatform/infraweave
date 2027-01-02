package labrepo

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// TestUnitFromEnv checks that FromEnv reads every variable and names
// each required one that is unset.
func TestUnitFromEnv(t *testing.T) {
	for v, value := range map[string]string{
		EnvHost: "https://gitlab.example", EnvUser: "", EnvToken: "tok", EnvNamespace: "lab",
		EnvRepository: "infra", EnvOther: "other", EnvCAFile: "",
	} {
		t.Setenv(v, value)
	}
	lab, err := FromEnv(EnvHost, EnvToken, EnvNamespace, EnvRepository, EnvOther)
	if err != nil || lab != (Lab{
		Host: "https://gitlab.example", Token: "tok", Namespace: "lab",
		Repository: "infra", Other: "other",
	}) {
		t.Errorf("FromEnv = %+v, %v", lab, err)
	}
	_, err = FromEnv(EnvUser, EnvToken, EnvCAFile)
	if !errors.Is(err, ErrNotConfigured) ||
		!strings.HasSuffix(err.Error(), EnvUser+", "+EnvCAFile+" unset") ||
		strings.Contains(err.Error(), "tok") {
		t.Errorf("FromEnv with two unset = %v", err)
	}
}

// Changed is sorted and holds File, which Head changes.
func TestUnitChanged(t *testing.T) {
	changed := Changed()
	if !slices.IsSorted(changed) || !slices.Contains(changed, File) {
		t.Errorf("Changed = %q", changed)
	}
}
