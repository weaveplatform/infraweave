package lab

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudresources"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/deployedserver"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices/slack"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices/teams"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/azuredevops"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/bitbucketcloud"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/bitbucketdatacenter"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/gitlab"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localk3scluster"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localtestcontainers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/trace"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// RunSettings are run's settings, the run section of infraweave-lab's
// configuration: INFRAWEAVE_LAB_RUN_TAGS sets run.tags.
type RunSettings struct {
	// HostingEnvironment and CapabilityProfile select the definition of
	// test/lab/hosting-environments that run, up and capability-profile
	// show act on.
	HostingEnvironment string `mapstructure:"hosting-environment"`
	CapabilityProfile  string `mapstructure:"capability-profile"`
	// ParallelJobPartition is the pull request parallel job partition a
	// capability profile placed in the parallel job partitions runs; empty
	// runs them all.
	ParallelJobPartition string `mapstructure:"parallel-job-partition"`
	// ProvisionedTestInfrastructure stands up another infrastructure than
	// the capability profile's file names.
	ProvisionedTestInfrastructure string `mapstructure:"provisioned-test-infrastructure"`
	// Tags narrows the capability profile's gherkin feature scenarios with a
	// Cucumber tag expression.
	Tags string `mapstructure:"tags"`
	// Features are the feature files, relative to test/acceptance, the run
	// reads instead of the capability profile's features.
	Features []string `mapstructure:"features"`
	// Stress is INFRAWEAVE_ACCEPT_STRESS for the run.
	Stress string `mapstructure:"stress"`
	// Directory is the run directory; empty is
	// DefaultRunDirectory/<hosting-environment>/<capability-profile>.
	Directory string `mapstructure:"directory"`
	// TestSelection is a test selection file that the run keeps: a capability
	// profile placed in the parallel job partitions runs whole when the test selection
	// names its parallel job partition, and any other when the test selection lists
	// it.
	TestSelection string `mapstructure:"test-selection"`
	// DryRun prints the resolved run and exits before anything is provisioned;
	// Output is its format, text or json.
	DryRun bool   `mapstructure:"dry-run"`
	Output string `mapstructure:"output"`
	// All runs go-acceptance-packages with Go's test cache off and its tests
	// shuffled.
	All bool `mapstructure:"all"`
	// Root is the Terraform root the local-docker-services and
	// local-k3s-cluster infrastructures apply; a relative path is relative
	// to the repository, and empty is localdockerservices.DefaultRoot.
	Root string `mapstructure:"root"`
	// Terraform and Docker are the executables the local-docker-services
	// and local-k3s-cluster infrastructures run; empty is terraform and
	// docker on the PATH.
	Terraform string `mapstructure:"terraform"`
	Docker    string `mapstructure:"docker"`
	// VersionControlProvider is the provider a run on hosted-vcs-providers
	// reaches, as its @version-control-provider: tag's suffix names it.
	VersionControlProvider string `mapstructure:"version-control-provider"`
	// ChatService is the chat service a run on hosted-chat-services reaches,
	// as its @chat-service: tag's suffix names it.
	ChatService string `mapstructure:"chat-service"`
	// Summary is a file, such as $GITHUB_STEP_SUMMARY, the run appends
	// its outcome to as one Markdown line.
	Summary string `mapstructure:"summary"`
	// CloudInputs, WorkerArtifacts and ServerImage are what a run on
	// managed-cloud-platform starts from: each cloud's private inputs file
	// as <cloud>=<absolute path>, the published worker-artifacts.json and
	// the server image pinned by digest.
	CloudInputs     []string `mapstructure:"cloud-inputs"`
	WorkerArtifacts string   `mapstructure:"worker-artifacts"`
	ServerImage     string   `mapstructure:"server-image"`
	// CapabilityProfiles is the selection preflight reviews; empty is every
	// capability profile of the hosting environment's managed cloud platform.
	CapabilityProfiles []string `mapstructure:"capability-profiles"`
	// JobTimeoutMinutes is the timeout of the CI job a cloud run runs in.
	JobTimeoutMinutes int `mapstructure:"job-timeout-minutes"`
	// RunState is the run-state store of a managed-cloud-platform run,
	// s3://<bucket> or file:///<directory>; RunStateRole the role the S3
	// store assumes, and RunStateRegion its bucket's region.
	RunState       string `mapstructure:"run-state"`
	RunStateRole   string `mapstructure:"run-state-role"`
	RunStateRegion string `mapstructure:"run-state-region"`
	// Owner is the owner of a managed-cloud-platform run down rebuilds
	// from the run-state store alone.
	Owner string `mapstructure:"owner"`
	// WorkerPoolClouds, CredentialIssuingPaths and RunDeploysIntoClouds
	// are the worker-pool-cloud, credential-issuing-path and
	// run-deploys-into-cloud dimension selections a cloud capability
	// profile's run reads.
	WorkerPoolClouds       []string `mapstructure:"worker-pool-cloud"`
	CredentialIssuingPaths []string `mapstructure:"credential-issuing-path"`
	RunDeploysIntoClouds   []string `mapstructure:"run-deploys-into-cloud"`
	// Coverage runs a managed-cloud-platform run on the -cover images
	// CoverImages name, the images.json files of the server-image and
	// worker-artifacts publications, and collects the deployment's
	// coverage after each capability profile.
	Coverage    bool     `mapstructure:"coverage"`
	CoverImages []string `mapstructure:"cover-images"`
}

// services are the local-docker-services and local-k3s-cluster
// infrastructures' settings of
// s.
func (s RunSettings) services() localdockerservices.Settings {
	return localdockerservices.Settings{Root: s.Root, Terraform: s.Terraform, Docker: s.Docker}
}

// cloud is the managed cloud platform's settings of s.
func (s RunSettings) cloud() managedcloudplatform.Settings {
	return managedcloudplatform.Settings{
		CloudInputs: s.CloudInputs, WorkerArtifacts: s.WorkerArtifacts, ServerImage: s.ServerImage,
		JobTimeoutMinutes: s.JobTimeoutMinutes, CapabilityProfiles: s.CapabilityProfiles,
		Terraform: s.Terraform, Docker: s.Docker,
		RunState: s.RunState, RunStateRole: s.RunStateRole, RunStateRegion: s.RunStateRegion,
		Coverage: s.Coverage, CoverImages: s.CoverImages,
	}
}

