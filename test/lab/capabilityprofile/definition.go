package capabilityprofile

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

// HostingEnvironments are the directories of test/lab/hosting-environments,
// each the platform hosting environment of the capability profiles it holds.
var HostingEnvironments = []string{HostingEnvironmentLocalMachine, "aws", "azure", "gcp"}

// HostingEnvironmentLocalMachine is the hosting environment of every
// capability profile that runs on the developer's machine or the CI runner.
const HostingEnvironmentLocalMachine = "local-machine"

// Target is what a definition's gherkin feature scenarios run against.
type Target string

const (
	// TargetProcess runs infraweave as subprocesses of the acceptance
	// harness, built from the checkout.
	TargetProcess Target = "process"
	// TargetDeployed runs the @target:deployed features against a platform
	// the run deploys.
	TargetDeployed Target = "deployed"
)

// Runs is what a definition runs.
type Runs string

const (
	// RunsGherkinFeatures runs gherkin feature scenarios through the
	// acceptance harness.
	RunsGherkinFeatures Runs = ""
	// RunsGoPackages runs the TestAcc tests beside the code: every one but
	// TestAccFeatures, which runs the features.
	RunsGoPackages Runs = "go-packages"
)

// AllRuns are the values a definition's runs may take.
var AllRuns = []Runs{RunsGherkinFeatures, RunsGoPackages}

// PlacementParallelJobPartitions places a definition's gherkin feature
// scenarios in the pull request's parallel job partitions: a run selects
// one with --parallel-job-partition, or runs them all.
const PlacementParallelJobPartitions = "parallel-job-partitions"

// WorkerPoolClouds are the clouds whose worker pools a managed cloud
// definition attaches, in the order the run provisions them.
var WorkerPoolClouds = []string{"aws", "azure", "gcp"}

// Infrastructure is what infraweave-lab provisions before a capability
// profile's gherkin feature scenarios start, and so whether a pull request
// may run the profile at all.
type Infrastructure string

const (
	// InfrastructureLocalTestcontainers runs on the runner's Docker through
	// testcontainers, and provisions nothing beforehand.
	InfrastructureLocalTestcontainers Infrastructure = "local-testcontainers"
	// InfrastructureLocalDockerServices applies Terraform-owned services on
	// the runner's Docker.
	InfrastructureLocalDockerServices Infrastructure = "local-docker-services"
	// InfrastructureLocalK3sCluster adds a k3s cluster on the runner's
	// Docker to the Docker services.
	InfrastructureLocalK3sCluster Infrastructure = "local-k3s-cluster"
	// InfrastructureHostedVCSProviders reaches repositories on the hosted
	// version control providers.
	InfrastructureHostedVCSProviders Infrastructure = "hosted-vcs-providers"
	// InfrastructureHostedChatServices reaches the hosted chat services
	// through a relay on the runner, beside Docker services of its own.
	InfrastructureHostedChatServices Infrastructure = "hosted-chat-services"
	// InfrastructureManagedCloudPlatform hosts the platform on the cloud of
	// the profile's hosting environment, with worker pools on every cloud
	// attached to it.
	InfrastructureManagedCloudPlatform Infrastructure = "managed-cloud-platform"
	// InfrastructureBootstrappedCloudResources runs go test functions
	// against the cloud resources of the hosting environment's one-time
	// bootstrap roots, signed in as each identity the profile names. It
	// provisions nothing.
	InfrastructureBootstrappedCloudResources Infrastructure = "bootstrapped-cloud-resources"
)

// Infrastructures are the provisioned test infrastructures a capability
// profile file may name.
var Infrastructures = []Infrastructure{
	InfrastructureLocalTestcontainers, InfrastructureLocalDockerServices, InfrastructureLocalK3sCluster,
	InfrastructureHostedVCSProviders, InfrastructureHostedChatServices, InfrastructureManagedCloudPlatform,
	InfrastructureBootstrappedCloudResources,
}

