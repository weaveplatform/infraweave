package acceptance

import (
	"slices"
	"strings"
	"testing"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// federationFeature holds the cloud-credential-federation capability
// profile's gherkin feature scenarios, which run on both targets.
const federationFeature = "features/cloud/cloud_credential_federation.feature"

// The verdict a federation scenario proves, by its @case: tag.
const (
	caseSuccess = "@case:success"
	caseFailure = "@case:failure"
)

func TestUnitTheFederationFeatureUsesNoProcessOnlyStep(t *testing.T) {
	uses, err := harness.ProcessOnlyUses([]string{federationFeature}, "", areas)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range uses {
		t.Error(u)
	}
	features, err := godog.TestSuite{Options: &godog.Options{Paths: []string{federationFeature}, Tags: deployedTag}}.RetrieveFeatures()
	if err != nil {
		t.Fatal(err)
	}
	if len(features) != 1 || len(features[0].Pickles) == 0 {
		t.Fatalf("%s holds no %s scenario", federationFeature, deployedTag)
	}
}

// Each example row names its credential issuing path, worker pool cloud
// and run-deploys-into cloud once, with a value of the dimension, and
// each credential issuing path the feature proves has a granted and a
// refused row for every pair of worker pool cloud and target cloud.
func TestUnitEveryFederationExampleNamesItsThreeDimensions(t *testing.T) {
	features, err := godog.TestSuite{Options: &godog.Options{Paths: []string{federationFeature}}}.RetrieveFeatures()
	if err != nil {
		t.Fatal(err)
	}
	values := map[string][]string{
		capabilityprofile.DimensionCredentialIssuingPath: capabilityprofile.CredentialIssuingPaths,
		capabilityprofile.DimensionWorkerPoolCloud:       capabilityprofile.WorkerPoolClouds,
		capabilityprofile.DimensionRunDeploysIntoCloud:   capabilityprofile.WorkerPoolClouds,
	}
	seen := map[string]int{}
	paths := map[string]bool{}
	for _, f := range features {
		for _, p := range f.Pickles {
			named := map[string][]string{}
			verdict := ""
			for _, tag := range p.Tags {
				if tag.Name == caseSuccess || tag.Name == caseFailure {
					verdict = tag.Name
				}
				dimension, value, ok := strings.Cut(strings.TrimPrefix(tag.Name, "@"), ":")
				if _, known := values[dimension]; ok && known {
					named[dimension] = append(named[dimension], value)
				}
			}
			for dimension, allowed := range values {
				if got := named[dimension]; len(got) != 1 || !slices.Contains(allowed, got[0]) {
					t.Errorf("%q names the %s %v, want one of %v", p.Name, dimension, got, allowed)
				}
			}
			if verdict == "" {
				t.Errorf("%q names no %s or %s", p.Name, caseSuccess, caseFailure)
			}
			if len(named[capabilityprofile.DimensionCredentialIssuingPath]) == 1 {
				paths[named[capabilityprofile.DimensionCredentialIssuingPath][0]] = true
			}
			seen[strings.Join([]string{
				strings.Join(named[capabilityprofile.DimensionCredentialIssuingPath], ","),
				strings.Join(named[capabilityprofile.DimensionWorkerPoolCloud], ","),
				strings.Join(named[capabilityprofile.DimensionRunDeploysIntoCloud], ","), verdict,
			}, " ")]++
		}
	}
	if len(paths) == 0 {
		t.Fatalf("%s proves no credential issuing path", federationFeature)
	}
	for path := range paths {
		for _, pool := range capabilityprofile.WorkerPoolClouds {
			for _, target := range capabilityprofile.WorkerPoolClouds {
				for _, verdict := range []string{caseSuccess, caseFailure} {
					if n := seen[path+" "+pool+" "+target+" "+verdict]; n != 1 {
						t.Errorf("%s on a %s pool into %s has %d %s rows, want 1", path, pool, target, n, verdict)
					}
				}
			}
		}
	}
}
