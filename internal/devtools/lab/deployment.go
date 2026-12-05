package lab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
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
	"cluster beside them. vcs provisions the selected provider through run vcs\n" +
	"--provider. aws, azure, google and multicloud run the managed worker suites.\n"

// dockerServicesFlags adds the dockerservices and kubecluster platforms'
// settings to cmd.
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
const deploymentDirectory = "Directory of the deployment that up provisioned.\n" +
	"Values: a directory holding the journal of a dockerservices or kubecluster\n" +
	"deployment, deployment.json, and its manifest, acceptance.json, whose deployedOn\n" +
	"names the platform to act through; any other journal is refused.\n" +
	"Default: none; it is required.\n" +
	"When: always: name the directory you passed to up."

func newUp(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "up <suite>",
		Short: "Provision a suite's platform and write its deployment manifest",
		Long: "up provisions the platform of a suite of test/lab/suites, or --platform's, into\n" +
			"a new or empty --directory and runs no scenario. Preflight first checks the\n" +
			"platform's prerequisites and applies nothing when one is missing. up then writes\n" +
			"the journal deployment.json, which names the run's owner, before anything\n" +
			"exists; applies the owned resources; waits for each service; and writes the\n" +
			"deployment manifest acceptance.json, which it also prints. A failed up keeps\n" +
			"its diagnostics in evidence/ and destroys what it applied. A platform that\n" +
			"provisions nothing, containers, is refused.\n\n" +
			"up provisions; verify reads the deployment, and down destroys it.",
		Example: "  infraweave-lab up policies --directory /tmp/lab-policies\n" +
			"  infraweave-lab verify --directory /tmp/lab-policies\n" +
			"  infraweave-lab down --directory /tmp/lab-policies",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return t.up(cmd, args[0]) },
	}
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
	var unlock string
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
		RunE:    func(cmd *cobra.Command, _ []string) error { return t.down(cmd, unlock) },
	}
	cmd.Flags().String("directory", "", "")
	cmd.Flags().StringVar(&unlock, "unlock", "", "Release one Terraform state lock before cleanup.\n"+
		"Values: cloud/root=Terraform-lock-ID, as reported by down.\n"+
		"Default: none.\nWhen: recovering a cloud run whose original Terraform process has stopped.")
	setting(cmd, "directory", "run.directory", "Directory of the run to clean up.\n"+
		"Values: a directory with deployment.json, or a new or empty directory with --owner.\n"+
		"Default: none.\nWhen: always.")
	dockerServicesFlags(cmd)
	cloudStateFlags(cmd)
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
		Example: "  infraweave-lab up policies --directory /tmp/lab-policies\n" +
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

func (t tools) up(cmd *cobra.Command, name string) error {
	c, err := load(cmd)
	if err != nil {
		return err
	}
	if c.Run.Directory == "" {
		return fmt.Errorf("%w: --directory is required", ErrDeployment)
	}
	cat, err := suite.Load()
	if err != nil {
		return fmt.Errorf("suite files: %w", err)
	}
	s, err := cat.Suite(name)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	if s.Target == suite.TargetDeployed && s.Platform == suite.PlatformDockerServices {
		return fmt.Errorf("%w: use infraweave-lab run %s to keep its TLS ingress running through cleanup", ErrDeployment, s.Name)
	}
	r := platform.Run{
		Suite: s, Platform: suite.Platform(c.Run.Platform), Owner: journal.NewOwner(),
		Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{}),
	}
	if r.Platform == "" {
		r.Platform = s.Platform
	}
	if managedCloud(s.Platform) {
		return fmt.Errorf("%w: use infraweave-lab run %s to keep Dex running through cloud cleanup", ErrDeployment, s.Name)
	}
	if !slices.Contains(suite.Platforms, r.Platform) {
		return fmt.Errorf("%w: platform %q is not one of %v", ErrDeployment, r.Platform, suite.Platforms)
	}
	root, err := repositoryRoot(t.dir)
	if err != nil {
		return err
	}
	p, err := t.platforms(c, root).Lookup(r.Platform)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	if r.Directory, err = runDirectory(root, c.Run.Directory, s.Name); err != nil {
		return err
	}
	d, err := provision(cmd.Context(), p, r)
	if err != nil {
		return fmt.Errorf("%s on %s: %w", s.Name, r.Platform, err)
	}
	return printJSON(cmd, d)
}

