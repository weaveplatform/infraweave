package acceptancerun

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// Module is the module whose packages the runs cover.
const Module = "github.com/weaveplatform/infraweave"

// The test functions a capability profile that runs gherkin features runs.
const (
	// FeaturesOnLocalTestcontainers runs the features of a capability profile on the
	// local-testcontainers infrastructure, its dependencies started by testcontainers.
	FeaturesOnLocalTestcontainers = "TestAccFeatures"
	// FeaturesOnProvisionedInfrastructure runs the features of a capability profile on every other infrastructure,
	// against the deployment its manifest names.
	FeaturesOnProvisionedInfrastructure = "TestE2EFeatures"
	// CryptoMode checks the application's crypto mode and, given a
	// coverage directory, writes it there for fips-gate.
	CryptoMode = "TestAccRuntimeCryptoMode"
)

// The acceptance harness's environment, as test/acceptance/internal/harness
// and test/deps read it.
const (
	EnvGherkinPlacement = "INFRAWEAVE_ACCEPT_GHERKIN_PLACEMENT"
	EnvTags             = "INFRAWEAVE_ACCEPT_TAGS"
	EnvFeatures         = "INFRAWEAVE_ACCEPT_FEATURES"
	EnvCucumber         = "INFRAWEAVE_ACCEPT_CUCUMBER"
	EnvOut              = "INFRAWEAVE_ACCEPT_OUT"
	EnvBinary           = "INFRAWEAVE_ACCEPT_BINARY"
	EnvRequireDocker    = "INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"
	EnvStress           = "INFRAWEAVE_ACCEPT_STRESS"
)

// FeatureSeparator joins the paths EnvFeatures lists on every operating
// system. It is test/acceptance/internal/harness's FeatureSeparator.
const FeatureSeparator = ";"

// DefaultStress is the stress --stress applies without a value: a fifth of
// the signed uploads refused, 500ms on each object store request and half
// a CPU for each run container. It is make accept-stress's default.
const DefaultStress = "refuse=0.2,latency=500ms,cpus=0.5"

// EnvNoGitLocks keeps a git command from taking the index lock for an
// optional index refresh, as go build's git status otherwise does. The
// lock moves the git directory's time, which every listing of the
// repository root holds, so Go's test cache would rerun each test that
// lists the root.
const EnvNoGitLocks = "GIT_OPTIONAL_LOCKS=0"

// The FIPS settings --fips adds: every binary built with the certified
// FIPS 140-3 module, and every process run with fips140=only. They are
// the Makefile's FIPS=1.
var FIPSEnv = []string{"GOFIPS140=certified", "GODEBUG=fips140=only"}

// The layout of a run. Coverage of a capability profile that runs gherkin
// features on local-testcontainers and its cucumber report go to
// cover/accept, go-acceptance-packages' to cover/go-acceptance-packages,
// where make cover merges them; every other capability profile's below its
// run directory, beside the deployment it ran against.
const (
	CoverAccept      = "cover/accept"
	CoverNative      = "cover/go-acceptance-packages"
	CoverProvisioned = "coverage"
	CucumberFile     = "cucumber.json"
	// ProfileFile is go-acceptance-packages' merged coverage profile in
	// cover/go-acceptance-packages.
	ProfileFile = "coverage.out"
	// ReadsDirectory is where, below the run directory, the features'
	// test binary records its reads.
	ReadsDirectory = "reads"
	LogFile        = "acceptance.log"
	ManifestFile   = "acceptance.json"
	// FeaturesRoot is the directory feature paths are relative to.
	FeaturesRoot = "test/acceptance"
	// DefaultFeatures is the features directory a run reads when it names
	// none.
	DefaultFeatures = "features"
)

// ErrOptions is returned for options a capability profile cannot run with.
var ErrOptions = errors.New("run options")

// Options are what the run command of infraweave-lab hands one capability
// profile run.
type Options struct {
	Suite capabilityprofile.Definition
	// ParallelJobPartition is the pull request's parallel job partition a
	// definition placed in capabilityprofile.PlacementParallelJobPartitions
	// runs; empty runs every one of them.
	ParallelJobPartition string
	// Platform is the provisioned test infrastructure the
	// gherkin feature scenarios run on; empty is the capability profile's.
	Platform capabilityprofile.Infrastructure
	// Tags narrows the capability profile's gherkin feature scenarios with a
	// Cucumber tag expression;
	// empty takes INFRAWEAVE_ACCEPT_TAGS from Environ.
	Tags string
	// Features are feature files relative to test/acceptance, each under
	// the capability profile's features; the run reads exactly these.
	Features []string
	FIPS     bool
	// Stress is INFRAWEAVE_ACCEPT_STRESS; empty leaves Environ's.
	Stress string
	// Root is the repository, absolute; Directory the run directory.
	Root, Directory string
	// Manifest is the deployment manifest file; empty hands none.
	Manifest string
	// Environ is the environment infraweave-lab was started with.
	Environ []string
	// All runs a capability profile that runs Go packages with Go's test
	// cache off and its tests shuffled; one that runs gherkin features always
	// runs with -count=1.
	All bool
	// CapabilityProfiles are the capability profiles a platform that runs
	// a whole hosting environment on one deployment runs, by name; empty
	// is every one the hosting environment lists.
	CapabilityProfiles []string
	// Dimensions are the dimension selections the run was given, such as
	// worker-pool-cloud, by dimension. Build narrows the tag expression to
	// the gherkin feature scenarios tagged @<dimension>:<value> for any of
	// a dimension's values.
	Dimensions map[string][]string
}