// DefaultRunDirectory holds a run's directory when --directory names none,
// relative to the repository: <hosting-environment>/<capability-profile>
// below it, in test/acceptance/out, whose contents a failed CI job uploads.
const DefaultRunDirectory = "test/acceptance/out/lab"

// ErrRun is returned for a run that cannot start.
var ErrRun = errors.New("run")

// tools are what run starts its commands through.
type tools struct {
	commands command.Runner
	goTool   string
	git      string
	// platforms returns the platforms a command run with c in the
	// repository at root can run a capability profile on.
	platforms func(c *Config, root string) *testinfrastructure.Registry
	// controls returns the failure controls of the local-k3s-cluster infrastructure
	// a command run with c in the repository at root provisions, from
	// base, which names everything but that infrastructure.
	controls func(c *Config, root string, base localk3scluster.Controls) controller
	// cloudControls returns the managed cloud platform's controls from
	// base; nil is cloudControls.
	cloudControls func(base managedcloudplatform.Controls) cloudController
	// dir is where the repository is looked for; empty is the working
	// directory.
	dir     string
	environ func() []string
	// gh returns gh run in the repository at root; nil is the gh on PATH.
	gh func(root string) selection.GH
	// cloudProviders returns the cloud providers a managed cloud platform
	// run reaches each cloud through; nil registers none.
	cloudProviders func() *provider.Registry
}

func defaultTools() tools {
	t := tools{
		commands: command.Exec{}, goTool: "go", git: "git", controls: clusterControls, environ: os.Environ,
		// The aws provider's web identity token file lives in the
		// system's temporary directory, which exists on every runner; a
		// job's runner holds no other run.
		cloudProviders: func() *provider.Registry { return cloudProviders(provider.CLI{}, os.TempDir()) },
	}
	t.platforms = func(c *Config, root string) *testinfrastructure.Registry {
		return registry(c, root, t.cloudProviders())
	}
	return t
}

// registry holds every platform infraweave-lab provides, the managed
// cloud platform reaching each cloud through providers and each version
// control provider of vcs-provider-integration attached to its deployment.
func registry(c *Config, root string, providers *provider.Registry) *testinfrastructure.Registry {
	var r testinfrastructure.Registry
	r.Register(capabilityprofile.InfrastructureLocalTestcontainers, localtestcontainers.Provisioner{})
	services := localdockerservices.New(c.Run.services(), root)
	services.Deployed = deployedserver.New(c.Run.services(), root)
	r.Register(capabilityprofile.InfrastructureLocalDockerServices, services)
	r.Register(capabilityprofile.InfrastructureLocalK3sCluster, localk3scluster.New(c.Run.services(), root))
	r.Register(
		capabilityprofile.InfrastructureHostedVCSProviders,
		hostedvcsproviders.New(hostedvcsproviders.Settings{Services: c.Run.services(), Provider: c.Run.VersionControlProvider}, root, vcsProviders()),
	)
	r.Register(
		capabilityprofile.InfrastructureHostedChatServices,
		hostedchatservices.New(hostedchatservices.Settings{Services: c.Run.services(), Service: c.Run.ChatService}, root, chatServices()),
	)
	cloud := managedcloudplatform.New(c.Run.cloud(), providers, root)
	cloud.VersionControlProviders = hostedvcsproviders.Cloud{Settings: hostedvcsproviders.Settings{Services: c.Run.services()}, Repository: root, Registry: vcsProviders()}
	r.Register(capabilityprofile.InfrastructureManagedCloudPlatform, cloud)
	r.Register(capabilityprofile.InfrastructureBootstrappedCloudResources, cloudresources.New())
	return &r
}

// VersionControlProviders are the IDs of the providers hosted-vcs-providers
// reaches, in the registry's order, as each one's
// @version-control-provider: tag names it.
func VersionControlProviders() []string { return vcsProviders().Names() }

// vcsProviders are the providers hosted-vcs-providers runs
// vcs-provider-integration against; a new provider is its package and one
// line here.
func vcsProviders() *hostedvcsproviders.Registry {
	return hostedvcsproviders.MustRegistry(
		github.Provider{},
		gitlab.Provider{},
		bitbucketcloud.Provider{},
		azuredevops.Provider{},
		bitbucketdatacenter.Provider{},
	)
}

// ChatServices are the names of the services hosted-chat-services reaches, in
// the registry's order, as each one's @chat-service: tag names it.
func ChatServices() []string { return chatServices().Names() }

// chatServices are the services hosted-chat-services runs
// chat-service-integration against; a new service is its package and one
// line here.
func chatServices() *hostedchatservices.Registry {
	return hostedchatservices.MustRegistry(slack.Service{}, teams.Service{})
}

