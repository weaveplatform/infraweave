package capabilityprofile

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Package is one Go package a bootstrapped-cloud-resources profile tests,
// and the go test -run pattern that selects its live-service tests.
type Package struct {
	// Path is the package, ./internal/<path>, relative to the repository.
	Path string `yaml:"path"`
	// Run is the -run pattern, such as ^TestE2ES3Cloud$.
	Run string `yaml:"run"`
}

// Input is one variable a bootstrapped-cloud-resources run hands its go
// test functions: To takes the value of the variable From, which the run
// reads from its own environment, where the GitHub environment's secret of
// the same name puts it.
type Input struct {
	From string `yaml:"from"`
	To   string `yaml:"to"`
}

// The names an identity may take: the writer and the deleter are the
// object store's two least-privilege identities, which the contract holds
// to refusing a delete and to deleting, and ci is the one identity of a
// run whose go test functions do not tell identities apart.
const (
	IdentityWriter  = "writer"
	IdentityDeleter = "deleter"
	IdentityCI      = "ci"
)

// IdentityNames are the names an identity may take.
var IdentityNames = []string{IdentityWriter, IdentityDeleter, IdentityCI}

// Identity is one cloud principal a bootstrapped-cloud-resources run signs
// in as, through the GitHub job's token. Exactly one cloud block is set,
// the hosting environment's; every value in it is the name of a variable
// of the run's environment that holds the identifier, never the identifier
// itself.
type Identity struct {
	Name  string         `yaml:"name"`
	AWS   *AWSIdentity   `yaml:"aws,omitempty"`
	Azure *AzureIdentity `yaml:"azure,omitempty"`
	GCP   *GCPIdentity   `yaml:"gcp,omitempty"`
}

// AWSIdentity names the variables of the IAM role a run assumes and its
// region.
type AWSIdentity struct {
	Role   string `yaml:"role"`
	Region string `yaml:"region"`
}

// AzureIdentity names the variables of the application a run signs in as,
// its tenant and its subscription.
type AzureIdentity struct {
	ClientID       string `yaml:"clientId"`
	TenantID       string `yaml:"tenantId"`
	SubscriptionID string `yaml:"subscriptionId"`
}

// GCPIdentity names the variables of the workload identity provider a run
// exchanges its token at and the service account it impersonates.
type GCPIdentity struct {
	WorkloadIdentityProvider string `yaml:"workloadIdentityProvider"`
	ServiceAccount           string `yaml:"serviceAccount"`
}

// Cloud is the cloud of the identity's one cloud block: aws, azure or gcp,
// or empty when it sets none or more than one.
func (i Identity) Cloud() string {
	var clouds []string
	if i.AWS != nil {
		clouds = append(clouds, "aws")
	}
	if i.Azure != nil {
		clouds = append(clouds, "azure")
	}
	if i.GCP != nil {
		clouds = append(clouds, "gcp")
	}
	if len(clouds) != 1 {
		return ""
	}
	return clouds[0]
}

// Variables are the names of the variables the identity's cloud blocks
// name, in the order of their fields.
func (i Identity) Variables() []string {
	var out []string
	if i.AWS != nil {
		out = append(out, i.AWS.Role, i.AWS.Region)
	}
	if i.Azure != nil {
		out = append(out, i.Azure.ClientID, i.Azure.TenantID, i.Azure.SubscriptionID)
	}
	if i.GCP != nil {
		out = append(out, i.GCP.WorkloadIdentityProvider, i.GCP.ServiceAccount)
	}
	return out
}

// MaxIdentities is the most identities one profile signs in as: the
// object store's writer and deleter.
const MaxIdentities = 2

// PackagePrefix is where every package a bootstrapped-cloud-resources
// profile tests lies: the product's own packages, never the lab's.
const PackagePrefix = "./internal/"

var (
	// variableName is an environment variable's name, as a GitHub secret
	// is named.
	variableName = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	// liveRun is a -run pattern that selects TestE2E go test functions
	// only, anchored at both ends.
	liveRun = regexp.MustCompile(`^\^TestE2E[A-Za-z0-9|()?]+\$$`)
)