// RunnerLocal reports whether the infrastructure runs entirely on the CI
// runner. Only such a capability profile may run on a pull request; every
// other one needs outside infrastructure and runs on its own cadence.
func (i Infrastructure) RunnerLocal() bool {
	return i == InfrastructureLocalTestcontainers || i == InfrastructureLocalDockerServices || i == InfrastructureLocalK3sCluster
}

// Cadence is when a capability profile runs: on each pull request whose
// plan selects it, or on main on a schedule when something it covers
// changed since its last pass.
type Cadence string

const (
	// CadencePullRequest runs on each pull request whose plan selects the
	// capability profile.
	CadencePullRequest Cadence = "pull-request"
	// CadenceNightlyIfChanged runs each night on main when something the
	// capability profile covers changed since its last pass.
	CadenceNightlyIfChanged Cadence = "nightly-if-changed"
	// CadenceWeeklyIfChanged runs each week on main when something the
	// capability profile covers changed since its last pass.
	CadenceWeeklyIfChanged Cadence = "weekly-if-changed"
)

// Cadences are the values of a capability profile file's
// runTriggerCadence.
var Cadences = []Cadence{CadencePullRequest, CadenceNightlyIfChanged, CadenceWeeklyIfChanged}

// PostgresNext is a capability profile file's postgresNext key: the part
// of the capability profile the nightly next-PostgreSQL run runs, with
// INFRAWEAVE_POSTGRES=next on local-testcontainers.
type PostgresNext struct {
	// ParallelJobPartitions are the pull request parallel job partitions
	// it runs of a capability profile placed in them, in the order its
	// matrix lists them; a capability profile of any other placement runs
	// whole and names none.
	ParallelJobPartitions []string `yaml:"parallelJobPartitions,omitempty"`
}

// validatePostgresNext holds postgresNext to what the next-PostgreSQL run
// can run: a capability profile on local-machine's local-testcontainers,
// whose testcontainers start the next major, naming each parallel job
// partition of p once when it is placed in them and none otherwise.
func (d Definition) validatePostgresNext(p *Placement) error {
	n := d.PostgresNext
	if n == nil {
		return nil
	}
	if d.HostingEnvironment != HostingEnvironmentLocalMachine || d.ProvisionedTestInfrastructure != InfrastructureLocalTestcontainers {
		return fmt.Errorf("%w: postgresNext runs on %s's %s, not %s's %s", ErrInvalidDefinition,
			HostingEnvironmentLocalMachine, InfrastructureLocalTestcontainers, d.HostingEnvironment, d.ProvisionedTestInfrastructure)
	}
	if d.GherkinPlacement != PlacementParallelJobPartitions {
		if len(n.ParallelJobPartitions) > 0 {
			return fmt.Errorf("%w: postgresNext.parallelJobPartitions belong to a capability profile placed in %s; this one runs whole",
				ErrInvalidDefinition, PlacementParallelJobPartitions)
		}
		return nil
	}
	if len(n.ParallelJobPartitions) == 0 {
		return fmt.Errorf("%w: postgresNext.parallelJobPartitions names none of the parallel job partitions it runs", ErrInvalidDefinition)
	}
	known := make([]string, 0, len(p.ParallelJobPartitions))
	for _, q := range p.ParallelJobPartitions {
		known = append(known, q.Name)
	}
	for i, name := range n.ParallelJobPartitions {
		if !slices.Contains(known, name) || slices.Contains(n.ParallelJobPartitions[:i], name) {
			return fmt.Errorf("%w: postgresNext.parallelJobPartitions: %q is not a parallel job partition of %s once",
				ErrInvalidDefinition, name, PlacementFile)
		}
	}
	return nil
}