func newRun(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run a capability profile's gherkin feature scenarios or Go packages",
		Long: "run runs one capability profile of test/lab/hosting-environments, selected by\n" +
			"--hosting-environment and --capability-profile, and fails unless it passes:\n\n" +
			"  - a capability profile of gherkin feature scenarios on local-testcontainers runs\n" +
			"    TestAccFeatures: testcontainers starts what each gherkin feature scenario\n" +
			"    needs, and the coverage and cucumber.json go to cover/accept;\n" +
			"  - one on any other infrastructure, its own or the one the flag below names,\n" +
			"    runs TestE2EFeatures:\n" +
			"    the platform provisions a deployment, the gherkin feature scenarios run\n" +
			"    against its manifest acceptance.json, and the platform removes the\n" +
			"    deployment and verifies its\n" +
			"    absence on every exit; the coverage goes to coverage/ in the run directory;\n" +
			"  - go-acceptance-packages, which runs go-packages, runs every TestAcc test but\n" +
			"    TestAccFeatures in every package, with the coverage in cover/go-acceptance-packages; Go's\n" +
			"    test cache decides which packages run again;\n" +
			"  - on a cloud hosting environment, aws, azure or gcp, without\n" +
			"    --capability-profile, every capability profile its managed cloud platform\n" +
			"    lists runs on one deployment, provisioned once and torn down once, each\n" +
			"    into profiles/<name>/ with its own result.json, coverage/ and log, listed\n" +
			"    in profiles.json; --capability-profile runs one alone on a deployment of\n" +
			"    its own. A failed capability profile does not stop the next unless the\n" +
			"    deployment it leaves is unhealthy.\n\n" +
			"make accept and make accept-go-packages call run; it is the only entry point to\n" +
			"the acceptance runs. product-feature-acceptance is placed in the pull request's\n" +
			"parallel job partitions: --parallel-job-partition runs one of them, as each pull\n" +
			"request job does, and without it the run takes them all in one go test.\n\n" +
			"--features runs exactly the listed feature files of the placement.\n" +
			"--test-selection runs what a test selection selects, always whole: a capability profile placed in\n" +
			"the parallel job partitions runs when the test selection names --parallel-job-partition,\n" +
			"or, without it, any parallel job partition; any other runs when the test selection lists\n" +
			"it. One with nothing selected prints \"nothing selected\" and exits 0;\n" +
			"go-acceptance-packages always runs. --all runs go-acceptance-packages with Go's test\n" +
			"cache off and its tests shuffled, as make accept ALL=1 and make gate do;\n" +
			"gherkin feature scenarios always run uncached.\n\n" +
			"A run of gherkin feature scenarios passes only when at least one ran and every\n" +
			"step passed, so a skipped or undefined step fails it. The run directory receives\n" +
			"the platform's records, evidence/acceptance.log and result.json, which run also\n" +
			"prints to standard output; progress lines go to standard error.",
		Example: "  # The core parallel job partition; make accept PARALLEL_JOB_PARTITION=core runs the same\n" +
			"  infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition core\n\n" +
			"  # The policy workflows on Terraform-owned Docker services, under FIPS\n" +
			"  infraweave-lab run --hosting-environment local-machine --capability-profile policy-workflows --fips --directory /tmp/infraweave-lab-policies\n\n" +
			"  # Two feature files of the core parallel job partition, narrowed to one tag\n" +
			"  infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition core \\\n" +
			"    --features features/stacks/destroy.feature,features/stacks/dependencies.feature --tags @case:success\n\n" +
			"  # The core parallel job partition, when a test selection selects it\n" +
			"  infraweave-lab select-tests > test-selection.json && infraweave-lab run --hosting-environment local-machine \\\n" +
			"    --capability-profile product-feature-acceptance --parallel-job-partition core --test-selection test-selection.json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return t.run(cmd) },
	}
	selectorFlags(cmd, []string{flagHostingEnvironment}, flagHostingEnvironment, flagParallelJobPartition)
	setting := func(name, usage string) {
		_ = cmd.Flags().SetAnnotation(name, testselection.SettingKey, []string{"run." + name})
		cmd.Flags().Lookup(name).Usage = usage
	}
	// A list bound to run.capability-profiles, the key preflight's selection
	// binds too, since a cloud run takes several capability profiles on one
	// deployment; run.capability-profile, the key the other commands bind,
	// still names one from a --config file.
	cmd.Flags().StringSlice(flagCapabilityProfile, nil, "")
	_ = cmd.Flags().SetAnnotation(flagCapabilityProfile, testselection.SettingKey, []string{"run.capability-profiles"})
	cmd.Flags().Lookup(flagCapabilityProfile).Usage = selectorUsage[flagCapabilityProfile] +
		"On a cloud hosting environment, names its managed cloud platform lists,\n" +
		"repeated or comma separated, run together on one deployment, and a dimension\n" +
		"flag is refused beside more than one.\n" +
		"Default: none; on a cloud hosting environment every capability profile its\n" +
		"managed cloud platform lists runs on one deployment; elsewhere it is required.\n" +
		"When: always on local-machine, naming one; on a cloud hosting environment, to run\n" +
		"one capability profile alone on a deployment of its own, or several together."
	cmd.Flags().StringSlice("worker-pool-cloud", nil, "")
	setting("worker-pool-cloud", "Worker pool cloud dimension a cloud capability profile's run narrows to,\n"+
		"the gherkin feature scenarios tagged @worker-pool-cloud:<value> for any value.\n"+
		"Values: the hosting environment's workerPoolClouds (aws, azure, gcp), repeated\n"+
		"or comma separated; any other value is refused before provisioning.\n"+
		"Default: none; the capability profile's run takes every worker pool cloud.\n"+
		"When: with --capability-profile on a cloud hosting environment; without it the\n"+
		"flag is refused.")
	cmd.Flags().StringSlice("credential-issuing-path", nil, "")
	setting("credential-issuing-path", "Credential issuing path dimension a cloud capability profile's run narrows to,\n"+
		"the gherkin feature scenarios tagged @credential-issuing-path:<value> for any value.\n"+
		"Values: the capability profile's declared credential issuing paths\n"+
		"(infraweave-issued-oidc-token, server-assumed-cloud-role,\n"+
		"worker-assumed-cloud-role), repeated or comma separated; any other value, or\n"+
		"a capability profile that declares no such dimension, is refused before\n"+
		"provisioning.\n"+
		"Default: none; the capability profile's run takes every credential issuing path.\n"+
		"When: with --capability-profile cloud-credential-federation on a cloud hosting\n"+
		"environment; without --capability-profile the flag is refused.")
	cmd.Flags().StringSlice("run-deploys-into-cloud", nil, "")
	setting("run-deploys-into-cloud", "Run deploys into cloud dimension a cloud capability profile's run narrows to,\n"+
		"the gherkin feature scenarios tagged @run-deploys-into-cloud:<value> for any value:\n"+
		"the clouds whose relying parties the runs reach.\n"+
		"Values: the capability profile's declared clouds (aws, azure, gcp), repeated or\n"+
		"comma separated; any other value, or a capability profile that declares no\n"+
		"such dimension, is refused before provisioning.\n"+
		"Default: none; the capability profile's run takes every cloud it declares.\n"+
		"When: with --capability-profile cloud-credential-federation on a cloud hosting\n"+
		"environment; without --capability-profile the flag is refused.")
	cmd.Flags().String("provisioned-test-infrastructure", "", "")
	setting("provisioned-test-infrastructure", "Provisioned test infrastructure to run the capability profile on, in place of the\n"+
		"one its file names.\n"+infrastructureValues+
		"Default: the capability profile's provisioned test infrastructure.\n"+
		"When: to run a local-testcontainers capability profile's gherkin feature scenarios\n"+
		"against Terraform-owned services, such as product-feature-acceptance on\n"+
		"local-docker-services.")
	cmd.Flags().String("tags", "", "")
	setting("tags", "Cucumber tag expression that narrows the capability profile's\n"+
		"gherkin feature scenarios: the run takes those that match both the\n"+
		"capability profile's tag expression and this one.\n"+
		"Values: a tag expression, such as '@case:success and not @vcs'.\n"+
		"Default: INFRAWEAVE_ACCEPT_TAGS from the environment, or no narrowing.\n"+
		"When: to run a few gherkin feature scenarios of a capability profile while you\n"+
		"work on them.")
	cmd.Flags().StringSlice("features", nil, "")
	setting("features", "Feature files to run instead of the capability profile's features; the run\n"+
		"fails unless every gherkin feature scenario came from these files.\n"+
		"Values: paths relative to test/acceptance below the capability profile's feature\n"+
		"path, comma separated or repeated, such as features/stacks/destroy.feature. A\n"+
		"path outside the capability profile's feature path is refused.\n"+
		"Default: the capability profile's features.\n"+
		"When: to run the feature files a test selection selects, or the one you are writing.")
	cmd.Flags().String("stress", "", "")
	cmd.Flags().Lookup("stress").NoOptDefVal = acceptancerun.DefaultStress
	setting("stress", "Host stress the acceptance run applies, as INFRAWEAVE_ACCEPT_STRESS.\n"+
		"Values: --stress=<list> of refuse=<share of signed uploads the object store\n"+
		"refuses, 0 to 1>, latency=<delay on each object store request> and\n"+
		"cpus=<CPUs for each run container>, each optional; --stress alone is\n"+
		acceptancerun.DefaultStress+", make accept-stress's default.\n"+
		"Default: none; INFRAWEAVE_ACCEPT_STRESS from the environment, if set, applies.\n"+
		"When: to reproduce the weekly stress run, or a timing failure on a busy host.")
	cmd.Flags().String("directory", "", "")
	setting("directory", "Run directory: the platform's records, the deployment manifest, the evidence\n"+
		"and result.json, and the coverage of a run on any infrastructure but local-testcontainers.\n"+
		"Values: a new or empty directory. One with anything in it is refused, so an\n"+
		"earlier run is never adopted.\n"+
		"Default: "+DefaultRunDirectory+"/<hosting-environment>/<capability-profile> in the\n"+
		"repository, emptied first.\n"+
		"When: in CI, to place the run under the runner's temporary directory; locally,\n"+
		"to keep two runs' records side by side.")
	cmd.Flags().String("test-selection", "", "")
	setting("test-selection", "Test selection file that the run keeps.\n"+
		"Values: the JSON file infraweave-lab select-tests printed. A capability profile placed in\n"+
		"the parallel job partitions runs whole when the test selection names its\n"+
		"parallel job partition, or any with no --parallel-job-partition; any other runs whole when\n"+
		"the test selection lists it. One with nothing selected prints \"nothing selected\" and\n"+
		"exits 0. A test selection that selects everything runs every capability profile, and\n"+
		"go-acceptance-packages always runs: Go's test cache decides its packages.\n"+
		"--features with --test-selection is refused.\n"+
		"Default: none; the capability profile runs whole.\n"+
		"When: to run only what a change selects.")
	cmd.Flags().Bool("dry-run", false, "")
	setting("dry-run", "Print the run that would start, and exit 0 before anything is provisioned.\n"+
		"The resolved run is the hosting environment, the capability profiles, the gherkin\n"+
		"tag expression narrowed by every dimension, the parallel job partitions and the Go\n"+
		"packages. Every refusal a run applies to its settings applies, so a value the\n"+
		"capability profile does not declare is refused; the inputs a cloud run provisions\n"+
		"from, such as --cloud-inputs, are not required. It starts no Docker, cluster or cloud\n"+
		"stage and writes no run directory.\n"+
		"Values: true or false.\n"+
		"Default: false.\n"+
		"When: to check what a flag combination, or a test selection, would run.")
	cmd.Flags().String("output", dryRunText, "")
	setting("output", "Format of the dry run.\n"+
		"Values: text, or json for the same fields as one JSON object.\n"+
		"Default: text.\n"+
		"When: with --dry-run, json to read the run in a script. Without --dry-run it is refused.")
	cmd.Flags().Bool("all", false, "")
	setting("all", "Turn Go's test cache off and shuffle go-acceptance-packages' tests: -count=1\n"+
		"-shuffle=on. A capability profile of gherkin feature scenarios always runs\n"+
		"uncached, so it refuses --all.\n"+
		"Values: true or false.\n"+
		"Default: false: the cache replays every unchanged package.\n"+
		"When: in a local full run, as make accept ALL=1 and make gate do; never in CI.")
	cmd.Flags().Bool("fips", false, "Build and run under the certified FIPS 140-3 module: GOFIPS140=certified\n"+
		"and GODEBUG=fips140=only, as the Makefile's FIPS=1 sets. On managed-cloud-platform it also\n"+
		"deploys every server and worker controller with fips140=only, and fails unless each\n"+
		"reports that mode on the test binary's module, which evidence/fips.json records.\n"+
		"Values: true or false.\n"+
		"Default: false.\n"+
		"When: to reproduce a FIPS shard; it is the fips setting, so INFRAWEAVE_LAB_FIPS\n"+
		"or fips in --config sets it too.")
	dockerServicesFlags(cmd)
	cmd.Flags().String("version-control-provider", "", "")
	setting("version-control-provider", "Version control provider a run on hosted-vcs-providers reaches, or the one a cloud\n"+
		"run of vcs-provider-integration narrows its version-control-provider dimension to;\n"+
		"other infrastructures ignore it.\n"+
		"Values: "+strings.Join(vcsProviders().Names(), ", ")+", as each\n"+
		"provider's @version-control-provider: tag names it.\n"+
		"Default: none; a run on hosted-vcs-providers fails without it.\n"+
		"When: with --capability-profile vcs-provider-integration, once for each\n"+
		"provider, as vcs-provider-integration.yml's matrix does.")
	cmd.Flags().String("chat-service", "", "")
	setting("chat-service", "Chat service a run on hosted-chat-services reaches; other infrastructures\n"+
		"ignore it.\n"+
		"Values: "+strings.Join(ChatServices(), ", ")+", as each\n"+
		"service's @chat-service: tag names it.\n"+
		"Default: none; a run on hosted-chat-services fails without it.\n"+
		"When: with --capability-profile chat-service-integration, once for each\n"+
		"service, as chat-service-integration.yml's matrix does.")
	cmd.Flags().String("summary", "", "")
	setting("summary", "File to append the run's outcome to, as one Markdown line: passed, failed with\n"+
		"what failed, or skipped with why; a whole cloud run writes one such line for each\n"+
		"capability profile and one for its cleanup.\n"+
		"Values: a path; the file is created when it does not exist.\n"+
		"Default: none; no summary is written.\n"+
		"When: in CI, naming $GITHUB_STEP_SUMMARY.")
	cloudRunFlags(cmd)
	runStateFlags(cmd)
	return cmd
}