// Invocation is the go test command a capability profile run is, and where
// it writes.
type Invocation struct {
	// Entry is the test function, or "TestAcc" for a capability profile that
	// runs Go packages.
	Entry string
	// Args are go's arguments; Env its whole environment; Dir the
	// directory it runs in. For a capability profile that runs Go packages,
	// Args are the go test flags each package of Packages runs with, one go test each.
	Args []string
	// Packages are the go list patterns of a capability profile that runs Go
	// packages.
	Packages []string
	// Fresh, when set, are go's arguments for a run after the packages
	// that Go's test cache never replays.
	Fresh []string
	Env   []string
	Dir   string
	// Cover is the coverage directory, which the run starts empty.
	Cover string
	// Cucumber is the cucumber report a gherkin features run writes; Log the
	// file the command's output is copied to.
	Cucumber, Log string
	// GherkinPlacement, Tags and Features are what the run hands the
	// acceptance harness, for result.json; Features lists the paths it reads.
	GherkinPlacement, Tags string
	Features               []string
	// Listed is set when Features are the files --features named.
	Listed bool
	// Deployed is set for a run against a provisioned test infrastructure's
	// deployment, which reads the deployment manifest instead of starting the
	// services.
	Deployed bool
	// Reads is the directory the features' test binary records the
	// repository files it opens into, internal/platform/testkit/repofiles' EnvVar, which the
	// run starts empty; empty for a run of kind packages, whose recording
	// directory is its caller's.
	Reads string
}

// owned are the variables a run sets itself; Environ's values are dropped.
var owned = []string{
	EnvGherkinPlacement, EnvTags, EnvFeatures, EnvCucumber, EnvOut, EnvBinary, deployment.EnvManifest, "GOWORK",
}

// Entry is the test function that runs gherkin features on the provisioned
// test infrastructure p.
func Entry(p capabilityprofile.Infrastructure) string {
	if p == capabilityprofile.InfrastructureLocalTestcontainers {
		return FeaturesOnLocalTestcontainers
	}
	return FeaturesOnProvisionedInfrastructure
}

// Build returns the go test command that runs o: for a capability profile
// that runs gherkin features on local-testcontainers, TestAccFeatures; on
// any other platform, TestE2EFeatures against the deployment's manifest;
// for the capability profile that runs Go packages, every TestAcc but
// TestAccFeatures, one package at a time on Go's test cache. A
// local-testcontainers or go-acceptance-packages run has sixty minutes, well
// above the longest parallel job partition under certified FIPS, so a slow
// runner never times out a passing run.
func Build(o Options) (Invocation, error) {
	if o.Platform == "" {
		o.Platform = o.Suite.ProvisionedTestInfrastructure
	}
	if o.Suite.Runs == capabilityprofile.RunsGoPackages {
		return buildPackages(o)
	}
	inv, err := Resolve(o)
	if err != nil {
		return Invocation{}, err
	}
	inv.Dir = o.Root
	set := map[string]string{"GOWORK": "off", EnvGherkinPlacement: inv.GherkinPlacement}
	// Step code runs in the features' test binary, so its reads are
	// recorded under test/acceptance. The binary always runs with Go's test
	// cache off, so the variable never keys a cached result.
	inv.Reads = filepath.Join(o.Directory, ReadsDirectory)
	set[repofiles.EnvVar] = inv.Reads
	if inv.Tags != "" {
		set[EnvTags] = inv.Tags
	}
	if inv.Deployed || !slices.Equal(inv.Features, []string{DefaultFeatures}) {
		set[EnvFeatures] = strings.Join(inv.Features, FeatureSeparator)
	}
	if inv.Deployed {
		inv.Args = []string{"test", "-v", "-count=1", "-run", "^" + inv.Entry + "$", "-timeout=20m"}
		inv.Cover = filepath.Join(o.Directory, CoverProvisioned)
		inv.Cucumber = filepath.Join(o.Directory, evidence.Directory, CucumberFile)
		set[EnvCucumber] = inv.Cucumber
		set[EnvOut] = filepath.Join(o.Directory, evidence.Directory)
		set[EnvRequireDocker] = "1"
		if o.Manifest == "" {
			return Invocation{}, fmt.Errorf("%w: capability profile %s on %s runs against a deployment manifest, and its provisioned test infrastructure handed none",
				ErrOptions, o.Suite.ID(), o.Platform)
		}
	} else {
		inv.Args = []string{"test", "-count=1", "-timeout", "60m", "-run", "^" + inv.Entry + "$"}
		inv.Cover = filepath.Join(o.Root, filepath.FromSlash(CoverAccept))
		inv.Cucumber = filepath.Join(inv.Cover, CucumberFile)
	}
	if o.Manifest != "" {
		set[deployment.EnvManifest] = o.Manifest
	}
	inv.Args = append(inv.Args, coverArgs("./"+FeaturesRoot, inv.Cover)...)
	inv.Log = filepath.Join(o.Directory, evidence.Directory, LogFile)
	inv.Env = o.environ(set)
	return inv, nil
}

