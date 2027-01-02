package testselection

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// Every infrastructure a pull request can run names a package that exists,
// so a change to it selects what runs on it; only the managed cloud
// platform, which a pull request never runs, has none.
func TestUnitEveryRegisteredInfrastructureNamesItsPackage(t *testing.T) {
	t.Parallel()
	packages := repofiles.FS(t, platformsDir)
	for infrastructure, name := range infrastructurePackages {
		if info, err := fs.Stat(packages, name); err != nil || !info.IsDir() {
			t.Errorf("infrastructure %s names package %s, which is no directory of %s: %v", infrastructure, name, platformsDir, err)
		}
	}
	for _, infrastructure := range capabilityprofile.Infrastructures {
		if _, ok := infrastructurePackages[infrastructure]; !ok && infrastructure != capabilityprofile.InfrastructureManagedCloudPlatform {
			t.Errorf("infrastructure %s names no package", infrastructure)
		}
	}
}

func TestUnitAnInfrastructureWithoutAPackageFailsTheSelection(t *testing.T) {
	t.Parallel()
	s := &selected{labPackages: map[string][]cause{}}
	_, err := s.infrastructureCauses(capabilityprofile.InfrastructureManagedCloudPlatform)
	if !errors.Is(err, ErrUnknownInfrastructure) {
		t.Fatalf("infrastructureCauses(managed-cloud-platform) = %v; want ErrUnknownInfrastructure", err)
	}
}

// Every infrastructure, the managed cloud platform included, has a package
// directory a scheduled run's inputs start from; an unknown one fails.
func TestUnitEveryInfrastructureHasAPackageDirectory(t *testing.T) {
	t.Parallel()
	packages := repofiles.FS(t, ".")
	for _, infrastructure := range capabilityprofile.Infrastructures {
		dir, err := InfrastructurePackageDir(infrastructure)
		if err != nil {
			t.Errorf("%s: %v", infrastructure, err)
			continue
		}
		if info, err := fs.Stat(packages, dir); err != nil || !info.IsDir() {
			t.Errorf("%s names %s, which is no directory: %v", infrastructure, dir, err)
		}
	}
	if _, err := InfrastructurePackageDir("nowhere"); !errors.Is(err, ErrUnknownInfrastructure) {
		t.Errorf("an unknown infrastructure: %v", err)
	}
}

// The feature files a capability profile runs are those its placement
// group places, as repository paths.
func TestUnitFeaturesRunByAPlacedCapabilityProfile(t *testing.T) {
	t.Parallel()
	c, err := catalog(t)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dir := filepath.Join(root, "test", "acceptance", "features", "vcs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, tag := range map[string]string{"placed.feature": "@vcs-provider-integration", "core.feature": "@postgres"} {
		body := "Feature: f\n  " + tag + "\n  Scenario: s\n    Given x\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f, err := ReadFeatures(root, c.Placement())
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.Definition(capabilityprofile.HostingEnvironmentLocalMachine, "vcs-provider-integration")
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.RunBy(d)
	if err != nil || !slices.Equal(got, []string{"test/acceptance/features/vcs/placed.feature"}) {
		t.Errorf("RunBy = %v, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.feature"), []byte("Feature: f\n  @unlisted\n  Scenario: s\n    Given x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFeatures(root, c.Placement()); err == nil {
		t.Error("a feature with an unlisted tag is read")
	}
}