func (t tools) run(cmd *cobra.Command) error {
	cat, c, err := catalog(cmd)
	if err != nil {
		return err
	}
	if err := dryRunOutput(c.Run); err != nil {
		return err
	}
	named, err := namedProfiles(cat, &c.Run)
	if err != nil {
		return err
	}
	s, whole, err := runSelection(cat, c.Run)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRun, err)
	}
	if err := parallelJobPartition(s, cat.Placement(), c.Run); err != nil {
		return fmt.Errorf("%w: %w", ErrRun, err)
	}
	o := acceptancerun.Options{
		Suite:                s,
		ParallelJobPartition: c.Run.ParallelJobPartition,
		Platform:             capabilityprofile.Infrastructure(c.Run.ProvisionedTestInfrastructure),
		Tags:                 c.Run.Tags,
		Features:             c.Run.Features,
		FIPS:                 c.FIPS,
		Stress:               c.Run.Stress,
		Environ:              t.environ(),
		All:                  c.Run.All,
		// Several named profiles make a whole run, which cloudSelection
		// leaves narrowed to them.
		CapabilityProfiles: several(named),
	}
	if o.Platform == "" {
		o.Platform = s.ProvisionedTestInfrastructure
	}
	if refused := cloudSelection(&o, c.Run, whole); refused != "" {
		return fmt.Errorf("%w: %s", ErrRun, refused)
	}
	if !slices.Contains(capabilityprofile.Infrastructures, o.Platform) {
		return fmt.Errorf("%w: provisioned test infrastructure %q is not one of %v", ErrRun, o.Platform, capabilityprofile.Infrastructures)
	}
	if refused := cloudRunSettings(c.Run, o.Platform); refused != "" {
		return fmt.Errorf("%w: %s", ErrRun, refused)
	}
	if !c.Run.DryRun {
		if missing := missingCloudRunSettings(c.Run, o.Platform); missing != "" {
			return fmt.Errorf("%w: %s", ErrRun, missing)
		}
	}
	// A dry run provisions nothing, so it needs no run state, but one it is
	// given is checked as a run checks it.
	if !c.Run.DryRun || c.Run.RunState != "" {
		if err := checkRunState(o.Platform, c.Run); err != nil {
			return fmt.Errorf("%w: %w", ErrRun, err)
		}
	}
	var chosen *testselection.Selection
	var nothing string
	if c.Run.TestSelection != "" {
		if len(c.Run.Features) > 0 {
			return fmt.Errorf("%w: --test-selection and --features both choose the features to run; give one", ErrRun)
		}
		pl, err := testselection.Read(c.Run.TestSelection)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrRun, err)
		}
		chosen = pl
		if nothing = unselectedReason(pl, s, c.Run.ParallelJobPartition); nothing != "" && !c.Run.DryRun {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: nothing selected: %s\n", s.ID(), nothing)
			return nil
		}
	}
	if c.Run.DryRun {
		return t.dryRun(cmd, cat, c, s, whole, o, chosen, nothing)
	}
	if o.Root, err = repositoryRoot(t.dir); err != nil {
		return err
	}
	p, err := t.platforms(c, o.Root).Lookup(o.Platform)
	if err != nil {
		return fmt.Errorf("%w: capability profile %s: %w", ErrRun, s.ID(), err)
	}
	if o.Directory, err = runDirectory(o.Root, c.Run.Directory, s); err != nil {
		return err
	}
	lab := acceptancerun.Lab{
		Commands: t.commands, Go: t.goTool, Git: t.git, Out: cmd.OutOrStdout(),
		Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{}),
	}
	var result journal.Result
	if runner, ok := p.(acceptancerun.SuiteRunner); ok {
		result, err = runner.RunSuite(cmd.Context(), lab, o)
	} else {
		result, err = lab.Run(cmd.Context(), p, o)
	}
	if raw, merr := json.Marshal(result); merr == nil {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(raw))
	}
	if c.Run.Summary != "" {
		if o.Platform == capabilityprofile.InfrastructureManagedCloudPlatform {
			err = errors.Join(err, appendCloudSummary(c.Run.Summary, s.HostingEnvironment, result))
		} else {
			err = errors.Join(err, appendSummary(c.Run.Summary, result, err))
		}
	}
	if err != nil {
		return fmt.Errorf("%s: %w", s.ID(), err)
	}
	return nil
}

