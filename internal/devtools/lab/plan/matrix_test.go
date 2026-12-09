package plan

import (
	"testing"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// The matrix names its shards' capability profiles as the catalogue
// defines them: one that runs the Go acceptance packages and one placed in
// the parallel job partitions.
func TestUnitMatrixNamesCatalogueCapabilityProfiles(t *testing.T) {
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	goPackages, err := c.Definition(capabilityprofile.HostingEnvironmentLocalMachine, GoAcceptancePackages)
	if err != nil || goPackages.Runs != capabilityprofile.RunsGoPackages {
		t.Errorf("%s = %+v, %v; want the profile that runs Go packages", GoAcceptancePackages, goPackages, err)
	}
	features, err := c.Definition(capabilityprofile.HostingEnvironmentLocalMachine, ProductFeatureAcceptance)
	if err != nil || features.GherkinPlacement != capabilityprofile.PlacementParallelJobPartitions {
		t.Errorf("%s = %+v, %v; want the profile placed in the parallel job partitions", ProductFeatureAcceptance, features, err)
	}
}