// Definition is one capability profile file,
// test/lab/hosting-environments/<hosting-environment>/<name>.yaml: what
// infraweave-lab run --hosting-environment <hosting-environment>
// --capability-profile <name> runs.
type Definition struct {
	// HostingEnvironment is the file's directory.
	HostingEnvironment string `yaml:"-"`
	// Name is the file's base name without .yaml.
	Name string `yaml:"-"`
	// RunTriggerCadence is when the capability profile runs; only one on a
	// runner-local provisioned test infrastructure may run on a pull
	// request.
	RunTriggerCadence Cadence `yaml:"runTriggerCadence"`
	// Runs is what the definition runs: empty runs gherkin feature
	// scenarios through the acceptance harness, go-packages the TestAcc
	// tests beside the code. A definition that runs go-packages names its
	// provisioned test infrastructure alone.
	Runs Runs `yaml:"runs,omitempty"`
	// Target is what the gherkin feature scenarios run against.
	Target Target `yaml:"target,omitempty"`
	// GherkinPlacement is the capability profile tag group of
	// gherkin-placement.yaml whose scenarios the definition runs, which
	// carries the definition's own name, or PlacementParallelJobPartitions for
	// the pull request's parallel job partitions; empty runs every scenario
	// outside the capability profile tag groups.
	GherkinPlacement string `yaml:"gherkinPlacement,omitempty"`
	// GherkinTagExpression is a Cucumber tag expression that narrows the
	// placement.
	GherkinTagExpression string `yaml:"gherkinTagExpression,omitempty"`
	// GherkinFeaturePath is the feature directory or file, relative to
	// test/acceptance.
	GherkinFeaturePath string `yaml:"gherkinFeaturePath,omitempty"`
	// ProvisionedTestInfrastructure is what the run stands up.
	ProvisionedTestInfrastructure Infrastructure `yaml:"provisionedTestInfrastructure"`
	// TerraformRoots are the Terraform root directories, relative to the
	// repository, that the run applies; a change under one selects the
	// definition. A managed cloud platform profile's file names none: the
	// catalogue fills them, every root path of its environment.yaml in
	// order.
	TerraformRoots []string `yaml:"terraformRoots,omitempty"`
	// WorkerPoolClouds and Bounds are those of a managed cloud platform
	// profile's environment.yaml, which the catalogue fills; no capability
	// profile file names them, so the keys exist only to refuse them with
	// a reason.
	WorkerPoolClouds []string `yaml:"workerPoolClouds,omitempty"`
	Bounds           *Bounds  `yaml:"bounds,omitempty"`
	// OptionalVersionControlProviders names the providers whose missing
	// prerequisites skip their run, reported as skipped; every other
	// provider is required. A provider is named as its
	// @version-control-provider: tag's suffix, such as bitbucket-data-center.
	OptionalVersionControlProviders []string `yaml:"optionalVersionControlProviders,omitempty"`
	// Dimensions are a managed cloud platform profile's dimensions, by
	// name, each with the values its gherkin feature scenarios are tagged
	// @<dimension>:<value> for. Every combination of their values is in
	// scope: no key excludes one.
	Dimensions map[string][]string `yaml:"dimensions,omitempty"`
	// Packages, Inputs and Identities are what a bootstrapped-cloud-resources
	// profile runs: each package's go test functions, once signed in as each
	// identity in order, with each input's variable set.
	Packages   []Package  `yaml:"packages,omitempty"`
	Inputs     []Input    `yaml:"inputs,omitempty"`
	Identities []Identity `yaml:"identities,omitempty"`
	// PostgresNext declares that the nightly next-PostgreSQL run covers
	// the capability profile; nil leaves it out of that run.
	PostgresNext *PostgresNext `yaml:"postgresNext,omitempty"`
	// Digest is the SHA-256 of the file, which a deployment journal
	// records. A managed cloud platform profile's digest covers its file's
	// bytes followed by its environment.yaml's, so a change of the bounds a
	// reviewer approved changes the digest a run journals.
	Digest string `yaml:"-"`
}

// ID is the definition's catalogue key, <hosting-environment>/<name>, or
// the name alone when no hosting environment is set. It holds a slash, so
// an artifact, directory or cloud label name is built from
// HostingEnvironment and Name apart.
func (d Definition) ID() string {
	if d.HostingEnvironment == "" {
		return d.Name
	}
	return d.HostingEnvironment + "/" + d.Name
}

// SplitID returns the hosting environment and name of id, as ID joins
// them: an ID without a slash is a name alone.
func SplitID(id string) (hostingEnvironment, name string) {
	if h, n, ok := strings.Cut(id, "/"); ok {
		return h, n
	}
	return "", id
}

