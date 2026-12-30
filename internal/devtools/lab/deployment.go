package lab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// ErrDeployment is returned for an up, down or verify that cannot start.
var ErrDeployment = errors.New("deployment")

// setting makes the flag name of cmd the setting key, with usage.
func setting(cmd *cobra.Command, name, key, usage string) {
	_ = cmd.Flags().SetAnnotation(name, testselection.SettingKey, []string{key})
	cmd.Flags().Lookup(name).Usage = usage
}

// infrastructureValues describes the values of run's and up's
// --provisioned-test-infrastructure: every provisioned test infrastructure
// the Registry provides.
const infrastructureValues = "Values: local-testcontainers provisions nothing, and testcontainers starts what\n" +
	"each gherkin feature scenario needs; local-docker-services applies Terraform-owned PostgreSQL,\n" +
	"RustFS and TLS Gitea on the runner's Docker; local-k3s-cluster applies those\n" +
	"services and a k3s cluster beside them; hosted-vcs-providers, which run alone\n" +
	"provisions, starts the provider --version-control-provider names and runs each\n" +
	"feature file on services of its own; hosted-chat-services, which run alone\n" +
	"provisions, applies the Docker services and starts a relay to the service\n" +
	"--chat-service names beside them; managed-cloud-platform hosts the platform\n" +
	"on the cloud of the hosting environment, with a worker cluster and pools on each\n" +
	"of its worker pool clouds, from --cloud-inputs, --worker-artifacts,\n" +
	"--server-image and --run-state, which it requires; bootstrapped-cloud-resources,\n" +
	"which run alone provisions, provisions nothing and runs the capability profile's\n" +
	"go test functions against the bootstrap roots' resources as each of its identities.\n"

// dockerServicesFlags adds the settings the local-docker-services,
// local-k3s-cluster, hosted-vcs-providers and hosted-chat-services
// infrastructures share to cmd.
func dockerServicesFlags(cmd *cobra.Command) {
	cmd.Flags().String("root", "", "")
	setting(cmd, "root", "run.root",
		"Terraform root the local-docker-services and local-k3s-cluster infrastructures\n"+
			"apply; other infrastructures ignore it.\n"+
			"Values: a directory, relative to the repository or absolute.\n"+
			"Default: "+localdockerservices.DefaultRoot+".\n"+
			"When: to try a changed copy of the services root. up, verify and down of one\n"+
			"deployment must name the same root.")
	cmd.Flags().String("terraform", "", "")
	setting(cmd, "terraform", "run.terraform",
		"Terraform executable the local-docker-services and local-k3s-cluster\n"+
			"infrastructures run.\n"+
			"Preflight requires the release test/deps pins, and fails naming both versions\n"+
			"when it differs.\n"+
			"Values: a path, or a name looked up on the PATH.\n"+
			"Default: terraform on the PATH.\n"+
			"When: when the terraform on your PATH is not the pinned release.")
	cmd.Flags().String("docker", "", "")
	setting(cmd, "docker", "run.docker",
		"Docker CLI the local-docker-services and local-k3s-cluster infrastructures\n"+
			"run. Preflight requires\n"+
			"it to reach a daemon.\n"+
			"Values: a path, or a name looked up on the PATH.\n"+
			"Default: docker on the PATH.\n"+
			"When: when the Docker CLI is not on your PATH.")
}

// deploymentDirectory is the usage of down's and verify's --directory.
const deploymentDirectory = "Directory of the deployment that up provisioned, or of a run on hosted-vcs-providers.\n" +
	"Values: a directory holding the journal of a local-docker-services,\n" +
	"local-k3s-cluster or hosted-vcs-providers deployment, deployment.json, and its\n" +
	"manifest, acceptance.json, whose deployedOn names the infrastructure to act\n" +
	"through; a hosted-vcs-providers run's journal names it, and\n" +
	"down removes its phases, its provider's repositories, hooks, tunnel and\n" +
	"container. Any other journal is refused.\n" +
	"Default: none; it is required.\n" +
	"When: always: name the directory you passed to up or run."