// runSelection is the capability profile rs selects from cat, or, on a
// cloud hosting environment given no --capability-profile, a definition
// of the hosting environment alone, which whole reports: a run of every
// capability profile its managed cloud platform lists.
func runSelection(cat *capabilityprofile.Catalog, rs RunSettings) (capabilityprofile.Definition, bool, error) {
	if rs.CapabilityProfile == "" {
		if env, err := cat.Environment(rs.HostingEnvironment); err == nil && env.ManagedCloudPlatform != nil {
			return capabilityprofile.Definition{
				HostingEnvironment: rs.HostingEnvironment, ProvisionedTestInfrastructure: capabilityprofile.InfrastructureManagedCloudPlatform,
			}, true, nil
		}
	}
	d, err := selected(cat, rs)
	return d, false, err
}

// dryRunOutput refuses an --output that is no dry run format, or one
// other than text without --dry-run, whose output it formats.
func dryRunOutput(rs RunSettings) error {
	if !slices.Contains([]string{dryRunText, dryRunJSON}, rs.Output) {
		return fmt.Errorf("%w: --output %q is none of %s, %s", ErrRun, rs.Output, dryRunText, dryRunJSON)
	}
	if rs.Output != dryRunText && !rs.DryRun {
		return fmt.Errorf("%w: --output formats the dry run, so it needs --dry-run", ErrRun)
	}
	return nil
}

// several is names when it holds more than one, and nil otherwise.
func several(names []string) []string {
	if len(names) > 1 {
		return names
	}
	return nil
}

