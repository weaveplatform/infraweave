package deployment

import (
	"errors"
	"strings"
	"testing"
)

func TestUnitSectionAccessorsFailWithoutTheirSection(t *testing.T) {
	for name, m := range map[string]*Manifest{"no manifest": nil, "services only": fixture(t, "manifest-services.json")} {
		t.Run(name, func(t *testing.T) {
			if _, err := m.WorkerHosting(); !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "manifest workers:") {
				t.Fatalf("WorkerHosting: %v", err)
			}
			if _, err := m.DeployedPlatform(); !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "manifest platform:") {
				t.Fatalf("DeployedPlatform: %v", err)
			}
			if _, err := m.DeployedVCS(); !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "manifest vcs:") {
				t.Fatalf("DeployedVCS: %v", err)
			}
		})
	}
}

func TestUnitSectionAccessorsReturnCopies(t *testing.T) {
	m := fixture(t, "manifest-multicloud.json")
	m.VCS = &VCS{PublicURL: "https://lab.example.test", GitHub: &GitHubApp{Ready: "ready", ParkedURL: "https://parked.example.test"}}
	hosting, err := m.WorkerHosting()
	if err != nil || len(hosting) != 3 || hosting[2].Provider != "google" || hosting[2].Pools[0] != "stable" {
		t.Fatalf("WorkerHosting = %+v, %v", hosting, err)
	}
	hosting[0].Provider = "changed"
	platform, err := m.DeployedPlatform()
	if err != nil || platform.Provider != "aws" || platform.KeyFiles["admin"] != "/lab/run/onboarding/admin.json" {
		t.Fatalf("DeployedPlatform = %+v, %v", platform, err)
	}
	platform.KeyFiles["admin"] = "changed"
	vcs, err := m.DeployedVCS()
	if err != nil || vcs.GitHub.Ready != "ready" {
		t.Fatalf("DeployedVCS = %+v, %v", vcs, err)
	}
	vcs.GitHub.Ready = "changed"
	if m.Workers[0].Provider != "aws" || m.Platform.KeyFiles["admin"] == "changed" || m.VCS.GitHub.Ready != "ready" {
		t.Fatal("a caller changed the manifest")
	}
	m.VCS.GitHub = nil
	if vcs, err := m.DeployedVCS(); err != nil || vcs.GitHub != nil {
		t.Fatalf("DeployedVCS without github = %+v, %v", vcs, err)
	}
}
