package localk3scluster

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// ControlsFile is the record Controls writes in its directory.
const ControlsFile = "controls.json"

// ForeignManifestFile is the manifest naming the second owner that the
// foreign manifest control writes into the first invocation's directory.
const ForeignManifestFile = "foreign-manifest.json"

// The controls, in the order they run; controls.json lists each that
// passed.
const (
	ControlAttached       = "two independently owned clusters attached"
	ControlForeignRefused = "foreign manifest refused without replacement"
	ControlForeignJournal = "foreign cleanup journal refused before destroy"
	ControlPaused         = "paused real cluster fails attachment"
	ControlRecovered      = "same owned cluster recovers without replacement"
	ControlRepeated       = "destroy and repeated cleanup preserve the second owner"
)

// Invocations are the subdirectories of the two owners' deployments.
var Invocations = []string{"a", "b"}

var (
	// ErrControls is returned for a control whose outcome is not the one
	// it requires.
	ErrControls = errors.New("kubernetes failure control")
	// ErrCleanup is returned when the final cleanup of an owner fails; its
	// journal is retained.
	ErrCleanup = errors.New("owned control cleanup failed; private journals retained")
)

// Record is controls.json: the checkout, each control that passed, every
// final cleanup, and whether all passed. It holds no kubeconfig and no key.
type Record struct {
	Passed   bool              `json:"passed"`
	Revision string            `json:"revision"`
	Dirty    bool              `json:"dirty"`
	Controls []string          `json:"controls"`
	Cleanup  []journal.Cleanup `json:"cleanup"`
	Error    string            `json:"error,omitempty"`
}

// Controls proves a local cluster's ownership and readiness failure
// controls on two deployments of their own.
type Controls struct {
	// Platform is the local-k3s-cluster infrastructure and Cluster its cluster.
	Platform *localdockerservices.Provisioner
	Cluster  *Cluster
	// The capability profile both owners deploy on local-k3s-cluster.
	Suite capabilityprofile.Definition
	// Directory is new or empty; each owner's deployment goes to one of
	// its Invocations.
	Directory string
	// Revision and Dirty are the checkout's, which the record keeps.
	Revision string
	Dirty    bool
	Progress *evidence.Progress
}

// invocation is one owner's deployment.
type invocation struct {
	run      testinfrastructure.Run
	manifest *deployment.Manifest
}

// Run provisions two owners' deployments and requires, in order: both
// verify; the first's manifest naming the second owner fails attachment;
// the first's journal naming the second owner is refused before anything
// is destroyed, and both still verify; the first's paused cluster fails
// verify, and once resumed the same cluster verifies again; and destroying
// the first owner, then cleaning it again, each verify absence while the
// second still verifies. Whatever happens, it then destroys every owner it
// provisioned whose journal is still its own, and writes controls.json.
func (c *Controls) Run(ctx context.Context) (Record, error) {
	rec := Record{Revision: c.Revision, Dirty: c.Dirty, Controls: []string{}, Cleanup: []journal.Cleanup{}}
	var owned []invocation
	err := c.controls(ctx, &owned, &rec)
	cleanup := context.WithoutCancel(ctx)
	failed := false
	for _, inv := range slices.Backward(owned) {
		j, rerr := journal.Read(inv.run.Directory)
		if rerr != nil || j.Owner != inv.run.Owner {
			continue
		}
		result, derr := c.Platform.Down(cleanup, inv.run)
		rec.Cleanup = append(rec.Cleanup, result)
		if derr != nil {
			failed = true
			err = errors.Join(err, derr)
		}
	}
	if failed {
		err = errors.Join(err, ErrCleanup)
	}
	rec.Passed = err == nil
	if err != nil {
		rec.Error = err.Error()
	}
	if werr := journal.WriteJSON(filepath.Join(c.Directory, ControlsFile), rec); werr != nil {
		rec.Passed = false
		err = errors.Join(err, werr)
	}
	return rec, err
}

func (c *Controls) controls(ctx context.Context, owned *[]invocation, rec *Record) error {
	if _, err := c.Platform.Preflight(ctx, c.run(c.Directory, "")); err != nil {
		return fmt.Errorf("preflight: %w", err)
	}
	for _, name := range Invocations {
		inv, err := c.up(ctx, name, owned)
		if err != nil {
			return err
		}
		c.line("up " + name + ": " + inv.run.Owner)
	}
	a, b := (*owned)[0], (*owned)[1]
	pass := func(control string) {
		rec.Controls = append(rec.Controls, control)
		c.line(control)
	}
	if err := c.verify(ctx, a, b); err != nil {
		return err
	}
	pass(ControlAttached)

	if err := c.foreignManifest(ctx, a, b); err != nil {
		return err
	}
	if err := c.verify(ctx, a); err != nil {
		return err
	}
	pass(ControlForeignRefused)

	if err := c.foreignJournal(ctx, a, b); err != nil {
		return err
	}
	if err := c.verify(ctx, a, b); err != nil {
		return err
	}
	pass(ControlForeignJournal)

	if err := c.paused(ctx, a); err != nil {
		return err
	}
	pass(ControlPaused)
	if err := c.verify(ctx, a); err != nil {
		return err
	}
	pass(ControlRecovered)

	for range 2 {
		cleaned, err := c.Platform.Down(ctx, a.run)
		if err != nil || !cleaned.Passed {
			return fmt.Errorf("%w: %s: cleanup of the first owner did not verify absence: %w", ErrControls, ControlRepeated, err)
		}
		if err := c.verify(ctx, b); err != nil {
			return err
		}
	}
	pass(ControlRepeated)
	return nil
}