// validateBootstrapped holds a bootstrapped-cloud-resources definition to
// running go-packages with its packages, inputs and identities, each
// identity of the hosting environment's cloud, and nothing that selects
// gherkin feature scenarios.
func (d Definition) validateBootstrapped() error {
	gherkin := d.Target != "" || d.GherkinPlacement != "" || d.GherkinTagExpression != "" || d.GherkinFeaturePath != "" ||
		len(d.OptionalVersionControlProviders) > 0
	if d.Runs != RunsGoPackages || gherkin {
		return fmt.Errorf("%w: provisionedTestInfrastructure %s runs %s, with no target, gherkin placement, tag expression, "+
			"feature path or optional version control provider", ErrInvalidDefinition, InfrastructureBootstrappedCloudResources, RunsGoPackages)
	}
	if err := d.validateGoPackages(); err != nil {
		return err
	}
	if err := d.validateInputs(); err != nil {
		return err
	}
	if err := d.validateIdentities(); err != nil {
		return err
	}
	return d.validateRoots()
}

func (d Definition) validateGoPackages() error {
	if len(d.Packages) == 0 {
		return fmt.Errorf("%w: packages: a %s profile lists at least one {path, run}", ErrInvalidDefinition, InfrastructureBootstrappedCloudResources)
	}
	for i, p := range d.Packages {
		rel, ok := strings.CutPrefix(p.Path, "./")
		if !strings.HasPrefix(p.Path, PackagePrefix) || !ok || !cleanRelative(rel) {
			return fmt.Errorf("%w: packages[%d].path: %q is not a clean package path under %s", ErrInvalidDefinition, i, p.Path, PackagePrefix)
		}
		if !liveRun.MatchString(p.Run) {
			return fmt.Errorf("%w: packages[%d].run: %q is not an anchored pattern of TestE2E go test functions, such as ^TestE2ES3Cloud$",
				ErrInvalidDefinition, i, p.Run)
		}
	}
	return nil
}

func (d Definition) validateInputs() error {
	if len(d.Inputs) == 0 {
		return fmt.Errorf("%w: inputs: a %s profile lists at least one {from, to}", ErrInvalidDefinition, InfrastructureBootstrappedCloudResources)
	}
	for i, in := range d.Inputs {
		switch {
		case !variableName.MatchString(in.From):
			return fmt.Errorf("%w: inputs[%d].from: %q is not a variable name", ErrInvalidDefinition, i, in.From)
		case !variableName.MatchString(in.To):
			return fmt.Errorf("%w: inputs[%d].to: %q is not a variable name", ErrInvalidDefinition, i, in.To)
		case slices.ContainsFunc(d.Inputs[:i], func(o Input) bool { return o.To == in.To }):
			return fmt.Errorf("%w: inputs[%d].to: %s is set twice", ErrInvalidDefinition, i, in.To)
		}
	}
	return nil
}

// validateIdentities holds the identities to one or two of IdentityNames,
// each once, since a run's log is named after its identity, and each to
// one cloud block, the hosting environment's, whose every field names a
// variable.
func (d Definition) validateIdentities() error {
	if n := len(d.Identities); n == 0 || n > MaxIdentities {
		return fmt.Errorf("%w: identities: a %s profile signs in as 1 to %d identities, not %d",
			ErrInvalidDefinition, InfrastructureBootstrappedCloudResources, MaxIdentities, n)
	}
	for i, id := range d.Identities {
		switch {
		case !slices.Contains(IdentityNames, id.Name):
			return fmt.Errorf("%w: identities[%d].name: %q is none of %v", ErrInvalidDefinition, i, id.Name, IdentityNames)
		case slices.ContainsFunc(d.Identities[:i], func(o Identity) bool { return o.Name == id.Name }):
			return fmt.Errorf("%w: identities[%d].name: %s is listed twice", ErrInvalidDefinition, i, id.Name)
		case id.Cloud() != d.HostingEnvironment:
			return fmt.Errorf("%w: identities[%d]: %s names one cloud block, %s, the hosting environment's", ErrInvalidDefinition, i, id.Name, d.HostingEnvironment)
		}
		for _, v := range id.Variables() {
			if !variableName.MatchString(v) {
				return fmt.Errorf("%w: identities[%d].%s: %q is not the name of a variable holding the identifier", ErrInvalidDefinition, i, id.Cloud(), v)
			}
		}
	}
	return nil
}