// namedProfiles are the capability profiles rs names: run's
// --capability-profile list, or a --config file's run.capability-profile.
// One is the run's capability profile, as rs.CapabilityProfile. Several
// run together on one deployment of the hosting environment's managed
// cloud platform, which must list each, so rs.CapabilityProfile stays
// empty and the run is a whole run narrowed to them. A dimension flag
// narrows one capability profile, so beside several it is refused, as are
// several off a managed cloud platform.
func namedProfiles(cat *capabilityprofile.Catalog, rs *RunSettings) ([]string, error) {
	names := rs.CapabilityProfiles
	if len(names) == 0 && rs.CapabilityProfile != "" {
		names = []string{rs.CapabilityProfile}
	}
	if len(names) <= 1 {
		if len(names) == 1 {
			rs.CapabilityProfile = names[0]
		}
		return names, nil
	}
	list := strings.Join(names, ", ")
	if !slices.Contains(capabilityprofile.HostingEnvironments, rs.HostingEnvironment) {
		return nil, fmt.Errorf("%w: unknown hosting environment %q; it is one of %s",
			ErrRun, rs.HostingEnvironment, strings.Join(capabilityprofile.HostingEnvironments, ", "))
	}
	env, err := cat.Environment(rs.HostingEnvironment)
	if err != nil || env.ManagedCloudPlatform == nil {
		return nil, fmt.Errorf("%w: %s has no managed cloud platform, so a run takes one capability profile; --capability-profile names %d: %s",
			ErrRun, rs.HostingEnvironment, len(names), list)
	}
	dimensions := dimensionSelections(*rs)
	if rs.VersionControlProvider != "" {
		dimensions = append(dimensions, dimensionSelection{capabilityprofile.DimensionVersionControlProvider, []string{rs.VersionControlProvider}})
	}
	for _, d := range dimensions {
		if len(d.values) > 0 {
			return nil, fmt.Errorf("%w: --%s narrows one capability profile's run, and --capability-profile names %d: %s", ErrRun, d.dimension, len(names), list)
		}
	}
	listed := env.ManagedCloudPlatform.CapabilityProfiles
	for _, name := range names {
		if !slices.Contains(listed, name) {
			return nil, fmt.Errorf("%w: %s's managed cloud platform lists no capability profile %s; it lists %s",
				ErrRun, rs.HostingEnvironment, name, strings.Join(listed, ", "))
		}
	}
	rs.CapabilityProfile = ""
	return slices.Clone(names), nil
}

// dimensionSelections are rs's dimension selections by dimension, each
// dimension's flag named after it, in the order the flags are checked.
func dimensionSelections(rs RunSettings) []dimensionSelection {
	return []dimensionSelection{
		{capabilityprofile.DimensionCredentialIssuingPath, rs.CredentialIssuingPaths},
		{capabilityprofile.DimensionWorkerPoolCloud, rs.WorkerPoolClouds},
		{capabilityprofile.DimensionRunDeploysIntoCloud, rs.RunDeploysIntoClouds},
	}
}

type dimensionSelection struct {
	dimension string
	values    []string
}

// cloudSelection hands a run on managed-cloud-platform its selection and
// dimensions, --version-control-provider among them, and refuses what such a run does not read: --features,
// since a cloud run's coverage is collected from the deployment, a
// dimension without --capability-profile, and a value the capability
// profile does not declare for its dimension, or for worker-pool-cloud on
// one that declares no dimensions a worker pool cloud the hosting
// environment attaches no pools on, returning why it refused what it
// refused.
func cloudSelection(o *acceptancerun.Options, rs RunSettings, whole bool) string {
	selections := slices.DeleteFunc(dimensionSelections(rs), func(s dimensionSelection) bool { return len(s.values) == 0 })
	if o.Platform != capabilityprofile.InfrastructureManagedCloudPlatform {
		if len(selections) > 0 {
			return fmt.Sprintf("--%s is a dimension of a run on %s; %s reads none of it",
				selections[0].dimension, capabilityprofile.InfrastructureManagedCloudPlatform, o.Platform)
		}
		return ""
	}
	// On a cloud run --version-control-provider narrows
	// vcs-provider-integration's dimension; on hosted-vcs-providers it names
	// the one provider the run reaches.
	if rs.VersionControlProvider != "" {
		selections = append(selections, dimensionSelection{capabilityprofile.DimensionVersionControlProvider, []string{rs.VersionControlProvider}})
	}
	if len(rs.Features) > 0 {
		return "--features is refused on a cloud hosting environment: a cloud run's coverage is collected from the deployment, " +
			"and each capability profile runs its own feature files"
	}
	for _, s := range selections {
		if whole {
			return "--" + s.dimension + " narrows one capability profile's run; name it with --capability-profile"
		}
		if refused := undeclared(o.Suite, s); refused != "" {
			return refused
		}
		if o.Dimensions == nil {
			o.Dimensions = map[string][]string{}
		}
		o.Dimensions[s.dimension] = slices.Clone(s.values)
	}
	if !whole {
		o.CapabilityProfiles = []string{o.Suite.Name}
	}
	return ""
}

// undeclared is why a value of s is refused for the capability profile d:
// one d's dimensions do not declare, or, on a profile that declares no
// worker-pool-cloud dimension, a worker pool cloud its hosting environment
// attaches no pools on; empty when every value is admitted.
func undeclared(d capabilityprofile.Definition, s dimensionSelection) string {
	declared, ok := d.Dimensions[s.dimension]
	if !ok && s.dimension == capabilityprofile.DimensionWorkerPoolCloud {
		for _, c := range s.values {
			if !slices.Contains(d.WorkerPoolClouds, c) {
				return fmt.Sprintf("--worker-pool-cloud %q is no worker pool cloud of %s; it attaches %s",
					c, d.ID(), strings.Join(d.WorkerPoolClouds, ", "))
			}
		}
		return ""
	}
	if !ok {
		return fmt.Sprintf("--%s narrows a capability profile that declares the dimension %s; %s declares none",
			s.dimension, s.dimension, d.ID())
	}
	for _, v := range s.values {
		if !slices.Contains(declared, v) {
			return fmt.Sprintf("--%s %q is no %s value of %s; it declares %s",
				s.dimension, v, s.dimension, d.ID(), strings.Join(declared, ", "))
		}
	}
	return ""
}