// Resolve is what o selects to run, without a repository, a run directory
// or a deployment: the entry test, the gherkin placement, the tag
// expression narrowed by every dimension, the feature paths and whether
// --features listed them, or, for a capability profile that runs Go
// packages, its package patterns. It applies the refusals Build applies to
// the options alone, so a dry run refuses what a real run refuses.
func Resolve(o Options) (Invocation, error) {
	if o.Platform == "" {
		o.Platform = o.Suite.ProvisionedTestInfrastructure
	}
	if o.Suite.Runs == capabilityprofile.RunsGoPackages {
		if err := o.checkPackages(); err != nil {
			return Invocation{}, err
		}
		return Invocation{Entry: "TestAcc", Packages: []string{"./..."}}, nil
	}
	if o.All {
		return Invocation{}, fmt.Errorf("%w: capability profile %s runs feature files, always with Go's test cache off; only go-acceptance-packages takes all",
			ErrOptions, o.Suite.ID())
	}
	placement, err := o.gherkinPlacement()
	if err != nil {
		return Invocation{}, err
	}
	features, listed, err := o.features()
	if err != nil {
		return Invocation{}, err
	}
	return Invocation{
		Entry: Entry(o.Platform), GherkinPlacement: placement, Tags: o.tags(),
		Features: features, Listed: listed, Deployed: o.Platform != capabilityprofile.InfrastructureLocalTestcontainers,
	}, nil
}

// checkPackages refuses the options a capability profile that runs Go
// packages does not read.
func (o Options) checkPackages() error {
	if o.Platform != capabilityprofile.InfrastructureLocalTestcontainers || o.Tags != "" || len(o.Features) > 0 || o.Manifest != "" ||
		o.ParallelJobPartition != "" {
		return fmt.Errorf("%w: capability profile %s runs packages on %s, without tags, features or a deployment",
			ErrOptions, o.Suite.ID(), capabilityprofile.InfrastructureLocalTestcontainers)
	}
	return nil
}

func buildPackages(o Options) (Invocation, error) {
	if err := o.checkPackages(); err != nil {
		return Invocation{}, err
	}
	inv := Invocation{
		Entry: "TestAcc", Dir: o.Root, Cover: filepath.Join(o.Root, filepath.FromSlash(CoverNative)),
		Log: filepath.Join(o.Directory, evidence.Directory, LogFile), Packages: []string{"./..."},
		// Only flags Go's test cache accepts, unless All turns it off.
		Args: []string{"-timeout", "60m", "-run", "^TestAcc", "-skip", "^" + FeaturesOnLocalTestcontainers + "$"},
	}
	if o.All {
		inv.Args = append([]string{"-count=1", "-shuffle=on"}, inv.Args...)
	}
	if o.FIPS {
		// fips-gate requires this run's application to report fips140=only,
		// and a result the cache replays writes no record.
		inv.Fresh = append([]string{"test", "-count=1", "-timeout", "60m", "-run", "^" + CryptoMode + "$"},
			coverArgs("./"+FeaturesRoot, inv.Cover)...)
	}
	key, value, _ := strings.Cut(EnvNoGitLocks, "=")
	inv.Env = o.environ(map[string]string{"GOWORK": "off", EnvGherkinPlacement: "", key: value})
	return inv, nil
}

// coverArgs are an acceptance run's coverage flags, the packages, and the
// directory the test binary and its subprocesses write coverage to.
// atomic matches the counter mode -race forces on the unit run; covdata
// refuses to merge profiles whose modes differ.
func coverArgs(packages, cover string) []string {
	out := []string{"-covermode=atomic", "-cover", "-coverpkg=" + Module + "/..."}
	out = append(out, strings.Fields(packages)...)
	return append(out, "-args", "-test.gocoverdir="+cover)
}

