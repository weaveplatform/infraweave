package lab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// ErrDeployment is returned for an up, down or verify that cannot start.
var ErrDeployment = errors.New("deployment")

// setting makes the flag name of cmd the setting key, with usage.
func setting(cmd *cobra.Command, name, key, usage string) {
	_ = cmd.Flags().SetAnnotation(name, plan.SettingKey, []string{key})
	cmd.Flags().Lookup(name).Usage = usage
}

// platformValues describes the values of run's and up's --platform: every
// suite platform, and which of them the Registry provides.
const platformValues = "Values: containers provisions nothing, and testcontainers starts what each\n" +
	"scenario needs; dockerservices applies Terraform-owned PostgreSQL, RustFS and TLS\n" +
	"Gitea on the runner's Docker; kubecluster applies those services and a k3s\n" +
	"cluster beside them; vcs, which run alone provisions, starts the provider\n" +
	"--version-control-provider names and runs each feature file on services of its own. aws, azure\n" +
	"and gcp, each hosting the platform with every\n" +
	"cloud's worker pools, are platforms a suite file may name that this build does\n" +
	"not provide yet, and are refused.\n"

// dockerServicesFlags adds the dockerservices, kubecluster and vcs
// platforms' shared settings to cmd.
func dockerServicesFlags(cmd *cobra.Command) {
	cmd.Flags().String("root", "", "")
	setting(cmd, "root", "run.root",
		"Terraform root the dockerservices and kubecluster platforms apply; other\n"+
			"platforms ignore it.\n"+
			"Values: a directory, relative to the repository or absolute.\n"+
			"Default: "+dockerservices.DefaultRoot+".\n"+
			"When: to try a changed copy of the services root. up, verify and down of one\n"+
			"deployment must name the same root.")
	cmd.Flags().String("terraform", "", "")
	setting(cmd, "terraform", "run.terraform",
		"Terraform executable the dockerservices and kubecluster platforms run.\n"+
			"Preflight requires the release test/deps pins, and fails naming both versions\n"+
			"when it differs.\n"+
			"Values: a path, or a name looked up on the PATH.\n"+
			"Default: terraform on the PATH.\n"+
			"When: when the terraform on your PATH is not the pinned release.")
	cmd.Flags().String("docker", "", "")
	setting(cmd, "docker", "run.docker",
		"Docker CLI the dockerservices and kubecluster platforms run. Preflight requires\n"+
			"it to reach a daemon.\n"+
			"Values: a path, or a name looked up on the PATH.\n"+
			"Default: docker on the PATH.\n"+
			"When: when the Docker CLI is not on your PATH.")
}

// deploymentDirectory is the usage of down's and verify's --directory.
const deploymentDirectory = "Directory of the deployment that up provisioned, or of a run on platform vcs.\n" +
	"Values: a directory holding the journal of a dockerservices, kubecluster or vcs\n" +
	"deployment, deployment.json, and its manifest, acceptance.json, whose deployedOn\n" +
	"names the platform to act through; a vcs run's journal names platform vcs, and\n" +
	"down removes its phases, its provider's repositories, hooks, tunnel and\n" +
	"container. Any other journal is refused.\n" +
	"Default: none; it is required.\n" +
	"When: always: name the directory you passed to up or run."

func newUp(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "up",
		Short: "Provision a capability profile's platform and write its deployment manifest",
		Long: "up provisions the platform of the capability profile --hosting-environment and\n" +
			"--capability-profile select, or --platform's, into\n" +
			"a new or empty --directory and runs no scenario. Preflight first checks the\n" +
			"platform's prerequisites and applies nothing when one is missing. up then writes\n" +
			"the journal deployment.json, which names the run's owner, before anything\n" +
			"exists; applies the owned resources; waits for each service; and writes the\n" +
			"deployment manifest acceptance.json, which it also prints. A failed up keeps\n" +
			"its diagnostics in evidence/ and destroys what it applied. A platform that\n" +
			"provisions nothing, containers, is refused, and so is a capability profile of target\n" +
			"deployed, whose server's public URL lives only as long as infraweave-lab run.\n\n" +
			"up provisions; verify reads the deployment, and down destroys it.",
		Example: "  infraweave-lab up --hosting-environment local-machine --capability-profile policy-workflows \\\n" +
			"    --directory /tmp/lab-policies\n" +
			"  infraweave-lab verify --directory /tmp/lab-policies\n" +
			"  infraweave-lab down --directory /tmp/lab-policies",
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
	cmd.Flags().String("platform", "", "")
	setting(cmd, "platform", "run.platform", "Platform to provision, in place of the one the suite's file names.\n"+platformValues+
		"Default: the suite's platform.\n"+
		"When: to provision Terraform-owned services for a suite whose own platform is\n"+
		"containers.")
	dockerServicesFlags(cmd)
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
			"down destroys; it never provisions.",
		Example: "  infraweave-lab down --directory /tmp/lab-policies",
		Args:    cobra.NoArgs,
		RunE:    func(cmd *cobra.Command, _ []string) error { return t.down(cmd) },
	}
	cmd.Flags().String("directory", "", "")
	setting(cmd, "directory", "run.directory", deploymentDirectory)
	dockerServicesFlags(cmd)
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
			"    --directory /tmp/lab-policies\n" +
			"  infraweave-lab verify --directory /tmp/lab-policies",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return t.verify(cmd) },
	}
	cmd.Flags().String("directory", "", "")
	setting(cmd, "directory", "run.directory", deploymentDirectory)
	dockerServicesFlags(cmd)
	return cmd
}

