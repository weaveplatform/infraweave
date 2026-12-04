package deployment

import (
	"errors"
	"strings"
	"testing"
)

func TestUnitSectionAccessorsFailWithoutTheirSection(t *testing.T) {
	for name, d := range map[string]*Deployment{"no lab": nil, "services only": fixtureLab(t)} {
		t.Run(name, func(t *testing.T) {
			if _, err := d.WorkerHosting(); !errors.Is(err, ErrLab) || !strings.Contains(err.Error(), "manifest workers:") {
				t.Fatalf("WorkerHosting: %v", err)
			}
			if _, err := d.PlatformSettings(); !errors.Is(err, ErrLab) || !strings.Contains(err.Error(), "manifest platform:") {
				t.Fatalf("Platform: %v", err)
			}
			if _, err := d.VCSSettings(); !errors.Is(err, ErrLab) || !strings.Contains(err.Error(), "manifest vcs:") {
				t.Fatalf("VCS: %v", err)
			}
			if _, err := d.OpenKubernetes(t.Context()); !errors.Is(err, ErrLab) || !strings.Contains(err.Error(), "manifest kubernetes:") {
				t.Fatalf("Kubernetes: %v", err)
			}
		})
	}
}

func TestUnitSectionAccessorsReturnCopies(t *testing.T) {
	m := fixtureDeployment(t, "deployment-multicloud.json")
	m.VCS = &VCSLab{PublicURL: "https://lab.example.test", GitHub: &GitHubApp{Ready: "ready", ParkedURL: "https://parked.example.test"}}
	d := m
	hosting, err := d.WorkerHosting()
	if err != nil || len(hosting) != 3 || hosting[2].Provider != "google" || hosting[2].Pools[0] != "stable" {
		t.Fatalf("WorkerHosting = %+v, %v", hosting, err)
	}
	hosting[0].Provider = "changed"
	platform, err := d.PlatformSettings()
	if err != nil || platform.Provider != "aws" || platform.KeyFiles["admin"] != "/lab/run/onboarding/admin.json" {
		t.Fatalf("Platform = %+v, %v", platform, err)
	}
	platform.KeyFiles["admin"] = "changed"
	vcs, err := d.VCSSettings()
	if err != nil || vcs.GitHub.Ready != "ready" {
		t.Fatalf("VCS = %+v, %v", vcs, err)
	}
	vcs.GitHub.Ready = "changed"
	if m.Workers[0].Provider != "aws" || m.Platform.KeyFiles["admin"] == "changed" || m.VCS.GitHub.Ready != "ready" {
		t.Fatal("a caller changed the borrowed deployment")
	}
	m.VCS.GitHub = nil
	if vcs, err := d.VCSSettings(); err != nil || vcs.GitHub != nil {
		t.Fatalf("VCS without github = %+v, %v", vcs, err)
	}
}