// provision runs Preflight, Up and Attach and writes the manifest. After a
// failure once Up has provisioned anything it retains the diagnostics and
// removes the deployment.
func provision(ctx context.Context, p platform.Platform, r platform.Run) (deployment.Deployment, error) {
	if _, err := p.Preflight(ctx, r); err != nil {
		return deployment.Deployment{}, fmt.Errorf("preflight: %w", err)
	}
	j, err := p.Up(ctx, r)
	if j.Owner == "" && err == nil {
		return deployment.Deployment{}, fmt.Errorf("%w: platform %s provisions nothing; its scenarios start their own dependencies", ErrDeployment, r.Platform)
	}
	var d deployment.Deployment
	if err == nil {
		d, err = p.Attach(ctx, j)
	}
	if err == nil {
		err = deployment.WriteDeployment(filepath.Join(r.Directory, scenario.ManifestFile), &d)
	}
	if err != nil && j.Owner == r.Owner {
		cleanup := context.WithoutCancel(ctx)
		err = errors.Join(err, p.Diagnostics(cleanup, r))
		_, downErr := p.Down(cleanup, r)
		err = errors.Join(err, downErr)
	}
	if err != nil {
		return deployment.Deployment{}, fmt.Errorf("up: %w", err)
	}
	return d, nil
}

// deployed returns the platform and the run of the deployment in the
// directory the settings of cmd name. VCS runs record their provider and
// cloud recovery uses the run's receipt. Local platforms use the manifest
// and fall back to the Docker services cleanup.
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
	root, err := repositoryRoot(t.dir)
	if err != nil {
		return nil, platform.Run{}, err
	}
	var worker *cloudplatform.Platform
	if cmd.Name() == "down" && c.Run.Owner != "" {
		worker, err = t.workerPlatform(c, root)
		if err != nil {
			return nil, platform.Run{}, err
		}
		if err := worker.RecoverReceipt(cmd.Context(), c.Run.Owner, directory); err != nil {
			return nil, platform.Run{}, fmt.Errorf("%w: %w", ErrDeployment, err)
		}
	}
	j, err := journal.Read(directory)
	if err != nil {
		return nil, platform.Run{}, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	progress := evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{})
	if j.Kind == journal.KindManagedCloudWorkers && cmd.Name() == "down" {
		return t.workerRecovery(c, root, directory, j, progress, worker)
	}
	if j.Kind != "" {
		return nil, platform.Run{}, fmt.Errorf("%w: the journal in %s is of kind %s, which %s does not read", ErrDeployment, directory, j.Kind, cmd.Name())
	}
	if j.Platform == string(suite.PlatformVCS) {
		p, err := vcsplatform.New(vcsplatform.Settings{
			Repository: root, Terraform: j.Terraform, Docker: c.Run.Docker, Go: t.goTool,
			Local: dockerservices.New(c.Run.services(), root), Provider: j.Provider, Runner: t.commands, Env: t.environ(),
		})
		if err != nil {
			return nil, platform.Run{}, fmt.Errorf("%w: %w", ErrDeployment, err)
		}
		return p, platform.Run{
			Suite: suite.Suite{Name: j.Suite}, Owner: j.Owner, Platform: suite.PlatformVCS,
			Directory: directory, Progress: progress,
		}, nil
	}
	on := suite.PlatformDockerServices
	if d, err := deployment.ReadDeployment(filepath.Join(directory, scenario.ManifestFile)); err == nil && d.DeployedOn != "" {
		on = d.DeployedOn
	}
	p, err := t.platforms(c, root).Lookup(on)
	if err != nil {
		return nil, platform.Run{}, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	return p, platform.Run{
		Platform: on, Directory: directory,
		Progress: progress,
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

func (t tools) down(cmd *cobra.Command, unlock string) error {
	lock, err := runstate.ParseLockRef(unlock)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	if handled, err := t.downFixture(cmd, lock); handled || err != nil {
		return err
	}
	p, r, err := t.deployed(cmd)
	if err != nil {
		return err
	}
	var cleanup journal.Cleanup
	if worker, ok := p.(*cloudplatform.Platform); ok {
		cleanup, err = worker.DownWithLock(cmd.Context(), r, lock)
	} else if unlock != "" {
		return fmt.Errorf("%w: --unlock requires a cloud run receipt", ErrDeployment)
	} else {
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
