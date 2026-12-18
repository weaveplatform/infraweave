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

// federationRows counts the feature's example rows by credential issuing
// path, worker pool cloud, run-deploys-into cloud and verdict, failing
// the test for a row that does not name each dimension once with one of
// its values, or names no verdict.
func federationRows(t *testing.T) (map[string]int, int) {
	t.Helper()
	features, err := godog.TestSuite{Options: &godog.Options{Paths: []string{federationFeature}}}.RetrieveFeatures()
	if err != nil {
		t.Fatal(err)
	}
	values := map[string][]string{
		capabilityprofile.DimensionCredentialIssuingPath: capabilityprofile.CredentialIssuingPaths,
		capabilityprofile.DimensionWorkerPoolCloud:       capabilityprofile.WorkerPoolClouds,
		capabilityprofile.DimensionRunDeploysIntoCloud:   capabilityprofile.WorkerPoolClouds,
	}
	seen, rows := map[string]int{}, 0
	for _, f := range features {
		for _, p := range f.Pickles {
			rows++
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
			seen[strings.Join([]string{
				strings.Join(named[capabilityprofile.DimensionCredentialIssuingPath], ","),
				strings.Join(named[capabilityprofile.DimensionWorkerPoolCloud], ","),
				strings.Join(named[capabilityprofile.DimensionRunDeploysIntoCloud], ","), verdict,
			}, " ")]++
		}
	}
	return seen, rows
}

// Each example row names its credential issuing path, worker pool cloud
// and run-deploys-into cloud once, with a value of the dimension, and the
// feature holds a granted and a refused row of each of the 27
// combinations: 54 rows.
func TestUnitEveryFederationExampleNamesItsThreeDimensions(t *testing.T) {
	_, rows := federationRows(t)
	want := 2 * len(capabilityprofile.CredentialIssuingPaths) * len(capabilityprofile.WorkerPoolClouds) * len(capabilityprofile.WorkerPoolClouds)
	if rows != want {
		t.Errorf("%s holds %d example rows, want %d", federationFeature, rows, want)
	}
}

// Every combination of credential issuing path, worker pool cloud and
// run-deploys-into cloud has exactly one example row under a granting
// outline and one under a refusing outline.
func TestUnitTheGridHasAGrantingAndARefusingExampleForEveryCombination(t *testing.T) {
	seen, _ := federationRows(t)
	for _, path := range capabilityprofile.CredentialIssuingPaths {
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
