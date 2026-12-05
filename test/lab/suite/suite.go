package suite

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Target is what a suite's scenarios run against.
type Target string

const (
	// TargetProcess runs infraweave as subprocesses of the acceptance
	// harness, built from the checkout.
	TargetProcess Target = "process"
	// TargetDeployed runs the @target:deployed features against a platform
	// the suite deploys.
	TargetDeployed Target = "deployed"
)

// Kind is what a suite runs.
type Kind string

const (
	// KindFeatures runs godog features through the acceptance harness.
	KindFeatures Kind = ""
	// KindPackages runs the TestAcc tests beside the code: every one but
	// TestAccFeatures, which runs the features.
	KindPackages Kind = "packages"
	// KindCloudChecks selects the TestE2E package tests and identities for a cloud fixture.
	KindCloudChecks Kind = "cloud-checks"
)

// Kinds are the suite kinds a suite file may name.
var Kinds = []Kind{KindFeatures, KindPackages, KindCloudChecks}

// Clouds are the managed clouds a suite may select, in the order the lab
// provisions them.
var Clouds = []string{"aws", "azure", "google"}

// Platform is where a suite's scenarios run: what infraweave-lab provisions
// before the scenarios start, and so whether a pull request may run the
// suite at all.
type Platform string

const (
	// PlatformContainers runs on the runner's Docker through
	// testcontainers, and provisions nothing beforehand.
	PlatformContainers Platform = "containers"
	// PlatformDockerServices applies Terraform-owned services on the
	// runner's Docker.
	PlatformDockerServices Platform = "dockerservices"
	// PlatformKubeCluster adds a k3s cluster on the runner's Docker to the
	// Docker services.
	PlatformKubeCluster Platform = "kubecluster"
	// PlatformVCS reaches repositories on the hosted VCS providers.
	PlatformVCS Platform = "vcs"
	// PlatformAWS, PlatformAzure and PlatformGoogle deploy the platform and
	// the worker pools on one managed cloud.
	PlatformAWS    Platform = "aws"
	PlatformAzure  Platform = "azure"
	PlatformGoogle Platform = "google"
	// PlatformMulticloud registers every managed cloud's pools with one
	// platform.
	PlatformMulticloud Platform = "multicloud"
)

// Platforms are the platforms a suite file may name.
var Platforms = []Platform{
	PlatformContainers, PlatformDockerServices, PlatformKubeCluster, PlatformVCS,
	PlatformAWS, PlatformAzure, PlatformGoogle, PlatformMulticloud,
}

// RunnerLocal reports whether the platform runs entirely on the CI runner.
// Only such a suite may run on a pull request or in the merge queue; every
// other one needs outside infrastructure and runs on its own cadence.
func (p Platform) RunnerLocal() bool {
	return p == PlatformContainers || p == PlatformDockerServices || p == PlatformKubeCluster
}

// Suite is one file of test/lab/suites: what infraweave-lab run <name> runs.
type Suite struct {
	// Name is the file's base name without .yaml.
	Name string `yaml:"-"`
	// Kind is what the suite runs: empty runs godog features through the
	// acceptance harness, packages the native TestAcc tests. A suite of kind
	// packages names its platform alone.
	Kind Kind `yaml:"kind,omitempty"`
	// Target is what a features suite's scenarios run against.
	Target Target `yaml:"target,omitempty"`
	// Partition is the partition whose scenarios the suite runs; empty runs
	// every scenario outside the labs.
	Partition string `yaml:"partition,omitempty"`
	// Tags is a Cucumber tag expression that narrows the partition.
	Tags string `yaml:"tags,omitempty"`
	// Features is the feature directory or file, relative to test/acceptance.
	Features string `yaml:"features,omitempty"`
	// Platform is where the scenarios run.
	Platform Platform `yaml:"platform"`
	// Roots are the Terraform root directories, relative to the repository,
	// that the suite applies; a change under one selects the suite.
	Roots []string `yaml:"roots,omitempty"`
	// Clouds, HostCloud and Bounds are set together, by a managed cloud
	// suite only.
	Clouds []string `yaml:"clouds,omitempty"`
	// HostCloud is the cloud whose platform every cloud's pools register
	// with; a suite of one cloud may leave it to PlatformCloud.
	HostCloud string  `yaml:"hostCloud,omitempty"`
	Bounds    *Bounds `yaml:"bounds,omitempty"`
	// Optional names the providers whose missing prerequisites skip their
	// run, reported as skipped; every other provider is required.
	Optional []string `yaml:"optional,omitempty"`
	// Checks names the package tests, fixture outputs and test principals.
	Checks map[string]CloudChecks `yaml:"checks,omitempty"`
	// Digest is the SHA-256 of the file, which a deployment journal records.
	Digest string `yaml:"-"`
}