// verifier is a platform that checks a deployment's controls.
type verifier interface {
	Verify(ctx context.Context, r platform.Run) (dockerservices.Verification, error)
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
	r := platform.Run{
		Suite: s, Platform: capabilityprofile.Platform(c.Run.Platform), Owner: journal.NewOwner(),
		Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{}),
	}
	if r.Platform == "" {
		r.Platform = s.Platform
	}
	if !slices.Contains(capabilityprofile.Platforms, r.Platform) {
		return fmt.Errorf("%w: platform %q is not one of %v", ErrDeployment, r.Platform, capabilityprofile.Platforms)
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
func provision(ctx context.Context, p platform.Platform, r platform.Run) (deployment.Manifest, error) {
	if _, err := p.Preflight(ctx, r); err != nil {
		return deployment.Manifest{}, fmt.Errorf("preflight: %w", err)
	}
	j, err := p.Up(ctx, r)
	if j.Owner == "" && err == nil {
		return deployment.Manifest{}, fmt.Errorf("%w: platform %s provisions nothing; its scenarios start their own dependencies", ErrDeployment, r.Platform)
	}
	var d deployment.Manifest
	if err == nil {
		d, err = p.Attach(ctx, j)
	}
	if err == nil {
		err = deployment.Write(filepath.Join(r.Directory, scenario.ManifestFile), &d)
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

// deployed returns the platform and the run of the deployment in the
// directory the settings of cmd name: the journal there must be a local
// platform's. The platform is the one its manifest names as having
// deployed it; without a manifest, as after a failed up, it is
// dockerservices, whose cleanup is kubecluster's too.
func (t tools) deployed(cmd *cobra.Command) (platform.Platform, platform.Run, error) {
	c, err := load(cmd)
	if err != nil {
		return nil, platform.Run{}, err
	}
	if c.Run.Directory == "" {
		return nil, platform.Run{}, fmt.Errorf("%w: --directory is required", ErrDeployment)
	}
	directory, err := filepath.Abs(c.Run.Directory)
	if err != nil {
		return nil, platform.Run{}, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	j, err := journal.Read(directory)
	if err != nil {
		return nil, platform.Run{}, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	if j.Kind != "" {
		return nil, platform.Run{}, fmt.Errorf("%w: the journal in %s is of kind %s, which %s does not read", ErrDeployment, directory, j.Kind, cmd.Name())
	}
	root, err := repositoryRoot(t.dir)
	if err != nil {
		return nil, platform.Run{}, err
	}
	on := capabilityprofile.PlatformDockerServices
	if d, err := deployment.Read(filepath.Join(directory, scenario.ManifestFile)); err == nil && d.DeployedOn != "" {
		on = d.DeployedOn
	}
	if j.Platform == string(capabilityprofile.PlatformVCS) {
		on = capabilityprofile.PlatformVCS
	}
	p, err := t.platforms(c, root).Lookup(on)
	if err != nil {
		return nil, platform.Run{}, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	return p, platform.Run{
		Platform: on, Directory: directory,
		Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{}),
	}, nil
}

func (t tools) verify(cmd *cobra.Command) error {
	p, r, err := t.deployed(cmd)
	if err != nil {
		return err
	}
	v, ok := p.(verifier)
	if !ok {
		return fmt.Errorf("%w: platform %s has no controls to verify", ErrDeployment, r.Platform)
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
	p, r, err := t.deployed(cmd)
	if err != nil {
		return err
	}
	cleanup, err := p.Down(cmd.Context(), r)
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
