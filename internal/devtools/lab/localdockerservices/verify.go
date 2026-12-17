package localdockerservices

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// VerifyFile is the record Verify writes in the run directory.
const VerifyFile = "verify.json"

// The controls Verify checks, in order.
const (
	ControlManifest       = "manifest"
	ControlReadiness      = "readiness"
	ControlStateOwnership = "stateOwnership"
	ControlOwnedResources = "ownedResources"
	// ControlCluster is checked for a deployment with a cluster alone.
	ControlCluster = "cluster"
)

var (
	// ErrControl is returned by Verify for the first control that fails.
	ErrControl = errors.New("control failed")
	// errEmptyState stands for a state that holds no resource.
	errEmptyState = errors.New("the Terraform state holds no resource")
	// errMissing stands for an owned resource Docker no longer lists.
	errMissing = errors.New("missing")
)

// Verification is verify.json: the owner whose deployment was checked, each
// control checked until the first that failed, and whether all passed.
type Verification struct {
	Owner    string    `json:"owner"`
	Controls []Control `json:"controls"`
	Passed   bool      `json:"passed"`
}

// Control is one control's outcome.
type Control struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Error  string `json:"error,omitempty"`
}

// Verify checks the controls of the deployment in r.Directory without
// provisioning or destroying anything: its manifest names the journal's
// owner, every service passes readiness, the Terraform state holds
// resources whose ownership is the journal's, and Docker lists the
// manifest's containers and owned volumes and networks. A deployment with
// a cluster adds the check the acceptance harness attaches with: each
// container running, labelled with the owner and publishing its endpoint's
// port, and the run's kubeconfig reaching a ready API with one Ready node
// and the namespace annotated with the owner. It stops at the first
// control that fails, returning ErrControl naming it, and writes
// verify.json.
func (p *Provisioner) Verify(ctx context.Context, r testinfrastructure.Run) (Verification, error) {
	j, err := journal.Read(r.Directory)
	if err != nil {
		return Verification{}, fmt.Errorf("verify: %w", err)
	}
	if j.Kind != "" {
		return Verification{}, fmt.Errorf("verify: %w: it names owner %s of kind %q", ErrForeign, j.Owner, j.Kind)
	}
	r.Suite.HostingEnvironment, r.Suite.Name = capabilityprofile.SplitID(j.CapabilityProfile)
	v := Verification{Owner: j.Owner}
	var d *deployment.Manifest
	controls := []struct {
		name  string
		check func() error
	}{
		{ControlManifest, func() error {
			d, err = deployment.Read(filepath.Join(r.Directory, acceptancerun.ManifestFile))
			if err == nil && (d.Owner != j.Owner || d.Services == nil) {
				err = fmt.Errorf("%w: the manifest names owner %s", ErrForeign, d.Owner)
			}
			return err
		}},
		{ControlReadiness, func() error {
			return p.answering(ctx, Services{Postgres: d.Services.Postgres, ObjectStore: d.Services.ObjectStore, Gitea: d.Services.Gitea})
		}},
		{ControlStateOwnership, func() error { return p.stateOwnership(ctx, r, *j) }},
		{ControlOwnedResources, func() error { return p.present(ctx, j.Owner, d.Services) }},
		{ControlCluster, func() error { return deployment.Verify(ctx, d, p.DockerCommand) }},
	}
	var failed error
	for _, c := range controls {
		if c.name == ControlCluster && d.Kubernetes == nil {
			continue
		}
		if err := c.check(); err != nil {
			v.Controls = append(v.Controls, Control{Name: c.name, Error: err.Error()})
			failed = fmt.Errorf("%w: %s: %w", ErrControl, c.name, err)
			break
		}
		v.Controls = append(v.Controls, Control{Name: c.name, Passed: true})
	}
	v.Passed = failed == nil
	if err := journal.WriteJSON(filepath.Join(r.Directory, VerifyFile), v); err != nil {
		return v, errors.Join(failed, fmt.Errorf("verify record: %w", err))
	}
	return v, failed
}

// DockerCommand runs the Docker CLI with args within its bound and
// returns what it printed.
func (p *Provisioner) DockerCommand(ctx context.Context, args ...string) ([]byte, error) {
	var out bytes.Buffer
	if err := command.Run(ctx, p.runner(), command.Spec{Path: p.Docker, Args: args, Stdout: &out, Bound: dockerBound}); err != nil {
		return nil, fmt.Errorf("docker %s: %w", args[0], err)
	}
	return out.Bytes(), nil
}

// stateOwnership requires a state that holds resources, every one of them
// and the variables naming the journal's owner.
func (p *Provisioner) stateOwnership(ctx context.Context, r testinfrastructure.Run, j journal.Deployment) error {
	stage, err := p.stage(ctx, r.Directory, j.Terraform, r)
	if err != nil {
		return err
	}
	listed, err := stage.StateList(ctx)
	if err != nil {
		return fmt.Errorf("state list: %w", err)
	}
	if len(listed) == 0 {
		return errEmptyState
	}
	if err := stage.VerifyStateOwner(ctx, j.Owner); err != nil {
		return fmt.Errorf("state ownership: %w", err)
	}
	return nil
}

// present requires Docker to list each of the manifest's containers, and
// at least one volume and network, with the owner's label.
func (p *Provisioner) present(ctx context.Context, owner string, s *deployment.Services) error {
	owned, err := p.Owned(ctx, owner)
	if err != nil {
		return err
	}
	ids := []string{s.Postgres.Container, s.ObjectStore.Container, s.Gitea.Container}
	if s.Dex != nil {
		ids = append(ids, s.Dex.Container)
	}
	for _, id := range ids {
		if !slices.ContainsFunc(owned.Containers, func(listed string) bool { return listed != "" && strings.HasPrefix(id, listed) }) {
			return fmt.Errorf("container %.12s is %w", id, errMissing)
		}
	}
	if len(owned.Volumes) == 0 || len(owned.Networks) == 0 {
		return fmt.Errorf("owned volumes %v and networks %v: one of them is %w", owned.Volumes, owned.Networks, errMissing)
	}
	return nil
}