// Bounds are the resource, cost and time limits of a hosting
// environment's managed cloud platform.
type Bounds struct {
	Parallelism      int `yaml:"parallelism"`
	TTLMinutes       int `yaml:"ttlMinutes"`
	VCPUs            int `yaml:"vcpus"`
	PoolCapacity     int `yaml:"poolCapacity"`
	ProvisionSeconds int `yaml:"provisionSeconds"`
	ReadinessSeconds int `yaml:"readinessSeconds"`
	CleanupSeconds   int `yaml:"cleanupSeconds"`
}

// JobTimeoutMinutes is the timeout of the CI job a run of these bounds
// runs in: the TTL and then the cleanup bound, rounded up to a minute, so
// a run that expires still has its whole cleanup before the job is
// killed.
func (b Bounds) JobTimeoutMinutes() int {
	return b.TTLMinutes + (b.CleanupSeconds+59)/60
}

// Limit is the inclusive range an environment.yaml may request for one
// bound.
type Limit struct {
	Bound    string
	Low      int
	High     int
	selected func(*Bounds) int
}

// MinReadinessSeconds is the least readinessSeconds an environment.yaml
// may request: 930 seconds outlasts the Route 53 zone's negative TTL of
// 900 seconds, the longest a resolver may cache the deployment's new name
// as absent, which readiness must ride out before it fails the run. The
// Azure and Google zones cache an absent name for 300 seconds.
const MinReadinessSeconds = 930

// Limits cap what a reviewer approves before billable provisioning.
var Limits = []Limit{
	{"parallelism", 1, 3, func(b *Bounds) int { return b.Parallelism }},
	{"ttlMinutes", 30, 720, func(b *Bounds) int { return b.TTLMinutes }},
	{"vcpus", 2, 64, func(b *Bounds) int { return b.VCPUs }},
	{"poolCapacity", 1, 4, func(b *Bounds) int { return b.PoolCapacity }},
	{"provisionSeconds", 60, 5400, func(b *Bounds) int { return b.ProvisionSeconds }},
	{"readinessSeconds", MinReadinessSeconds, 1800, func(b *Bounds) int { return b.ReadinessSeconds }},
	{"cleanupSeconds", 60, 5400, func(b *Bounds) int { return b.CleanupSeconds }},
}

// ErrInvalidDefinition is returned for a capability profile file that
// breaks its schema.
var ErrInvalidDefinition = errors.New("invalid capability profile")

var (
	definitionName = regexp.MustCompile(`^[a-z0-9-]+$`)
	providerName   = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
)

// decodeStrict decodes the single YAML document in raw into out, refusing
// unknown keys, an empty file and a second document.
func decodeStrict(raw []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: the file is empty", ErrInvalidDefinition)
		}
		return fmt.Errorf("%w: %w", ErrInvalidDefinition, err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: the file holds more than one document", ErrInvalidDefinition)
	}
	return nil
}

// parseDefinition decodes and validates the capability profile file
// <hostingEnvironment>/<name>.yaml holding raw against the placement of
// gherkin-placement.yaml.
func parseDefinition(hostingEnvironment, name string, raw []byte, p *Placement) (Definition, error) {
	d := Definition{HostingEnvironment: hostingEnvironment, Name: name}
	if !definitionName.MatchString(name) {
		return d, fmt.Errorf("%w: name %q is not lowercase letters, digits and dashes", ErrInvalidDefinition, name)
	}
	if err := decodeStrict(raw, &d); err != nil {
		return d, fmt.Errorf("%s: %w", d.ID(), err)
	}
	d.HostingEnvironment, d.Name = hostingEnvironment, name
	sum := sha256.Sum256(raw)
	d.Digest = hex.EncodeToString(sum[:])
	if err := d.validate(p); err != nil {
		return d, fmt.Errorf("%s: %w", d.ID(), err)
	}
	return d, nil
}