func newUp(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "up",
		Short: "Provision a capability profile's infrastructure and write its deployment manifest",
		Long: "up provisions the infrastructure of the capability profile --hosting-environment and\n" +
			"--capability-profile select, or --provisioned-test-infrastructure's, into\n" +
			"a new or empty --directory and runs no gherkin feature scenario. Preflight first\n" +
			"checks the platform's prerequisites and applies nothing when one is missing. up\n" +
			"then writes " +
			"the journal deployment.json, which names the run's owner, before anything\n" +
			"exists; applies the owned resources; waits for each service; and writes the\n" +
			"deployment manifest acceptance.json, which it also prints. A failed up keeps\n" +
			"its diagnostics in evidence/ and destroys what it applied. An infrastructure that\n" +
			"provisions nothing, local-testcontainers, is refused, and so is a capability\n" +
			"profile of target deployed, whose server's public URL lives only as long as infraweave-lab run.\n\n" +
			"up provisions; verify reads the deployment, and down destroys it.",
		Example: "  infraweave-lab up --hosting-environment local-machine --capability-profile policy-workflows \\\n" +
			"    --directory /tmp/infraweave-lab-policies\n" +
			"  infraweave-lab verify --directory /tmp/infraweave-lab-policies\n" +
			"  infraweave-lab down --directory /tmp/infraweave-lab-policies",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return t.up(cmd) },
	}
	selectorFlags(cmd, []string{flagHostingEnvironment, flagCapabilityProfile}, flagHostingEnvironment, flagCapabilityProfile)
	cmd.Flags().String("directory", "", "")
	setting(cmd, "directory", "run.directory", "Directory to provision into: the journal, the platform's records and the\n"+
		"deployment manifest.\n"+
		"Values: a new or empty directory. One with anything in it is refused, so an\n"+
		"earlier deployment is never adopted.\n"+
		"Default: none; it is required.\n"+
		"When: always; pass the same directory to verify and down.")
	cmd.Flags().String("provisioned-test-infrastructure", "", "")
	setting(cmd, "provisioned-test-infrastructure", "run.provisioned-test-infrastructure",
		"Provisioned test infrastructure to stand up, in place of the one the capability\n"+
			"profile's file names.\n"+infrastructureValues+
			"Default: the capability profile's provisioned test infrastructure.\n"+
			"When: to provision Terraform-owned services for a capability profile whose own\n"+
			"infrastructure is local-testcontainers.")
	dockerServicesFlags(cmd)
	cloudRunFlags(cmd)
	runStateFlags(cmd)
	return cmd
}