// appendCloudSummary appends a whole cloud run's outcome to file: one
// Markdown line for each capability profile, passed, failed with the
// first line of its error, or skipped with why, and its note, such as an
// audit record still pending; and one for the cleanup.
func appendCloudSummary(file, hostingEnvironment string, r journal.Result) error {
	var b strings.Builder
	for _, ph := range r.Phases {
		outcome := "passed"
		switch {
		case ph.Skipped != "":
			outcome = "skipped: " + ph.Skipped
		case !ph.Passed:
			outcome = "failed: " + strings.SplitN(cmp.Or(ph.Error, "failed"), "\n", 2)[0]
		}
		if ph.Note != "" {
			outcome += " (" + ph.Note + ")"
		}
		fmt.Fprintf(&b, "- %s · %s: %s\n", hostingEnvironment, ph.Name, outcome)
	}
	cleanup := "passed"
	switch {
	case r.CleanupError != "":
		cleanup = "failed: " + strings.SplitN(r.CleanupError, "\n", 2)[0]
	case r.Cleanup == nil:
		cleanup = "nothing to tear down"
	}
	fmt.Fprintf(&b, "- %s · cleanup: %s\n", hostingEnvironment, cleanup)
	return appendLines(file, b.String())
}

// appendLines appends text to file, creating it.
func appendLines(file, text string) error {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600) //nolint:gosec // the summary file the caller names
	if err != nil {
		return fmt.Errorf("%w: the summary: %w", ErrRun, err)
	}
	_, werr := io.WriteString(f, text)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("%w: the summary: %w", ErrRun, werr)
	}
	return nil
}

// appendSummary appends the run's outcome to file as one Markdown line:
// passed with its census, skipped with why, or failed with the phases or
// error that failed it.
func appendSummary(file string, r journal.Result, err error) error {
	name := r.CapabilityProfile
	if r.VersionControlProvider != "" {
		name += " on " + r.VersionControlProvider
	}
	if r.ChatService != "" {
		name += " on " + r.ChatService
	}
	var line string
	switch {
	case r.Skipped != "":
		line = fmt.Sprintf("- **%s skipped**, not passed: %s", name, r.Skipped)
	case err == nil && r.Passed:
		line = fmt.Sprintf("- **%s passed**", name)
		if r.Census != nil {
			line += fmt.Sprintf(": %d gherkin feature scenarios, %d steps", r.GherkinFeatureScenarios, r.Steps)
		}
	default:
		var failed []string
		for _, ph := range r.Phases {
			if !ph.Passed {
				failed = append(failed, ph.Name)
			}
		}
		line = fmt.Sprintf("- **%s failed**", name)
		if len(failed) > 0 {
			line += ": " + strings.Join(failed, ", ")
		} else if r.Error != "" {
			line += ": " + strings.SplitN(r.Error, "\n", 2)[0]
		}
	}
	return appendLines(file, line+"\n")
}

// repositoryRoot is the nearest directory at or above dir whose go.mod
// declares acceptancerun.Module.
func repositoryRoot(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrRun, err)
	}
	for {
		if module(filepath.Join(dir, "go.mod")) == acceptancerun.Module {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("%w: no directory above the working directory holds the go.mod of %s", ErrRun, acceptancerun.Module)
		}
		dir = parent
	}
}

// module is the module path a go.mod declares, or empty.
func module(file string) string {
	f, err := os.Open(file) //nolint:gosec // a go.mod above the working directory
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		if m, ok := strings.CutPrefix(strings.TrimSpace(lines.Text()), "module "); ok {
			return strings.Trim(strings.TrimSpace(m), `"`)
		}
	}
	return ""
}

// unselectedReason is the reason a test selection selects nothing of capability profile s,
// or empty when s runs, always whole: the test selection names whole
// parallel job partitions, not features. go-acceptance-packages always
// runs, since Go's test cache decides its packages, and so does every
// capability profile of a test selection that selects everything. One placed in the
// parallel job partitions runs when the test selection names the one the third
// argument names, or, with that argument empty, any of them; any other
// runs when the test selection lists it.
func unselectedReason(pl *testselection.Selection, s capabilityprofile.Definition, partition string) string {
	if s.Runs == capabilityprofile.RunsGoPackages || pl.Everything != nil {
		return ""
	}
	if testselection.PlacedInParallelJobPartitions(s) {
		if slices.ContainsFunc(pl.Features.ParallelJobPartitions, func(e testselection.Entry) bool { return partition == "" || e.Name == partition }) {
			return ""
		}
		if pl.Features.Reason != "" {
			return pl.Features.Reason
		}
		if partition != "" {
			return "the test selection does not select parallel job partition " + partition
		}
		return "the test selection selects no parallel job partition"
	}
	if slices.ContainsFunc(pl.CapabilityProfiles.Entries, func(e testselection.Entry) bool { return e.Name == s.ID() }) {
		return ""
	}
	if pl.CapabilityProfiles.Reason != "" {
		return pl.CapabilityProfiles.Reason
	}
	return "the test selection does not list capability profile " + s.ID()
}

// runDirectory prepares the run directory: the one --directory names, new
// or empty, or the default, DefaultRunDirectory/<hosting-environment>/<name>
// of d, emptied first as a local-testcontainers run empties cover/accept.
func runDirectory(root, named string, d capabilityprofile.Definition) (string, error) {
	if named == "" {
		dir := filepath.Join(root, filepath.FromSlash(DefaultRunDirectory), d.HostingEnvironment, d.Name)
		if err := os.RemoveAll(dir); err != nil {
			return "", fmt.Errorf("%w: empty %s: %w", ErrRun, dir, err)
		}
		return dir, mkdir(dir)
	}
	dir, err := filepath.Abs(named)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrRun, err)
	}
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) > 0 {
		return "", fmt.Errorf("%w: the run directory %s is not empty; an existing run is never adopted", ErrRun, dir)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%w: %w", ErrRun, err)
	}
	return dir, mkdir(dir)
}

func mkdir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("%w: %w", ErrRun, err)
	}
	return nil
}

func newProgress() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "progress <directory>",
		Short: "Print the acceptance progress traces under a directory every 30 seconds",
		Long: "progress prints the newest record of the first eight progress.jsonl files under\n" +
			"the directory as one line, \"acceptance progress\" and JSON, at once and every 30\n" +
			"seconds until it is interrupted. go test buffers a test's output until the test\n" +
			"ends, and the acceptance harness appends to progress.jsonl as each\n" +
			"gherkin feature scenario and step runs, so progress shows where a running\n" +
			"capability profile is. Each record keeps only bounded scalar fields, never a request body\n" +
			"or an error. It reads the trace files alone and writes nothing.",
		Example: "  # Beside a running capability profile\n" +
			"  infraweave-lab progress test/acceptance/out\n\n" +
			"  # One snapshot\n" +
			"  infraweave-lab progress test/acceptance/out --once",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := load(cmd); err != nil {
				return err
			}
			once, _ := cmd.Flags().GetBool("once")
			return trace.Watch(cmd.Context(), args[0], cmd.OutOrStdout(), trace.Interval, once) //nolint:wrapcheck // the trace names it
		},
	}
	cmd.Flags().Bool("once", false, "Print one snapshot and exit.\n"+
		"Values: true or false.\n"+
		"Default: false: print a snapshot every 30 seconds until interrupted.\n"+
		"When: in a script that wants the progress as it stands; it is no setting, so no\n"+
		"variable or file key sets it.")
	return cmd
}

