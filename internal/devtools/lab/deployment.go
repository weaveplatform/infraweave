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
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// ErrDeployment is returned for an up, down or verify that cannot start.
var ErrDeployment = errors.New("deployment")

// setting makes the flag name of cmd the setting key, with usage.
func setting(cmd *cobra.Command, name, key, usage string) {
	_ = cmd.Flags().SetAnnotation(name, plan.SettingKey, []string{key})
	cmd.Flags().Lookup(name).Usage = usage
}

// dockerServicesFlags adds the dockerservices and kubecluster platforms'
// settings to cmd.
func dockerServicesFlags(cmd *cobra.Command) {
	cmd.Flags().String("root", "", "")
	setting(cmd, "root", "run.root",
		"Terraform root the dockerservices and kubecluster platforms apply, relative to the repository (default: "+dockerservices.DefaultRoot+")")
	cmd.Flags().String("terraform", "", "")
	setting(cmd, "terraform", "run.terraform", "Terraform executable (default: terraform on the PATH)")
	cmd.Flags().String("docker", "", "")
	setting(cmd, "docker", "run.docker", "Docker CLI executable (default: docker on the PATH)")
}

func newUp(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "up <suite>",
		Short: "Provision a suite's platform and write its deployment manifest",
		Long: "up provisions the platform of a suite of test/lab/suites, or --platform, into a new\n" +
			"or empty --directory: its journal, the owned resources and the deployment manifest\n" +
			"acceptance.json the scenarios read. A failed up destroys what it applied. down\n" +
			"removes the deployment.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return t.up(cmd, args[0]) },
	}
	cmd.Flags().String("directory", "", "")
	setting(cmd, "directory", "run.directory", "new or empty directory for the deployment (required)")
	cmd.Flags().String("platform", "", "")
	setting(cmd, "platform", "run.platform", "platform to provision (default: the suite's)")
	dockerServicesFlags(cmd)
	return cmd
}

func newDown(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "down",
		Short: "Remove the deployment in a directory and verify its absence",
		Long: "down destroys what the journal in --directory owns, then verifies an empty state and\n" +
			"no resource carrying its owner label, and writes cleanup.json. Running it again\n" +
			"verifies absence again.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return t.down(cmd) },
	}
	cmd.Flags().String("directory", "", "")
	setting(cmd, "directory", "run.directory", "directory of the deployment (required)")
	dockerServicesFlags(cmd)
	return cmd
}

func newVerify(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "verify",
		Short: "Check the controls of the deployment in a directory without provisioning",
		Long: "verify reads the journal and manifest in --directory and, provisioning and\n" +
			"destroying nothing, checks that the manifest is the journal's, that every service\n" +
			"passes readiness, that the Terraform state is the journal's owner's, and that its\n" +
			"owner-labelled Docker resources are present. A deployment with a cluster adds the\n" +
			"cluster control: its containers running, labelled and publishing their ports, and\n" +
			"its kubeconfig reaching a ready API with one Ready node and the owner's namespace.\n" +
			"It writes verify.json and fails naming the first control that fails.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return t.verify(cmd) },
	}
	cmd.Flags().String("directory", "", "")
	setting(cmd, "directory", "run.directory", "directory of the deployment (required)")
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
	r := platform.Run{
		Suite: s, Platform: suite.Platform(c.Run.Platform), Owner: journal.NewOwner(),
		Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{}),
	}
	if r.Platform == "" {
		r.Platform = s.Platform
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
func provision(ctx context.Context, p platform.Platform, r platform.Run) (deps.Deployment, error) {
	if _, err := p.Preflight(ctx, r); err != nil {
		return deps.Deployment{}, fmt.Errorf("preflight: %w", err)
	}
	j, err := p.Up(ctx, r)
	if j.Owner == "" && err == nil {
		return deps.Deployment{}, fmt.Errorf("%w: platform %s provisions nothing; its scenarios start their own dependencies", ErrDeployment, r.Platform)
	}
	var d deps.Deployment
	if err == nil {
		d, err = p.Attach(ctx, j)
	}
	if err == nil {
		err = deps.WriteDeployment(filepath.Join(r.Directory, scenario.ManifestFile), &d)
	}
	if err != nil && j.Owner == r.Owner {
		cleanup := context.WithoutCancel(ctx)
		err = errors.Join(err, p.Diagnostics(cleanup, r))
		_, downErr := p.Down(cleanup, r)
		err = errors.Join(err, downErr)
	}
	if err != nil {
		return deps.Deployment{}, fmt.Errorf("up: %w", err)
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
	on := suite.PlatformDockerServices
	if d, err := deps.ReadDeployment(filepath.Join(directory, scenario.ManifestFile)); err == nil && d.DeployedOn != "" {
		on = d.DeployedOn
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