// CloudChecks declares the exact Go tests a fixture supplies for a cloud.
type CloudChecks struct {
	Packages   map[string][]string `yaml:"packages"`
	Outputs    []string            `yaml:"outputs"`
	Identities []string            `yaml:"identities"`
}

// Bounds are the resource, cost and time limits of a managed cloud suite.
type Bounds struct {
	Parallelism      int `yaml:"parallelism"`
	TTLMinutes       int `yaml:"ttlMinutes"`
	VCPUs            int `yaml:"vcpus"`
	PoolCapacity     int `yaml:"poolCapacity"`
	ProvisionSeconds int `yaml:"provisionSeconds"`
	ReadinessSeconds int `yaml:"readinessSeconds"`
	CleanupSeconds   int `yaml:"cleanupSeconds"`
}

// Limit is the inclusive range a suite file may request for one bound.
type Limit struct {
	Bound    string
	Low      int
	High     int
	selected func(*Bounds) int
}

// Limits cap what a reviewer approves before billable provisioning.
var Limits = []Limit{
	{"parallelism", 1, 3, func(b *Bounds) int { return b.Parallelism }},
	{"ttlMinutes", 30, 720, func(b *Bounds) int { return b.TTLMinutes }},
	{"vcpus", 2, 64, func(b *Bounds) int { return b.VCPUs }},
	{"poolCapacity", 1, 4, func(b *Bounds) int { return b.PoolCapacity }},
	{"provisionSeconds", 60, 5400, func(b *Bounds) int { return b.ProvisionSeconds }},
	{"readinessSeconds", 5, 1800, func(b *Bounds) int { return b.ReadinessSeconds }},
	{"cleanupSeconds", 60, 5400, func(b *Bounds) int { return b.CleanupSeconds }},
}

// ErrInvalidSuite is returned for a suite file that breaks its schema.
var ErrInvalidSuite = errors.New("invalid suite")

var (
	suiteName    = regexp.MustCompile(`^[a-z0-9-]+$`)
	providerName = regexp.MustCompile(`^[a-z0-9]+$`)
	checkPackage = regexp.MustCompile(`^(objectstore|crypt)/[a-z0-9/]+$`)
	checkName    = regexp.MustCompile(`^TestE2E[A-Za-z0-9]+$`)
	checkOutput  = regexp.MustCompile(`^[A-Z0-9_]+$`)
)

// PlatformCloud is the cloud that hosts the platform: HostCloud, or the
// only cloud of a suite of one. It is empty for a suite without clouds.
func (s Suite) PlatformCloud() string {
	if s.HostCloud == "" && len(s.Clouds) == 1 {
		return s.Clouds[0]
	}
	return s.HostCloud
}

// decodeStrict decodes the single YAML document in raw into out, refusing
// unknown keys, an empty file and a second document.
func decodeStrict(raw []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: the file is empty", ErrInvalidSuite)
		}
		return fmt.Errorf("%w: %w", ErrInvalidSuite, err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: the file holds more than one document", ErrInvalidSuite)
	}
	return nil
}

