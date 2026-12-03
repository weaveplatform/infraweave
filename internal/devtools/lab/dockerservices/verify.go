package dockerservices

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/test/deps"
)

// VerifyFile is the record Verify writes in the run directory.
const VerifyFile = "verify.json"

// The controls Verify checks, in order.
const (
	ControlManifest       = "manifest"
	ControlReadiness      = "readiness"
	ControlStateOwnership = "stateOwnership"
	ControlOwnedResources = "ownedResources"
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
// manifest's containers and owned volumes and networks. It stops at the
// first control that fails, returning ErrControl naming it, and writes
// verify.json.
func (p *Platform) Verify(ctx context.Context, r platform.Run) (Verification, error) {
	j, err := journal.Read(r.Directory)
	if err != nil {
		return Verification{}, fmt.Errorf("verify: %w", err)
	}
	if j.Kind != "" {
		return Verification{}, fmt.Errorf("verify: %w: it names owner %s of kind %q", ErrForeign, j.Owner, j.Kind)
	}
	r.Suite.Name = j.Suite
	v := Verification{Owner: j.Owner}
	var d *deps.Deployment
	controls := []struct {
		name  string
		check func() error
	}{
		{ControlManifest, func() error {
			d, err = deps.ReadDeployment(filepath.Join(r.Directory, scenario.ManifestFile))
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
	}
	var failed error
	for _, c := range controls {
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

// stateOwnership requires a state that holds resources, every one of them
// and the variables naming the journal's owner.
func (p *Platform) stateOwnership(ctx context.Context, r platform.Run, j journal.Deployment) error {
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
func (p *Platform) present(ctx context.Context, owner string, s *deps.Services) error {
	owned, err := p.Owned(ctx, owner)
	if err != nil {
		return err
	}
	for _, id := range []string{s.Postgres.Container, s.ObjectStore.Container, s.Gitea.Container} {
		if !slices.ContainsFunc(owned.Containers, func(listed string) bool { return listed != "" && strings.HasPrefix(id, listed) }) {
			return fmt.Errorf("container %.12s is %w", id, errMissing)
		}
	}
	if len(owned.Volumes) == 0 || len(owned.Networks) == 0 {
		return fmt.Errorf("owned volumes %v and networks %v: one of them is %w", owned.Volumes, owned.Networks, errMissing)
	}
	return nil
}