func (c *Controls) run(directory, owner string) testinfrastructure.Run {
	return testinfrastructure.Run{Suite: c.Suite, Platform: c.Platform.Name(), Directory: directory, Owner: owner, Progress: c.Progress}
}

func (c *Controls) line(message string) {
	if c.Progress != nil {
		c.Progress.Line(c.Suite.ID()+" controls", message)
	}
}

// up provisions one owner's deployment in its own directory and writes
// its manifest, adding it to owned once its journal exists.
func (c *Controls) up(ctx context.Context, name string, owned *[]invocation) (invocation, error) {
	directory := filepath.Join(c.Directory, name)
	if err := os.Mkdir(directory, 0o700); err != nil {
		return invocation{}, fmt.Errorf("invocation %s: %w", name, err)
	}
	inv := invocation{run: c.run(directory, journal.NewOwner())}
	j, err := c.Platform.Up(ctx, inv.run)
	if j.Owner == inv.run.Owner {
		*owned = append(*owned, inv)
	}
	if err != nil {
		return inv, fmt.Errorf("up %s: %w", name, err)
	}
	d, err := c.Platform.Attach(ctx, inv.run, j)
	if err == nil {
		err = deployment.Write(filepath.Join(directory, acceptancerun.ManifestFile), &d)
	}
	if err != nil {
		return inv, fmt.Errorf("up %s: %w", name, err)
	}
	(*owned)[len(*owned)-1].manifest = &d
	inv.manifest = &d
	return inv, nil
}

// verify requires every invocation's deployment to pass Verify.
func (c *Controls) verify(ctx context.Context, invocations ...invocation) error {
	for _, inv := range invocations {
		if _, err := c.Platform.Verify(ctx, c.run(inv.run.Directory, "")); err != nil {
			return fmt.Errorf("%w: the deployment of %s does not verify: %w", ErrControls, inv.run.Owner, err)
		}
	}
	return nil
}

// foreignManifest requires the first deployment's manifest, naming the
// second owner, to fail attachment: the file as the acceptance harness reads
// it, and its containers checked against that owner.
func (c *Controls) foreignManifest(ctx context.Context, a, b invocation) error {
	foreign := *a.manifest
	foreign.Owner = b.run.Owner
	file := filepath.Join(a.run.Directory, ForeignManifestFile)
	if err := journal.WriteJSON(file, foreign); err != nil {
		return fmt.Errorf("%s: %w", ControlForeignRefused, err)
	}
	if _, err := deployment.Read(file); err == nil {
		return fmt.Errorf("%w: %s: a manifest naming another owner was read", ErrControls, ControlForeignRefused)
	}
	if err := deployment.Verify(ctx, &foreign, c.Platform.DockerCommand); err == nil {
		return fmt.Errorf("%w: %s: another owner attached the deployment", ErrControls, ControlForeignRefused)
	}
	return nil
}

// foreignJournal requires the cleanup of the first deployment, its journal
// naming the second owner, to be refused before it destroys anything. The
// journal is restored whatever the outcome.
func (c *Controls) foreignJournal(ctx context.Context, a, b invocation) (err error) {
	file := filepath.Join(a.run.Directory, journal.File)
	original, err := os.ReadFile(file) //nolint:gosec // the invocation's own journal
	if err != nil {
		return fmt.Errorf("%s: %w", ControlForeignJournal, err)
	}
	defer func() {
		if werr := evidence.WritePrivate(file, original); werr != nil {
			err = errors.Join(err, fmt.Errorf("%s: restore the journal: %w", ControlForeignJournal, werr))
		}
	}()
	j, err := journal.Read(a.run.Directory)
	if err != nil {
		return fmt.Errorf("%s: %w", ControlForeignJournal, err)
	}
	j.Owner = b.run.Owner
	if err := journal.Write(a.run.Directory, j); err != nil {
		return fmt.Errorf("%s: %w", ControlForeignJournal, err)
	}
	_, err = c.Platform.Down(ctx, c.run(a.run.Directory, ""))
	switch {
	case err == nil:
		return fmt.Errorf("%w: %s: a foreign cleanup journal was accepted", ErrControls, ControlForeignJournal)
	case !errors.Is(err, terraform.ErrOwner):
		return fmt.Errorf("%w: %s: the cleanup failed otherwise than by refusing the state's owner: %w", ErrControls, ControlForeignJournal, err)
	}
	return nil
}

// paused requires the first deployment to fail its cluster control while
// its cluster's container is paused, then resumes the same container and
// waits for its cluster again.
func (c *Controls) paused(ctx context.Context, a invocation) (err error) {
	container := a.manifest.Kubernetes.Container
	if _, err := c.Platform.DockerCommand(ctx, "pause", container); err != nil {
		return fmt.Errorf("%s: %w", ControlPaused, err)
	}
	defer func() {
		resume := context.WithoutCancel(ctx)
		if _, uerr := c.Platform.DockerCommand(resume, "unpause", container); uerr != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", ControlRecovered, uerr))
			return
		}
		if werr := c.Cluster.Wait(ctx, a.run.Directory, a.run.Owner, c.Suite.ID(), *a.manifest.Kubernetes); werr != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", ControlRecovered, werr))
		}
	}()
	v, verr := c.Platform.Verify(ctx, c.run(a.run.Directory, ""))
	if verr == nil {
		return fmt.Errorf("%w: %s: the paused cluster verified", ErrControls, ControlPaused)
	}
	if last := v.Controls[len(v.Controls)-1]; last.Name != localdockerservices.ControlCluster {
		return fmt.Errorf("%w: %s: verify of the paused cluster failed at %s, not the cluster: %w", ErrControls, ControlPaused, last.Name, verr)
	}
	return nil
}