// parseSuite decodes and validates the suite file name.yaml holding raw.
// partitions are the partition names a suite may run.
func parseSuite(name string, raw []byte, partitions []string) (Suite, error) {
	var s Suite
	if !suiteName.MatchString(name) {
		return s, fmt.Errorf("%w: name %q is not lowercase letters, digits and dashes", ErrInvalidSuite, name)
	}
	if err := decodeStrict(raw, &s); err != nil {
		return s, fmt.Errorf("%s: %w", name, err)
	}
	s.Name = name
	sum := sha256.Sum256(raw)
	s.Digest = hex.EncodeToString(sum[:])
	if err := s.validate(partitions); err != nil {
		return s, fmt.Errorf("%s: %w", name, err)
	}
	return s, nil
}

func (s Suite) validate(partitions []string) error {
	if !slices.Contains(Kinds, s.Kind) {
		return fmt.Errorf("%w: kind %q is not a suite kind", ErrInvalidSuite, s.Kind)
	}
	switch s.Kind {
	case KindCloudChecks:
		return s.validateCloudChecks()
	case KindPackages:
		return s.validatePackages()
	}
	if len(s.Checks) != 0 {
		return fmt.Errorf("%w: package checks require kind %s", ErrInvalidSuite, KindCloudChecks)
	}
	if s.Target != TargetProcess && s.Target != TargetDeployed {
		return fmt.Errorf("%w: target %q is neither %s nor %s", ErrInvalidSuite, s.Target, TargetProcess, TargetDeployed)
	}
	if s.Partition != "" && !slices.Contains(partitions, s.Partition) {
		return fmt.Errorf("%w: partition %q is not in partitions.yaml", ErrInvalidSuite, s.Partition)
	}
	clean := path.Clean(s.Features)
	if clean != s.Features || clean != "features" && !strings.HasPrefix(clean, "features/") {
		return fmt.Errorf("%w: features %q is not a clean path under features", ErrInvalidSuite, s.Features)
	}
	if err := distinct("optional provider", s.Optional, providerName); err != nil {
		return err
	}
	if err := s.validateRoots(); err != nil {
		return err
	}
	if err := s.validatePlatform(); err != nil {
		return err
	}
	return s.validateClouds()
}

// validatePackages holds a suite of kind packages to its platform alone:
// the packages run on the runner's Docker, and no partition, tag, feature,
// root or cloud selects them.
func (s Suite) validatePackages() error {
	if s.Platform != PlatformContainers || s.Target != "" || s.Partition != "" || s.Tags != "" || s.Features != "" ||
		len(s.Roots) > 0 || len(s.Clouds) > 0 || s.HostCloud != "" || s.Bounds != nil || len(s.Optional) > 0 || len(s.Checks) > 0 {
		return fmt.Errorf("%w: a suite of kind %s names platform %s and nothing else", ErrInvalidSuite, KindPackages, PlatformContainers)
	}
	return nil
}

func (s Suite) validateCloudChecks() error {
	if s.Platform != PlatformMulticloud || s.Target != "" || s.Partition != "" || s.Tags != "" || s.Features != "" ||
		s.HostCloud != "" || s.Bounds != nil || len(s.Optional) != 0 || len(s.Roots) == 0 ||
		!slices.Equal(s.Clouds, Clouds) || len(s.Checks) != len(s.Clouds) {
		return fmt.Errorf("%w: a cloud checks suite names its roots and checks for every cloud", ErrInvalidSuite)
	}
	if err := s.validateRoots(); err != nil {
		return err
	}
	for _, cloud := range s.Clouds {
		if err := s.Checks[cloud].validate(); err != nil {
			return fmt.Errorf("%s: %w", cloud, err)
		}
	}
	return nil
}

