package capabilityprofile

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// The dimensions a managed cloud platform profile may declare: each
// narrows its gherkin feature scenarios to those tagged
// @<dimension>:<value>, and its run flag is --<dimension>.
const (
	DimensionWorkerPoolCloud        = "worker-pool-cloud"
	DimensionVersionControlProvider = "version-control-provider"
	DimensionCredentialIssuingPath  = "credential-issuing-path"
	DimensionRunDeploysIntoCloud    = "run-deploys-into-cloud"
)

// Dimensions are the dimension names a capability profile file's
// dimensions key may hold, in the order a combination lists them.
var Dimensions = []string{
	DimensionCredentialIssuingPath, DimensionWorkerPoolCloud, DimensionVersionControlProvider, DimensionRunDeploysIntoCloud,
}

// The credential issuing paths: how a run is handed a cloud credential.
const (
	// CredentialIssuingPathOIDCToken hands the run an OIDC token the
	// platform issues, which the cloud exchanges for a credential.
	CredentialIssuingPathOIDCToken = "infraweave-issued-oidc-token"
	// CredentialIssuingPathServerAssumed has the server assume the
	// cloud role with its own identity and hand the run the credential.
	CredentialIssuingPathServerAssumed = "server-assumed-cloud-role"
	// CredentialIssuingPathWorkerAssumed has the run's worker assume the
	// cloud role with its pool's launcher identity.
	CredentialIssuingPathWorkerAssumed = "worker-assumed-cloud-role"
)

// CredentialIssuingPaths are the credential issuing paths, in the order
// a capability profile file lists them.
var CredentialIssuingPaths = []string{
	CredentialIssuingPathOIDCToken, CredentialIssuingPathServerAssumed, CredentialIssuingPathWorkerAssumed,
}

// dimensionValue is a dimension value: lowercase letters and digits in
// dash-separated words, as a tag's suffix takes it.
var dimensionValue = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// validateDimensions holds the dimensions key to a managed cloud platform
// profile, every name to one of Dimensions and every name's values to
// distinct, well-formed values, at least one.
func (d Definition) validateDimensions() error {
	if len(d.Dimensions) == 0 {
		return nil
	}
	if d.ProvisionedTestInfrastructure != InfrastructureManagedCloudPlatform {
		return fmt.Errorf("%w: dimensions belong to a capability profile on provisionedTestInfrastructure %s, not %s",
			ErrInvalidDefinition, InfrastructureManagedCloudPlatform, d.ProvisionedTestInfrastructure)
	}
	for _, name := range slices.Sorted(maps.Keys(d.Dimensions)) {
		values := d.Dimensions[name]
		if !slices.Contains(Dimensions, name) {
			return fmt.Errorf("%w: dimension %q is none of %v", ErrInvalidDefinition, name, Dimensions)
		}
		if len(values) == 0 {
			return fmt.Errorf("%w: dimension %s has no values", ErrInvalidDefinition, name)
		}
		if err := distinct("dimension "+name+" value", values, dimensionValue); err != nil {
			return err
		}
	}
	return nil
}

// Combination is one value of each dimension a definition declares, by
// dimension name.
type Combination map[string]string

// String is the combination as <dimension>=<value> pairs in the order of
// Dimensions, joined by commas.
func (c Combination) String() string {
	var parts []string
	for _, name := range Dimensions {
		if v, ok := c[name]; ok {
			parts = append(parts, name+"="+v)
		}
	}
	return strings.Join(parts, ",")
}

// Combinations are every combination of the values of the definition's
// dimensions, each dimension narrowed to narrowed's values when narrowed
// names it: the cartesian product, the dimensions in the order of
// Dimensions and each one's values in file order. A definition without
// dimensions has none.
func (d Definition) Combinations(narrowed map[string][]string) []Combination {
	if len(d.Dimensions) == 0 {
		return nil
	}
	out := []Combination{{}}
	for _, name := range Dimensions {
		values, ok := d.Dimensions[name]
		if !ok {
			continue
		}
		if only := narrowed[name]; len(only) > 0 {
			values = slices.DeleteFunc(slices.Clone(values), func(v string) bool { return !slices.Contains(only, v) })
		}
		next := make([]Combination, 0, len(out)*len(values))
		for _, c := range out {
			for _, v := range values {
				n := maps.Clone(c)
				n[name] = v
				next = append(next, n)
			}
		}
		out = next
	}
	return out
}