// gherkinPlacement is the INFRAWEAVE_ACCEPT_GHERKIN_PLACEMENT of the run: the selected
// parallel job partition of a definition placed in the pull request's
// parallel job partitions, where empty runs them all, or the definition's
// reserved group.
func (o Options) gherkinPlacement() (string, error) {
	if o.Suite.GherkinPlacement == capabilityprofile.PlacementParallelJobPartitions {
		return o.ParallelJobPartition, nil
	}
	if o.ParallelJobPartition != "" {
		return "", fmt.Errorf("%w: capability profile %s is not placed in %s, so it takes no parallel job partition",
			ErrOptions, o.Suite.ID(), capabilityprofile.PlacementParallelJobPartitions)
	}
	return o.Suite.GherkinPlacement, nil
}

// tags is the capability profile's tag expression narrowed by the run's focus, both in
// parentheses and joined by and, and then by each dimension in its name's
// order: and @<dimension>:<value>, or its values' tags joined by or in
// parentheses.
func (o Options) tags() string {
	focus := o.Tags
	if focus == "" {
		focus = lookup(o.Environ, EnvTags)
	}
	var expression string
	switch {
	case o.Suite.GherkinTagExpression == "":
		expression = focus
	case focus == "":
		expression = o.Suite.GherkinTagExpression
	default:
		expression = "(" + o.Suite.GherkinTagExpression + ") and (" + focus + ")"
	}
	for _, d := range slices.Sorted(maps.Keys(o.Dimensions)) {
		var values []string
		for _, v := range o.Dimensions[d] {
			values = append(values, "@"+d+":"+v)
		}
		clause := strings.Join(values, " or ")
		switch {
		case len(values) == 0:
			continue
		case len(values) > 1:
			clause = "(" + clause + ")"
		}
		if expression == "" {
			expression = clause
		} else {
			expression = "(" + expression + ") and " + clause
		}
	}
	return expression
}

// features are the paths the run reads, and whether --features listed
// them: each a clean .feature file under the capability profile's features.
func (o Options) features() ([]string, bool, error) {
	if len(o.Features) == 0 {
		return []string{o.Suite.GherkinFeaturePath}, false, nil
	}
	var out []string
	for _, f := range o.Features {
		f = filepath.ToSlash(f)
		if path.Clean(f) != f || path.Ext(f) != ".feature" ||
			f != o.Suite.GherkinFeaturePath && !strings.HasPrefix(f, o.Suite.GherkinFeaturePath+"/") {
			return nil, false, fmt.Errorf("%w: feature %q is not a .feature file under capability profile %s's %s, relative to %s",
				ErrOptions, f, o.Suite.ID(), o.Suite.GherkinFeaturePath, FeaturesRoot)
		}
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out, true, nil
}

// environ is Environ without the variables a run owns, then set, then the
// stress and FIPS settings, in a stable order.
func (o Options) environ(set map[string]string) []string {
	if o.Stress != "" {
		set[EnvStress] = o.Stress
	}
	var env []string
	for _, kv := range o.Environ {
		key, _, _ := strings.Cut(kv, "=")
		if _, ok := set[key]; ok || slices.Contains(owned, key) || o.FIPS && (key == "GOFIPS140" || key == "GODEBUG") {
			continue
		}
		env = append(env, kv)
	}
	for _, key := range slices.Sorted(maps.Keys(set)) {
		env = append(env, key+"="+set[key])
	}
	if o.FIPS {
		env = append(env, FIPSEnv...)
	}
	return env
}

func lookup(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], key+"="); ok {
			return v
		}
	}
	return ""
}

// narrowedPartition is the parallel job partition's entry in Narrowed.
const narrowedPartition = "parallel-job-partition"

// Narrowed lists what o selects fewer gherkin feature scenarios by than
// the capability profile's file does: the parallel job partition, each
// dimension as <dimension>=<values>, and tags or features, the tag
// expression counting whether the flag or INFRAWEAVE_ACCEPT_TAGS gave it.
// Result.Narrowed records it, so a status never claims more than ran.
func (o Options) Narrowed() []string {
	var n []string
	if o.ParallelJobPartition != "" {
		n = append(n, narrowedPartition+"="+o.ParallelJobPartition)
	}
	for _, d := range slices.Sorted(maps.Keys(o.Dimensions)) {
		if len(o.Dimensions[d]) > 0 {
			n = append(n, d+"="+strings.Join(o.Dimensions[d], ","))
		}
	}
	if o.Tags != "" || lookup(o.Environ, EnvTags) != "" {
		n = append(n, "tags")
	}
	if len(o.Features) > 0 {
		n = append(n, "features")
	}
	return n
}