func newDown(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "down",
		Short: "Remove the deployment in a directory and verify its absence",
		Long: "down destroys what the journal in --directory owns, once the Terraform state and\n" +
			"variables name the journal's owner, then reads back an empty state and no\n" +
			"container, volume or network carrying the owner's io.infraweave.lab.owner label.\n" +
			"Only after that does it delete the private inputs: the keys, the saved plan and\n" +
			"the state backup. It writes cleanup.json and prints it, and fails when anything the run\n" +
			"owned remains, keeping the journal. Running it again verifies absence again.\n\n" +
			"A managed-cloud-platform journal is torn down in the clouds through the\n" +
			"--run-state store it was applied with. With --owner, down rebuilds such a run's\n" +
			"directory from the run-state store alone into a new or empty --directory and\n" +
			"tears it down from there, skipping offboarding, for a run whose directory is\n" +
			"gone.\n\n" +
			"down destroys; it never provisions.",
		Example: "  infraweave-lab down --directory /tmp/infraweave-lab-policies\n" +
			"  infraweave-lab down --owner iw-lab-0123456789abcdef0123456789abcdef \\\n" +
			"    --run-state s3://infraweave-lab-tfstate --directory /tmp/cloud-cleanup",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return t.down(cmd) },
	}
	cmd.Flags().String("directory", "", "")
	setting(cmd, "directory", "run.directory", "Directory of the deployment that up provisioned, or of a run on hosted-vcs-providers,\n"+
		"hosted-chat-services or managed-cloud-platform.\n"+
		"Values: a directory holding the journal of a local-docker-services,\n"+
		"local-k3s-cluster or hosted-vcs-providers deployment, deployment.json, and its\n"+
		"manifest, acceptance.json, whose deployedOn names the infrastructure to act\n"+
		"through; a hosted-vcs-providers run's journal names it, and\n"+
		"down removes its phases, its provider's repositories, hooks, tunnel and\n"+
		"container; a hosted-chat-services run's journal names it too, and down deletes\n"+
		"its messages from the channel, which needs the service's settings;\n"+
		"a managed-cloud-platform run's journal names it as well, and down tears\n"+
		"its clouds down through --run-state. Any other journal is refused. With\n"+
		"--owner, a new or empty directory that down rebuilds the run into.\n"+
		"Default: none; it is required.\n"+
		"When: always: name the directory you passed to up or run, or a fresh one with\n"+
		"--owner.")
	cmd.Flags().String("owner", "", "")
	setting(cmd, "owner", "run.owner",
		"Owner of a managed-cloud-platform run to tear down from the run-state store alone.\n"+
			"Values: the run's owner, as its deployment.json and its owner label name it.\n"+
			"Default: none; down then reads the journal in --directory.\n"+
			"When: when the run's directory is gone, such as after its runner died; it needs\n"+
			"--run-state.")
	dockerServicesFlags(cmd)
	cloudRunFlags(cmd)
	runStateFlags(cmd)
	return cmd
}

func newVerify(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "verify",
		Short: "Check the controls of the deployment in a directory without provisioning",
		Long: "verify reads the journal and manifest in --directory and, provisioning and\n" +
			"destroying nothing, checks the deployment's controls in order: the manifest is\n" +
			"the journal's, every service passes readiness, the Terraform state holds\n" +
			"resources the journal's owner owns, and Docker lists the owner-labelled\n" +
			"containers, volumes and networks. A deployment with a cluster adds the cluster\n" +
			"control: its containers running, labelled and publishing their ports, and its\n" +
			"kubeconfig reaching a ready API with one Ready node and the owner's namespace.\n" +
			"It writes verify.json, prints it, and fails naming the first control that fails.\n\n" +
			"verify only reads; it never provisions or destroys. controls kubernetes proves\n" +
			"the cluster's two-owner controls.",
		Example: "  infraweave-lab up --hosting-environment local-machine --capability-profile policy-workflows \\\n" +
			"    --directory /tmp/infraweave-lab-policies\n" +
			"  infraweave-lab verify --directory /tmp/infraweave-lab-policies",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return t.verify(cmd) },
	}
	cmd.Flags().String("directory", "", "")
	setting(cmd, "directory", "run.directory", deploymentDirectory)
	dockerServicesFlags(cmd)
	cloudRunFlags(cmd)
	runStateFlags(cmd)
	return cmd
}

// verifier is a platform that checks a deployment's controls.
type verifier interface {
	Verify(ctx context.Context, r testinfrastructure.Run) (localdockerservices.Verification, error)
}

