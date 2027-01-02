package harness

import (
	"context"
	"crypto"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// The environment the suite reads. make accept sets GHERKIN_PLACEMENT; CI
// sets REQUIRE_DOCKER; the rest let the harness feature run the suite nested
// over fixture features without touching the real outputs.
const (
	EnvRequireDocker    = "INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"
	EnvGherkinPlacement = "INFRAWEAVE_ACCEPT_GHERKIN_PLACEMENT"
	envSeed             = "INFRAWEAVE_ACCEPT_SEED"
	// EnvFeatures lists the feature directories and files a run reads,
	// relative to test/acceptance and joined by the path list separator.
	EnvFeatures = "INFRAWEAVE_ACCEPT_FEATURES"
	// EnvTags narrows the placement group's scenarios to those matching a
	// further tag expression, such as one provider's
	// @version-control-provider: tag, in Cucumber's syntax or godog's
	// (GodogTags). A run it narrows to no scenario fails.
	EnvTags     = "INFRAWEAVE_ACCEPT_TAGS"
	EnvOut      = "INFRAWEAVE_ACCEPT_OUT"
	EnvCucumber = "INFRAWEAVE_ACCEPT_CUCUMBER"
	EnvBinary   = "INFRAWEAVE_ACCEPT_BINARY"
	// EnvNoDocker makes the suite treat the daemon as unreachable. The
	// harness feature's nested runs need that on a host whose daemon
	// answers, and no Docker variable can hide it: testcontainers falls
	// back to the default socket when DOCKER_HOST does not answer.
	EnvNoDocker = "INFRAWEAVE_ACCEPT_NO_DOCKER"
)

// errNoDocker is the reachability error EnvNoDocker reports.
var errNoDocker = errors.New(EnvNoDocker + "=1")

// RepoRoot is the module root, relative to test/acceptance, where the
// suite's test binary runs every step.
var RepoRoot = filepath.Join("..", "..")

// Suite is what every scenario of one test binary shares: the settings, the
// lazily started dependencies, the built binary and the skip record.
type Suite struct {
	features                []string
	Out, cucumber, CoverDir string
	requireDocker           bool
	dockerErr               error
	// target is what the scenarios' servers and tenants come from.
	target Target
	Deps   *deps.Dependencies
	// Deployment is the verified manifest whose services Deps borrows: an
	// E2E run's, or nil.
	Deployment *deployment.Manifest
	// T is the test that runs the features; steps read files through
	// internal/platform/testkit/repofiles with it.
	T testing.TB
	// Stress is the stress EnvStress puts the run under.
	Stress Stress

	launchOnce sync.Once
	launchers  Launchers
	launchErr  error

	// areas register each area's steps on every scenario.
	areas []func(*godog.ScenarioContext, *World)

	mu       sync.Mutex
	skipped  map[string][]string // scenario name → the tags that needed Docker
	refusals []scenarioRefusals  // each stressed scenario's store relay's
}

func newSuite(t *testing.T) *Suite {
	t.Helper()
	s := &Suite{
		T:             t,
		features:      FeaturePaths(),
		Out:           envOr(EnvOut, "out"),
		requireDocker: os.Getenv(EnvRequireDocker) == "1",
		Deps:          &deps.Dependencies{},
		skipped:       map[string][]string{},
		target:        Process,
	}
	var given bool
	s.CoverDir, given = CoverDir(t)
	// godog's report lands beside the coverage for specref parity --states.
	if given {
		s.cucumber = filepath.Join(s.CoverDir, "cucumber.json")
	}
	if v, ok := os.LookupEnv(EnvCucumber); ok {
		s.cucumber = v
	}
	var err error
	if s.Stress, err = ParseStress(os.Getenv(EnvStress)); err != nil {
		t.Fatal(err)
	}
	s.Deps.Migrate = func(ctx context.Context, dsn string) error {
		bin, err := Binary(ctx)
		if err != nil {
			return err
		}
		return Migrate(ctx, bin, s.CoverDir, dsn)
	}
	return s
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// CoverDir is where the subprocesses write coverage: make accept's
// -test.gocoverdir, so their counters merge with the test binary's, and
// otherwise a directory that is thrown away. given reports which.
func CoverDir(t *testing.T) (dir string, given bool) {
	t.Helper()
	if f := flag.Lookup("test.gocoverdir"); f != nil && f.Value.String() != "" {
		return f.Value.String(), true
	}
	return t.TempDir(), false
}

// The infraweave binary every test of this test binary runs.
var built struct {
	once sync.Once
	bin  string
	err  error
}

// Binary builds infraweave once per test binary, or uses the one a nesting
// run passed down. The binary outlives any one test, so it goes to a
// directory of its own that TestMain removes.
func Binary(ctx context.Context) (string, error) {
	built.once.Do(func() {
		if built.bin = os.Getenv(EnvBinary); built.bin != "" {
			return
		}
		root, err := filepath.Abs(RepoRoot)
		if err != nil {
			built.err = fmt.Errorf("repository root: %w", err)
			return
		}
		built.bin, built.err = BuildBinary(ctx, root, buildDir, "infraweave")
	})
	return built.bin, built.err
}

// The infraweavectl binary every test of this test binary runs.
var builtCtl struct {
	once sync.Once
	bin  string
	err  error
}

// CtlBinary builds infraweavectl once per test binary, beside infraweave.
// The harness feature's nested runs run no scenario that needs it.
func CtlBinary(ctx context.Context) (string, error) {
	builtCtl.once.Do(func() {
		root, err := filepath.Abs(RepoRoot)
		if err != nil {
			builtCtl.err = fmt.Errorf("repository root: %w", err)
			return
		}
		builtCtl.bin, builtCtl.err = BuildBinary(ctx, root, buildDir, "infraweavectl")
	})
	return builtCtl.bin, builtCtl.err
}

// DockerTags are the scenario's dependency tags that need a Docker daemon.
// @identity and @run-credentials only route work and provision no service.
// These are every dependency tag except @github, @gitlab, @bitbucket-cloud,
// @bitbucket-data-center and @azure-devops, which run in process, and @ai, whose
// provider is a fake on loopback, and @saml, whose identity provider is in
// process. @oidc needs Docker for navikt's mock-oauth2-server, beside its
// in-process issuer.
func DockerTags(tags []string) []string {
	var out []string
	for _, t := range tags {
		if !Exempt(t) && t != "@identity" && t != "@run-credentials" && t != "@ai" && t != "@saml" && t != "@github" && t != "@gitlab" &&
			t != "@bitbucket-cloud" && t != "@bitbucket-data-center" &&
			t != "@azure-devops" {
			out = append(out, t)
		}
	}
	return out
}

// launchersBound bounds the one-time Linux builds and runner image pull
// that every @docker scenario of the test binary shares. They run apart
// from the first caller's deadline: a capture replay gives its scenarios
// three minutes, and a cold build on a busy runner can take longer, so
// the first caller's deadline would kill the build and fail every later
// scenario with the error it left.
const launchersBound = 15 * time.Minute

// Launchers returns what a @docker scenario's launchers need, building it
// into buildDir from the module on first use. Close retains the shared
// immutable image cache for other suites.
func (s *Suite) Launchers(ctx context.Context) (*Launchers, error) {
	s.launchOnce.Do(func() {
		root, err := filepath.Abs(RepoRoot)
		if err != nil {
			s.launchErr = fmt.Errorf("repository root: %w", err)
			return
		}
		prepare, cancel := context.WithTimeout(context.WithoutCancel(ctx), launchersBound)
		defer cancel()
		s.launchErr = s.launchers.prepare(prepare, root, buildDir)
		s.Deps.OnClose(s.launchers.Close)
		if s.launchErr == nil && s.Stress.CPUs > 0 {
			s.launchers.capRuns(ctx, s.Stress.CPUs)
		}
	})
	return &s.launchers, s.launchErr
}

func (s *Suite) skip(name string, tags []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skipped[name] = tags
}

// buildDir holds the built binary for the life of the test binary.
var buildDir string

// MainWithBuild runs m's tests with a directory for the built binaries,
// which it removes after them, and returns their exit code.
func MainWithBuild(m *testing.M) int {
	var err error
	if buildDir, err = os.MkdirTemp("", "infraweave-build-"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(buildDir)
	return m.Run()
}

// Run is what one run of the features selects, and what its scenarios
// run against.
type Run struct {
	// Target is what the scenarios' servers and tenants come from; nil is
	// Process.
	Target Target
	// Partition and Tags select the scenarios as EnvGherkinPlacement and EnvTags
	// do.
	Partition, Tags string
	// Manifest is the deployment manifest of an infraweave-lab suite run.
	// The run borrows the services it names, targets what its suite file
	// names unless Target is set, and requires a Docker daemon; a manifest
	// it cannot read, verify or borrow fails the run before any scenario
	// starts.
	Manifest string
	// Report is the file godog's cucumber report goes to, over the
	// suite's; "-" writes none.
	Report string
}

// Features runs the features of the suite's settings with godog on the
// process target, each scenario with the steps areas register. It serves
// local-testcontainers alone: with deployment.EnvManifest set it fails
// before any scenario starts, because a run against a deployment goes
// through E2EFeatures.
func Features(t *testing.T, areas []func(*godog.ScenarioContext, *World)) {
	t.Helper()
	if os.Getenv(deployment.EnvManifest) != "" {
		t.Fatalf("%s is set: TestAccFeatures serves local-testcontainers, and a run against a deployment manifest goes through TestE2EFeatures",
			deployment.EnvManifest)
	}
	RunFeatures(t, areas, Run{Partition: os.Getenv(EnvGherkinPlacement), Tags: os.Getenv(EnvTags)})
}

// E2EFeatures runs the features of the suite's settings against the
// deployment of the infraweave-lab suite run deployment.EnvManifest names, on the
// target its suite file names. A missing or unusable manifest, or no
// Docker daemon, fails the run before any scenario starts; nothing skips.
func E2EFeatures(t *testing.T, areas []func(*godog.ScenarioContext, *World)) {
	t.Helper()
	file := os.Getenv(deployment.EnvManifest)
	if file == "" {
		t.Fatalf("%s is not set: TestE2EFeatures runs against an infraweave-lab suite run's deployment",
			deployment.EnvManifest)
	}
	RunFeatures(t, areas, Run{Manifest: file, Partition: os.Getenv(EnvGherkinPlacement), Tags: os.Getenv(EnvTags)})
}

// RunFeatures runs the features of the suite's settings that run selects
// with godog against run's target, each scenario with the steps areas
// register. Once it borrows run's manifest it writes the test binary's
// FIPS 140-3 record (TestBinaryFIPS) to the evidence directory. On a deployed target, a selected scenario that uses a
// ProcessOnly step fails the run before any scenario starts, naming the
// step.
func RunFeatures(t *testing.T, areas []func(*godog.ScenarioContext, *World), run Run) {
	t.Helper()
	s := newSuite(t)
	s.areas = areas
	if run.Manifest != "" {
		if err := s.borrow(t, run.Manifest); err != nil {
			t.Fatal(err)
		}
		if err := WriteTestBinaryFIPS(s.Out); err != nil {
			t.Fatal(err)
		}
	}
	if run.Target != nil {
		s.target = run.Target
	}
	switch run.Report {
	case "":
	case "-":
		s.cucumber = ""
	default:
		s.cucumber = run.Report
	}
	// A selection of no scenario fails before the Docker daemon is asked
	// for, so it fails the same way on a host without one.
	tags, err := Selection(s.features, run.Partition, run.Tags)
	if err != nil {
		t.Fatal(err)
	}
	if s.target.Name() == capabilityprofile.TargetDeployed {
		refusals, err := ProcessOnlyUses(s.features, tags, areas)
		if err != nil {
			t.Fatal(err)
		}
		if len(refusals) > 0 {
			t.Fatal(refusalError(refusals))
		}
	}
	s.dockerErr = errNoDocker
	if os.Getenv(EnvNoDocker) != "1" {
		s.dockerErr = deps.DockerReachable(t.Context())
	}
	if s.requireDocker && s.dockerErr != nil {
		t.Fatalf("%s=1, and no Docker daemon answers: %v", EnvRequireDocker, s.dockerErr)
	}
	t.Cleanup(func() {
		if err := s.Deps.Close(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	seed := time.Now().UnixNano()
	if v := os.Getenv(envSeed); v != "" {
		if seed, err = strconv.ParseInt(v, 10, 64); err != nil {
			t.Fatalf("%s: %v", envSeed, err)
		}
	}
	partition, cpus := run.Partition, 0
	if partition == kubernetesLab {
		if cpus, err = s.labNodeCPUs(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	concurrency := featureConcurrency(partition, cpus)
	fmt.Printf("acceptance: scenario order seed %d (%s=%d repeats it); partition %q; %s target; %d scenarios at once\n",
		seed, envSeed, seed, partition, s.target.Name(), concurrency)
	format := "pretty"
	if s.cucumber != "" {
		format += ",cucumber:" + s.cucumber
	}
	status := godog.TestSuite{
		ScenarioInitializer: s.initScenario,
		Options: &godog.Options{
			Format:      format,
			Paths:       s.features,
			Tags:        tags,
			Strict:      true,
			Randomize:   seed,
			Concurrency: concurrency,
		},
	}.Run()
	if s.Stress.store() {
		total, err := writeRefusals(s.Out, s.refusals)
		if err != nil {
			t.Error(err)
		}
		fmt.Printf("acceptance: the store relay refused %d of %d signed uploads and %d of %d "+
			"signed reads (%s)\n", total.UploadsRefused, total.Uploads, total.ReadsRefused,
			total.Reads, filepath.Join(s.Out, RefusalsFile))
	}
	if len(s.skipped) > 0 {
		names := slices.Sorted(func(yield func(string) bool) {
			for n := range s.skipped {
				if !yield(n) {
					return
				}
			}
		})
		fmt.Printf(
			"acceptance: no Docker daemon (%v), so %d scenarios were skipped:\n",
			s.dockerErr,
			len(names),
		)
		for _, n := range names {
			fmt.Printf("  %s (%s)\n", n, strings.Join(s.skipped[n], " "))
		}
		if s.requireDocker {
			t.Errorf("%s=1, and %d scenarios were skipped", EnvRequireDocker, len(names))
		}
	}
	if status != 0 {
		t.Fatal("acceptance features failed")
	}
}

// featureConcurrency is how many of partition's scenarios run at once,
// where the lab cluster's one node, if the partition has one, has
// nodeCPUs CPUs, or 0 when its CPUs are unbounded.
func featureConcurrency(partition string, nodeCPUs int) int {
	switch {
	case partition == "chat-service-integration":
		// A service's scenarios post to one channel, which takes about one
		// message a second, and each finds its own messages among the
		// channel's.
		return 1
	case partition == "vcs-provider-integration":
		// A provider's scenarios share its ingress port, test repositories
		// and hook routing. Their teardown must finish before the next
		// owner starts.
		return 1
	case partition == "cross-cloud-workers":
		// Each pool has one slot, and a stopped-pool scenario scales its
		// cloud's whole worker controller, every pool of that cloud, to
		// zero. Beside it, another scenario's run on that cloud waits
		// past its deadline and its in-flight run Pod is killed.
		return 1
	case partition == kubernetesLab && nodeCPUs > 0:
		// Every scenario's run Pods, helper Pods and attach streams share
		// the cluster's one node. Beyond one scenario per CPU, Pod start,
		// bootstrap and API latency grow with the host's GOMAXPROCS until
		// they spend deadlines a scenario sets for the product's own work,
		// such as a worker initialization policy's, and the suite fails
		// on a host with more CPUs than CI's. Bounded by the node, the
		// suite loads it alike at any host concurrency.
		return min(runtime.GOMAXPROCS(0), nodeCPUs)
	}
	return runtime.GOMAXPROCS(0)
}

// kubernetesLab is the capability profile tag group whose scenarios share
// the Terraform-owned lab cluster.
const kubernetesLab = "kubernetes-worker-execution"

// borrow lends Deps the services of the deployment manifest file names,
// once verified, targets what its suite file names, and requires a
// Docker daemon.
func (s *Suite) borrow(t *testing.T, file string) error {
	m, err := deployment.Borrow(t.Context(), s.Deps, file)
	if err != nil {
		return err //nolint:wrapcheck // names the manifest's section
	}
	target, err := LabTarget(t, m)
	if err != nil {
		return err
	}
	s.Deployment, s.target, s.requireDocker = m, target, true
	return nil
}

// labNodeCPUs is the CPU limit of the lab cluster's node container,
// rounded up, or 0 when the container has none. The node's kubelet reports
// the Docker host's CPUs as its capacity, not this limit, so the
// container's limit is read from Docker.
func (s *Suite) labNodeCPUs(ctx context.Context) (int, error) {
	cluster, err := s.Deps.Kubernetes(ctx)
	if err != nil {
		return 0, err //nolint:wrapcheck // names the lab
	}
	out, err := dockerCLI(ctx, nil, "inspect", "--format", "{{.HostConfig.NanoCpus}}", cluster.Container)
	if err != nil {
		return 0, err
	}
	return nodeCPUs(string(out))
}

// nodeCPUs is the CPU count of a container whose Docker NanoCpus limit is
// nano, rounded up.
func nodeCPUs(nano string) (int, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(nano), 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: the borrowed node's CPU limit %q", deps.ErrBorrowed, strings.TrimSpace(nano))
	}
	return int((n + 1e9 - 1) / 1e9), nil
}

// StepWorld is a scenario's World on target, with the deployment
// manifest m, before its first step, for a step package's go test
// functions that call its steps outside a suite.
func StepWorld(t *testing.T, target Target, m *deployment.Manifest) *World {
	return newWorld(&Suite{T: t, target: target, Deployment: m})
}

// BeginStepWorld begins the scenario of a StepWorld on its target, as a
// suite does before a scenario's first step, and answers the function
// that ends it as a suite does after the scenario's last hook.
func BeginStepWorld(ctx context.Context, t *testing.T, w *World) (func(context.Context) error, error) {
	w.Dir = t.TempDir()
	if err := w.target().begin(ctx, w); err != nil {
		return nil, err
	}
	return func(ctx context.Context) error { return w.Suite.endScenario(ctx, w, nil) }, nil
}

// newWorld is a scenario's World in s, before its first step.
func newWorld(s *Suite) *World {
	return &World{
		Suite: s, Tokens: map[string]string{}, IDs: map[string]string{},
		Keys:    map[string]crypto.Signer{},
		Answers: map[string][][]byte{}, Jar: NewJar(), Settings: map[string]map[string]any{},
	}
}

func (s *Suite) initScenario(sc *godog.ScenarioContext) {
	w := newWorld(s)
	sc.Before(func(ctx context.Context, p *godog.Scenario) (context.Context, error) {
		w.Name = p.Name
		for _, t := range p.Tags {
			w.Tags = append(w.Tags, t.Name)
		}
		if need := DockerTags(w.Tags); len(need) > 0 && s.dockerErr != nil {
			s.skip(p.Name, need)
			return ctx, godog.ErrSkip
		}
		w.CoverDir = s.CoverDir
		dir, err := os.MkdirTemp("", "infraweave-accept-")
		if err != nil {
			return ctx, fmt.Errorf("scenario dir: %w", err)
		}
		w.Dir = dir
		if procs := s.Stress.procs(); procs != "" {
			w.Setenv("GOMAXPROCS", procs)
		}
		return ctx, w.target().begin(ctx, w)
	})

	for _, register := range s.areas {
		register(sc, w)
	}
	// Godog runs After hooks in registration order. Stop area-owned workers
	// while their API, database and workspace still exist.
	// Each hook returns only its own failure: godog already carries the
	// scenario's error and appends whatever a hook returns to it.
	sc.After(func(ctx context.Context, _ *godog.Scenario, failed error) (context.Context, error) {
		ctx = context.WithoutCancel(ctx)
		return ctx, s.endScenario(ctx, w, failed)
	})
}

// endScenario removes what the scenario w left, keeping its evidence when
// failed, and answers every failure of its own, joined.
func (s *Suite) endScenario(ctx context.Context, w *World, failed error) error {
	var err error
	if w.Dir != "" {
		err = w.target().end(ctx, w)
	}
	for _, f := range w.afterCleanup {
		f()
	}
	w.afterCleanup = nil
	if failed != nil && w.Dir != "" {
		err = errors.Join(err, w.evidence(ctx))
	}
	for _, srv := range w.Servers {
		err = errors.Join(err, srv.Stop(ctx))
	}
	if w.storeRelay != nil {
		s.mu.Lock()
		s.refusals = append(s.refusals, scenarioRefusals{w.Name, w.storeRelay.Refusals()})
		s.mu.Unlock()
		err = errors.Join(err, w.storeRelay.Close(ctx))
	}
	if w.db != nil {
		err = errors.Join(err, w.db.Drop(ctx))
	}
	if w.OwnPG != nil {
		err = errors.Join(err, w.OwnPG.Terminate(ctx))
	}
	for _, f := range w.Fakes {
		f.Stop()
	}
	if w.Dir != "" {
		err = errors.Join(err, os.RemoveAll(w.Dir))
	}
	return err
}
