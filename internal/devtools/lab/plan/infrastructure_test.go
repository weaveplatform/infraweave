package plan

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// Every infrastructure a pull request can run names a package that exists,
// so a change to it selects what runs on it; only the managed cloud
// platform, which a pull request never runs, has none.
func TestUnitEveryRegisteredInfrastructureNamesItsPackage(t *testing.T) {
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

func TestUnitAnInfrastructureWithoutAPackageFailsThePlan(t *testing.T) {
	s := &selected{labPackages: map[string][]cause{}}
	_, err := s.infrastructureCauses(capabilityprofile.InfrastructureManagedCloudPlatform)
	if !errors.Is(err, ErrUnknownInfrastructure) {
		t.Fatalf("infrastructureCauses(managed-cloud-platform) = %v; want ErrUnknownInfrastructure", err)
	}
}
