package k8spin

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

// anchor is the module whose version in Helm's go.mod names the Kubernetes
// minor; every other k8s.io module with v0 releases ships in lockstep with it.
const anchor = "k8s.io/client-go"

// ErrNoClientGo reports a Helm go.mod that does not require client-go, so
// there is no minor to hold the other modules at.
var ErrNoClientGo = errors.New("helm go.mod does not require " + anchor)

// Pins returns the module@vMAJOR.MINOR queries that hold the repository's
// k8s.io modules at the minor Helm's go.mod requires of client-go.
func Pins(repoGoMod, helmGoMod []byte) ([]string, error) {
	helm, err := modfile.ParseLax("helm/go.mod", helmGoMod, nil)
	if err != nil {
		return nil, fmt.Errorf("parse helm go.mod: %w", err)
	}
	minor := ""
	for _, r := range helm.Require {
		if r.Mod.Path == anchor {
			minor = semver.MajorMinor(r.Mod.Version)
		}
	}
	if minor == "" {
		return nil, ErrNoClientGo
	}
	repo, err := modfile.ParseLax("go.mod", repoGoMod, nil)
	if err != nil {
		return nil, fmt.Errorf("parse go.mod: %w", err)
	}
	var pins []string
	for _, r := range repo.Require {
		// Modules without releases (kube-openapi, utils) carry pseudo-versions
		// of v0.0.0, which have no lockstep minor to hold.
		if strings.HasPrefix(r.Mod.Path, "k8s.io/") && semver.Major(r.Mod.Version) == "v0" && !strings.HasPrefix(r.Mod.Version, "v0.0.0-") {
			pins = append(pins, r.Mod.Path+"@"+minor)
		}
	}
	return pins, nil
}