func (c CloudChecks) validate() error {
	if len(c.Identities) == 0 || len(c.Outputs) == 0 || len(c.Packages) == 0 {
		return fmt.Errorf("%w: checks need identities, fixture outputs and packages", ErrInvalidSuite)
	}
	if err := distinct("test identity", c.Identities, providerName); err != nil {
		return err
	}
	if err := distinct("fixture output", c.Outputs, checkOutput); err != nil {
		return err
	}
	for pkg, tests := range c.Packages {
		if !checkPackage.MatchString(pkg) || path.Clean(pkg) != pkg || len(tests) == 0 {
			return fmt.Errorf("%w: invalid cloud test package %q", ErrInvalidSuite, pkg)
		}
		if err := distinct("Go test", tests, checkName); err != nil {
			return fmt.Errorf("%s: %w", pkg, err)
		}
	}
	return nil
}

// TerraformRoots is the directory every suite root lies under.
const TerraformRoots = "test/terraform"

// validateRoots holds each root to a distinct, clean directory under
// TerraformRoots, so a diff path's prefix match finds it.
func (s Suite) validateRoots() error {
	for i, r := range s.Roots {
		if path.Clean(r) != r || !strings.HasPrefix(r, TerraformRoots+"/") || slices.Contains(s.Roots[:i], r) {
			return fmt.Errorf("%w: root %q is not a distinct, clean directory under %s", ErrInvalidSuite, r, TerraformRoots)
		}
	}
	return nil
}

// validatePlatform holds the platform to the clouds: a managed cloud's
// platform runs exactly that cloud, multicloud more than one, and no other
// platform any.
func (s Suite) validatePlatform() error {
	if !slices.Contains(Platforms, s.Platform) {
		return fmt.Errorf("%w: platform %q is not a suite platform", ErrInvalidSuite, s.Platform)
	}
	var ok bool
	switch s.Platform {
	case PlatformAWS, PlatformAzure, PlatformGoogle:
		ok = slices.Equal(s.Clouds, []string{string(s.Platform)})
	case PlatformMulticloud:
		ok = len(s.Clouds) > 1
	default:
		ok = len(s.Clouds) == 0
	}
	if !ok {
		return fmt.Errorf("%w: platform %s does not match clouds %v", ErrInvalidSuite, s.Platform, s.Clouds)
	}
	return nil
}

// validateClouds checks distinct known clouds, every bound within its limit, no more
// parallelism than clouds, and a platform cloud among them.
func (s Suite) validateClouds() error {
	if len(s.Clouds) == 0 {
		if s.Bounds != nil || s.HostCloud != "" {
			return fmt.Errorf("%w: bounds and hostCloud belong to a suite with clouds", ErrInvalidSuite)
		}
		return nil
	}
	if err := distinct("cloud", s.Clouds, nil); err != nil {
		return err
	}
	for _, c := range s.Clouds {
		if !slices.Contains(Clouds, c) {
			return fmt.Errorf("%w: cloud %q is not one of %s", ErrInvalidSuite, c, strings.Join(Clouds, ", "))
		}
	}
	if s.Bounds == nil {
		return fmt.Errorf("%w: a suite with clouds declares every resource, cost and time bound", ErrInvalidSuite)
	}
	for _, l := range Limits {
		if v := l.selected(s.Bounds); v < l.Low || v > l.High {
			return fmt.Errorf("%w: bound %s is %d, outside %d..%d", ErrInvalidSuite, l.Bound, v, l.Low, l.High)
		}
	}
	if s.Bounds.Parallelism > len(s.Clouds) {
		return fmt.Errorf("%w: parallelism exceeds the suite's clouds", ErrInvalidSuite)
	}
	if !slices.Contains(s.Clouds, s.PlatformCloud()) {
		return fmt.Errorf("%w: the host cloud must be one of the suite's clouds", ErrInvalidSuite)
	}
	return nil
}

// distinct reports the first empty, repeated or malformed entry of values.
func distinct(what string, values []string, pattern *regexp.Regexp) error {
	for i, v := range values {
		if pattern != nil && !pattern.MatchString(v) {
			return fmt.Errorf("%w: %s %q is not lowercase letters and digits", ErrInvalidSuite, what, v)
		}
		if slices.Contains(values[:i], v) {
			return fmt.Errorf("%w: %s %q is listed twice", ErrInvalidSuite, what, v)
		}
	}
	return nil
}