func (t tools) up(cmd *cobra.Command) error {
	cat, c, err := catalog(cmd)
	if err != nil {
		return err
	}
	if c.Run.Directory == "" {
		return fmt.Errorf("%w: --directory is required", ErrDeployment)
	}
	s, err := selected(cat, c.Run)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	r := testinfrastructure.Run{
		Suite: s, Platform: capabilityprofile.Infrastructure(c.Run.ProvisionedTestInfrastructure), Owner: journal.NewOwner(),
		Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{}),
	}
	if r.Platform == "" {
		r.Platform = s.ProvisionedTestInfrastructure
	}
	if !slices.Contains(capabilityprofile.Infrastructures, r.Platform) {
		return fmt.Errorf("%w: provisioned test infrastructure %q is not one of %v", ErrDeployment, r.Platform, capabilityprofile.Infrastructures)
	}
	if refused := cloudRunSettings(c.Run, r.Platform); refused != "" {
		return fmt.Errorf("%w: %s", ErrDeployment, refused)
	}
	if missing := missingCloudRunSettings(c.Run, r.Platform); missing != "" {
		return fmt.Errorf("%w: %s", ErrDeployment, missing)
	}
	if err := checkRunState(r.Platform, c.Run); err != nil {
		return fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	if s.Target == capabilityprofile.TargetDeployed {
		// The server's public URL is a front that lives only as long as
		// the process that started it.
		return fmt.Errorf("%w: capability profile %s runs a deployed server, whose front lives only as long as the run; use infraweave-lab run",
			ErrDeployment, s.ID())
	}
	root, err := repositoryRoot(t.dir)
	if err != nil {
		return err
	}
	p, err := t.platforms(c, root).Lookup(r.Platform)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	if r.Directory, err = runDirectory(root, c.Run.Directory, s); err != nil {
		return err
	}
	d, err := provision(cmd.Context(), p, r)
	if err != nil {
		return fmt.Errorf("%s on %s: %w", s.ID(), r.Platform, err)
	}
	return printJSON(cmd, d)
}

// provision runs Preflight, Up and Attach and writes the manifest. After a
// failure once Up has provisioned anything it retains the diagnostics and
// removes the deployment.
func provision(ctx context.Context, p testinfrastructure.Provisioner, r testinfrastructure.Run) (deployment.Manifest, error) {
	if _, err := p.Preflight(ctx, r); err != nil {
		return deployment.Manifest{}, fmt.Errorf("preflight: %w", err)
	}
	j, err := p.Up(ctx, r)
	if j.Owner == "" && err == nil {
		return deployment.Manifest{}, fmt.Errorf("%w: infrastructure %s provisions nothing; its gherkin feature scenarios start their own dependencies", ErrDeployment, r.Platform)
	}
	var d deployment.Manifest
	if err == nil {
		d, err = p.Attach(ctx, r, j)
	}
	if err == nil {
		err = deployment.Write(filepath.Join(r.Directory, acceptancerun.ManifestFile), &d)
	}
	if err != nil && j.Owner == r.Owner {
		cleanup := context.WithoutCancel(ctx)
		err = errors.Join(err, p.Diagnostics(cleanup, r))
		_, downErr := p.Down(cleanup, r)
		err = errors.Join(err, downErr)
	}
	if err != nil {
		return deployment.Manifest{}, fmt.Errorf("up: %w", err)
	}
	return d, nil
}

// remover removes a deployment and reads its absence back.
type remover interface {
	Down(ctx context.Context, r testinfrastructure.Run) (journal.Cleanup, error)
}