// cloudRunFlags adds the settings a run on managed-cloud-platform starts
// from to cmd.
func cloudRunFlags(cmd *cobra.Command) {
	cmd.Flags().StringSlice("cloud-inputs", nil, "")
	setting(cmd, "cloud-inputs", "run.cloud-inputs",
		"Private inputs file of each cloud a run on managed-cloud-platform uses: its\n"+
			"identifiers and the variables of its worker cluster, worker pool deployment\n"+
			"and, on the hosting cloud, hosting deployment roots.\n"+
			"Values: <cloud>=<absolute path>, repeated or comma separated, once for each of\n"+
			"the hosting environment's worker pool clouds; each file readable by its owner\n"+
			"alone, as docs/testing/provisioned-test-infrastructure.md describes.\n"+
			"Default: none; any other provisioned test infrastructure refuses it.\n"+
			"When: in the managed-cloud-platform workflow, naming the files it writes from\n"+
			"the WORKERS_<CLOUD>_INPUTS secrets.")
	cmd.Flags().String("worker-artifacts", "", "")
	setting(cmd, "worker-artifacts", "run.worker-artifacts",
		"Published worker-artifacts.json whose images and chart the worker pool\n"+
			"deployments install.\n"+
			"Values: a path to worker-artifacts.json of schema 1, every image pinned by\n"+
			"@sha256 and its chart an oci:// reference.\n"+
			"Default: none; any other provisioned test infrastructure refuses it.\n"+
			"When: with --cloud-inputs, naming the file worker-artifacts.yml published.")
	cmd.Flags().String("server-image", "", "")
	setting(cmd, "server-image", "run.server-image",
		"Server image the hosting deployment runs.\n"+
			"Values: an image reference pinned by @sha256.\n"+
			"Default: none; any other provisioned test infrastructure refuses it.\n"+
			"When: with --cloud-inputs, naming the image the run tests.")
	cmd.Flags().Int("job-timeout-minutes", 0, "")
	setting(cmd, "job-timeout-minutes", "run.job-timeout-minutes",
		"Timeout of the CI job that runs the cloud run, in minutes; preflight refuses one\n"+
			"shorter than the hosting environment's ttlMinutes bound.\n"+
			"Values: a whole number of minutes.\n"+
			"Default: 0, the run is not in a workflow job; preflight refuses 0 where\n"+
			"GITHUB_ACTIONS is true.\n"+
			"When: in the managed-cloud-platform workflow, naming the job's timeout-minutes.")
	cmd.Flags().Bool("coverage", false, "")
	setting(cmd, "coverage", "run.coverage",
		"Deploy the -cover server and worker images --cover-images names and collect\n"+
			"the deployment's coverage after each capability profile: the server instances\n"+
			"are restarted and what they wrote fetched from the deployment's bucket, each\n"+
			"worker controller Pod is archived through kubectl exec, and the capability\n"+
			"profile's coverage is merged into cover-<hosting-environment>-<capability-\n"+
			"profile> in the run directory, the artifact baseline merge records as its entry.\n"+
			"Values: true or false.\n"+
			"Default: false: the run deploys the released images and collects no coverage.\n"+
			"When: in a managed-cloud-platform run from main that records coverage; preflight\n"+
			"refuses it on a hosting environment whose provider cannot collect it.")
	cmd.Flags().StringSlice("cover-images", nil, "")
	setting(cmd, "cover-images", "run.cover-images",
		"images.json files naming the -cover images a --coverage run deploys.\n"+
			"Values: paths, repeated or comma separated: the images.json of the server-image\n"+
			"artifact, holding server-cover, and that of the worker-artifacts artifact,\n"+
			"holding worker-cover, each pinned by its index digest.\n"+
			"Default: none; preflight refuses a --coverage run that lacks either key.\n"+
			"When: with --coverage, naming the files the two publications of this commit\n"+
			"on main uploaded.")
}

// missingCloudRunSettings names every setting a run on
// managed-cloud-platform starts from that s lacks, or returns "" for one
// that lacks none and for any other provisioned test infrastructure.
func missingCloudRunSettings(s RunSettings, platform capabilityprofile.Infrastructure) string {
	if platform != capabilityprofile.InfrastructureManagedCloudPlatform {
		return ""
	}
	var missing []string
	for _, f := range []struct {
		flag string
		set  bool
	}{
		{"--cloud-inputs", len(s.CloudInputs) > 0},
		{"--worker-artifacts", s.WorkerArtifacts != ""},
		{"--server-image", s.ServerImage != ""},
		{"--run-state", s.RunState != ""},
	} {
		if !f.set {
			missing = append(missing, f.flag)
		}
	}
	switch len(missing) {
	case 0:
		return ""
	case 1:
		return missing[0] + " is required for " + string(platform)
	}
	return strings.Join(missing, ", ") + " are required for " + string(platform)
}

// cloudRunSettings names the managed-cloud-platform setting given for
// another provisioned test infrastructure, which reads none of them, or
// returns "".
func cloudRunSettings(s RunSettings, platform capabilityprofile.Infrastructure) string {
	if platform == capabilityprofile.InfrastructureManagedCloudPlatform {
		return ""
	}
	for _, f := range []struct {
		flag string
		set  bool
	}{
		{"--cloud-inputs", len(s.CloudInputs) > 0},
		{"--worker-artifacts", s.WorkerArtifacts != ""},
		{"--server-image", s.ServerImage != ""},
		{"--job-timeout-minutes", s.JobTimeoutMinutes != 0},
		{"--coverage", s.Coverage},
		{"--cover-images", len(s.CoverImages) > 0},
	} {
		if f.set {
			return fmt.Sprintf("%s is for a run on %s; %s reads none of it", f.flag, capabilityprofile.InfrastructureManagedCloudPlatform, platform)
		}
	}
	return ""
}