func (d Definition) validate(p *Placement) error {
	if !slices.Contains(Cadences, d.RunTriggerCadence) {
		return fmt.Errorf("%w: runTriggerCadence %q is none of %v", ErrInvalidDefinition, d.RunTriggerCadence, Cadences)
	}
	if d.RunTriggerCadence == CadencePullRequest && !d.ProvisionedTestInfrastructure.RunnerLocal() {
		return fmt.Errorf("%w: runTriggerCadence %s needs a runner-local provisioned test infrastructure, not %q",
			ErrInvalidDefinition, CadencePullRequest, d.ProvisionedTestInfrastructure)
	}
	if !slices.Contains(AllRuns, d.Runs) {
		return fmt.Errorf("%w: runs %q is neither empty nor %s", ErrInvalidDefinition, d.Runs, RunsGoPackages)
	}
	if err := d.validateInfrastructure(); err != nil {
		return err
	}
	if err := d.validateDimensions(); err != nil {
		return err
	}
	if err := d.validatePostgresNext(p); err != nil {
		return err
	}
	if d.ProvisionedTestInfrastructure == InfrastructureBootstrappedCloudResources {
		return d.validateBootstrapped()
	}
	if len(d.Packages) > 0 || len(d.Inputs) > 0 || len(d.Identities) > 0 {
		return fmt.Errorf("%w: packages, inputs and identities belong to a definition that runs %s on provisionedTestInfrastructure %s",
			ErrInvalidDefinition, RunsGoPackages, InfrastructureBootstrappedCloudResources)
	}
	if d.Runs == RunsGoPackages {
		return d.validatePackages()
	}
	if d.Target != TargetProcess && d.Target != TargetDeployed {
		return fmt.Errorf("%w: target %q is neither %s nor %s", ErrInvalidDefinition, d.Target, TargetProcess, TargetDeployed)
	}
	if err := d.validatePlacement(p); err != nil {
		return err
	}
	clean := path.Clean(d.GherkinFeaturePath)
	if clean != d.GherkinFeaturePath || clean != "features" && !strings.HasPrefix(clean, "features/") {
		return fmt.Errorf("%w: gherkinFeaturePath %q is not a clean path under features", ErrInvalidDefinition, d.GherkinFeaturePath)
	}
	if err := distinct("optional version control provider", d.OptionalVersionControlProviders, providerName); err != nil {
		return err
	}
	return d.validateRoots()
}

// validateInfrastructure holds the provisioned test infrastructure to the
// hosting environment: a managed cloud platform runs in a cloud hosting
// environment, whose environment.yaml supplies its roots, worker pool
// clouds and bounds, bootstrapped cloud resources run in the cloud hosting
// environment whose resources they reach, and every other infrastructure
// runs on the local machine. No capability profile file names worker pool
// clouds or bounds: they are what a reviewer approves for the hosting
// environment's one deployment, which every profile on it shares.
func (d Definition) validateInfrastructure() error {
	if !slices.Contains(Infrastructures, d.ProvisionedTestInfrastructure) {
		return fmt.Errorf("%w: provisionedTestInfrastructure %q is not a provisioned test infrastructure", ErrInvalidDefinition, d.ProvisionedTestInfrastructure)
	}
	if len(d.WorkerPoolClouds) > 0 || d.Bounds != nil {
		return fmt.Errorf("%w: workerPoolClouds and bounds belong to a cloud hosting environment's %s, not a capability profile file",
			ErrInvalidDefinition, EnvironmentFile)
	}
	if d.ProvisionedTestInfrastructure == InfrastructureBootstrappedCloudResources && !slices.Contains(WorkerPoolClouds, d.HostingEnvironment) {
		return fmt.Errorf("%w: provisionedTestInfrastructure %s runs in a cloud hosting environment, one of %v, not %q",
			ErrInvalidDefinition, d.ProvisionedTestInfrastructure, WorkerPoolClouds, d.HostingEnvironment)
	}
	if d.ProvisionedTestInfrastructure == InfrastructureBootstrappedCloudResources {
		return nil
	}
	if d.ProvisionedTestInfrastructure != InfrastructureManagedCloudPlatform {
		if d.HostingEnvironment != HostingEnvironmentLocalMachine {
			return fmt.Errorf(
				"%w: provisionedTestInfrastructure %s runs on %s, not %s",
				ErrInvalidDefinition,
				d.ProvisionedTestInfrastructure,
				HostingEnvironmentLocalMachine,
				d.HostingEnvironment,
			)
		}
		return nil
	}
	if !slices.Contains(WorkerPoolClouds, d.HostingEnvironment) {
		return fmt.Errorf(
			"%w: provisionedTestInfrastructure %s runs in a cloud hosting environment, not %q",
			ErrInvalidDefinition,
			d.ProvisionedTestInfrastructure,
			d.HostingEnvironment,
		)
	}
	if len(d.TerraformRoots) > 0 {
		return fmt.Errorf("%w: terraformRoots of provisionedTestInfrastructure %s are the roots of %s",
			ErrInvalidDefinition, d.ProvisionedTestInfrastructure, EnvironmentFile)
	}
	return nil
}