// deployed returns the platform and the run of the deployment in the
// directory c names. A local platform's journal acts through the
// infrastructure its manifest names as having deployed it; without a
// manifest, as after a failed up, it is local-docker-services, whose
// cleanup is local-k3s-cluster's too. A managed-cloud-platform journal is
// down's alone, torn down through the run-state store c names.
func (t tools) deployed(cmd *cobra.Command, c *Config) (remover, testinfrastructure.Run, error) {
	if c.Run.Directory == "" {
		return nil, testinfrastructure.Run{}, fmt.Errorf("%w: --directory is required", ErrDeployment)
	}
	if err := checkRunState("", c.Run); err != nil {
		return nil, testinfrastructure.Run{}, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	directory, err := filepath.Abs(c.Run.Directory)
	if err != nil {
		return nil, testinfrastructure.Run{}, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	j, err := journal.Read(directory)
	if err != nil {
		return nil, testinfrastructure.Run{}, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	root, err := repositoryRoot(t.dir)
	if err != nil {
		return nil, testinfrastructure.Run{}, err
	}
	run := testinfrastructure.Run{Directory: directory, Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{})}
	switch {
	case j.Kind == "":
	case j.Kind == journal.KindManagedCloudPlatform && cmd.Name() == "down":
		run.Platform = capabilityprofile.InfrastructureManagedCloudPlatform
		p, err := t.cloudPlatform(cmd.Context(), c, root)
		return p, run, err
	default:
		return nil, testinfrastructure.Run{}, fmt.Errorf("%w: the journal in %s is of kind %s, which %s does not read", ErrDeployment, directory, j.Kind, cmd.Name())
	}
	on := capabilityprofile.InfrastructureLocalDockerServices
	if d, err := deployment.Read(filepath.Join(directory, acceptancerun.ManifestFile)); err == nil && d.DeployedOn != "" {
		on = d.DeployedOn
	}
	// A run that failed before its manifest existed is still these two's to
	// remove, which own more than Docker services.
	for _, hosted := range []capabilityprofile.Infrastructure{capabilityprofile.InfrastructureHostedVCSProviders, capabilityprofile.InfrastructureHostedChatServices} {
		if j.ProvisionedTestInfrastructure == string(hosted) {
			on = hosted
		}
	}
	if refused := cloudRunSettings(c.Run, on); refused != "" {
		return nil, testinfrastructure.Run{}, fmt.Errorf("%w: %s", ErrDeployment, refused)
	}
	p, err := t.platforms(c, root).Lookup(on)
	if err != nil {
		return nil, testinfrastructure.Run{}, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	run.Platform = on
	return p, run, nil
}

func (t tools) verify(cmd *cobra.Command) error {
	v, r, err := t.managedDeployment(cmd)
	if v == nil && err == nil {
		var c *Config
		if c, err = load(cmd); err == nil {
			var p remover
			if p, r, err = t.deployed(cmd, c); err == nil {
				var ok bool
				if v, ok = p.(verifier); !ok {
					err = fmt.Errorf("%w: infrastructure %s has no controls to verify", ErrDeployment, r.Platform)
				}
			}
		}
	}
	if err != nil {
		return err
	}
	result, err := v.Verify(cmd.Context(), r)
	if perr := printJSON(cmd, result); err == nil {
		err = perr
	}
	if err != nil {
		return fmt.Errorf("verify: %w", err)
	}
	return nil
}

func (t tools) down(cmd *cobra.Command) error {
	c, err := load(cmd)
	if err != nil {
		return err
	}
	var cleanup journal.Cleanup
	if c.Run.Owner != "" {
		cleanup, err = t.downByOwner(cmd, c)
	} else {
		p, r, derr := t.deployed(cmd, c)
		if derr != nil {
			return derr
		}
		cleanup, err = p.Down(cmd.Context(), r)
	}
	if perr := printJSON(cmd, cleanup); err == nil {
		err = perr
	}
	if err != nil {
		return fmt.Errorf("down: %w", err)
	}
	return nil
}

func printJSON(cmd *cobra.Command, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("print: %w", err)
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(raw))
	return nil
}

// managedDeployment returns the managed cloud platform and the run of the
// deployment in the directory cmd names when its journal is a managed
// cloud platform's, and a nil platform otherwise, so deployed reports
// every other deployment. The platform is not registered for up: it is built
// here with the cloud providers verify reads clusters through.
func (t tools) managedDeployment(cmd *cobra.Command) (verifier, testinfrastructure.Run, error) {
	c, err := load(cmd)
	if err != nil || c.Run.Directory == "" {
		return nil, testinfrastructure.Run{}, nil
	}
	directory, err := filepath.Abs(c.Run.Directory)
	if err != nil {
		return nil, testinfrastructure.Run{}, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	j, err := journal.Read(directory)
	if err != nil || j.Kind != journal.KindManagedCloudPlatform {
		return nil, testinfrastructure.Run{}, nil
	}
	providers := &provider.Registry{}
	if t.cloudProviders != nil {
		providers = t.cloudProviders()
	}
	return &managedcloudplatform.Platform{Commands: t.commands, Providers: providers}, testinfrastructure.Run{
		Platform: capabilityprofile.InfrastructureManagedCloudPlatform, Directory: directory, Owner: j.Owner,
		Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{}),
	}, nil
}