// validatePlacement holds gherkinPlacement to the capability profile tag
// group of gherkin-placement.yaml named after the definition, so a
// profile's placement tag is its own name, or to the pull request's
// parallel job partitions; that literal is refused while a placement group
// carries it, which would make it ambiguous.
func (d Definition) validatePlacement(p *Placement) error {
	switch {
	case d.GherkinPlacement == "":
		return nil
	case d.GherkinPlacement == PlacementParallelJobPartitions:
		if slices.Contains(p.Names(), PlacementParallelJobPartitions) {
			return fmt.Errorf("%w: gherkinPlacement %s is also a placement group's name", ErrInvalidDefinition, PlacementParallelJobPartitions)
		}
		return nil
	case !slices.ContainsFunc(p.CapabilityProfileTags, func(q PlacementGroup) bool { return q.Name == d.GherkinPlacement }):
		return fmt.Errorf("%w: gherkinPlacement %q is neither a capability profile tag group of %s nor %s",
			ErrInvalidDefinition, d.GherkinPlacement, PlacementFile, PlacementParallelJobPartitions)
	case d.GherkinPlacement != d.Name:
		return fmt.Errorf("%w: gherkinPlacement %q is not the capability profile's own name %q",
			ErrInvalidDefinition, d.GherkinPlacement, d.Name)
	}
	return nil
}

// validatePackages holds a definition that runs go-packages to its
// provisioned test infrastructure alone: the packages run on the runner's
// Docker, and no placement, tag, feature or root selects them.
func (s Definition) validatePackages() error {
	selected := s.Target != "" || s.GherkinPlacement != "" || s.GherkinTagExpression != "" || s.GherkinFeaturePath != "" ||
		len(s.TerraformRoots) > 0 || len(s.OptionalVersionControlProviders) > 0
	if s.ProvisionedTestInfrastructure != InfrastructureLocalTestcontainers || selected {
		return fmt.Errorf(
			"%w: a definition that runs %s names provisionedTestInfrastructure %s and nothing else",
			ErrInvalidDefinition,
			RunsGoPackages,
			InfrastructureLocalTestcontainers,
		)
	}
	return nil
}

// TerraformRootsDirectory is the directory every suite root lies under.
const TerraformRootsDirectory = "test/terraform"

// validateRoots holds each root to a distinct, clean directory under
// TerraformRoots, so a diff path's prefix match finds it.
func (s Definition) validateRoots() error {
	for i, r := range s.TerraformRoots {
		if path.Clean(r) != r || !strings.HasPrefix(r, TerraformRootsDirectory+"/") || slices.Contains(s.TerraformRoots[:i], r) {
			return fmt.Errorf("%w: root %q is not a distinct, clean directory under %s", ErrInvalidDefinition, r, TerraformRootsDirectory)
		}
	}
	return nil
}

// distinct reports the first empty, repeated or malformed entry of values.
func distinct(what string, values []string, pattern *regexp.Regexp) error {
	for i, v := range values {
		if pattern != nil && !pattern.MatchString(v) {
			return fmt.Errorf("%w: %s %q is not lowercase letters and digits", ErrInvalidDefinition, what, v)
		}
		if slices.Contains(values[:i], v) {
			return fmt.Errorf("%w: %s %q is listed twice", ErrInvalidDefinition, what, v)
		}
	}
	return nil
}
