package hostedvcsproviders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
)

// ErrRemains is returned for a cleanup that found something of the run
// still there.
var ErrRemains = errors.New("the run's resources remain")

// errAfterDestroy is what a destroy that passed left behind.
var errAfterDestroy = errors.New("after destroy")

// Cleanup is what Down did to the provider, which cleanup.json records as
// its vcs section.
type Cleanup struct {
	Provider string `json:"provider"`
	// Hooks is what became of the run's webhooks: restored, detached or
	// none.
	Hooks string `json:"hooks"`
	// Terraform is what the destroy of the provider's root did.
	Terraform *terraform.Destroyed `json:"terraform,omitempty"`
	// Remaining is what the readback found after the destroy.
	Remaining *Remaining `json:"remaining,omitempty"`
	// Tunnel is how the quick tunnel ended: stopped or none.
	Tunnel string `json:"tunnel"`
	// Stopped is whether what the provider started on the runner is gone.
	Stopped bool `json:"stopped"`
	// Errors are the cleanup's failures, in order.
	Errors []string `json:"errors,omitempty"`
}

// Down removes everything the run in r.Directory owns and reads back its
// absence: each phase's Docker services, then the run's webhooks, its
// root, its tunnel and what the provider started. It reads the run from
// its journals, so a cleanup in another process resumes where a run
// stopped, and running it again verifies absence again. A directory
// without the provider's journal is one phase's, which it removes as the
// Docker services platform does. It writes cleanup.json.
func (p *Provisioner) Down(ctx context.Context, r testinfrastructure.Run) (journal.Cleanup, error) {
	rec, err := readRecord(r.Directory)
	if errors.Is(err, os.ErrNotExist) {
		c, err := p.services(nil).Down(ctx, r)
		return c, err //nolint:wrapcheck // the services platform names its cleanup
	}
	if err != nil {
		return journal.Cleanup{Error: err.Error()}, err
	}
	j, err := journal.Read(r.Directory)
	if err != nil {
		return journal.Cleanup{Error: err.Error()}, fmt.Errorf("%w: %w", ErrPlatform, err)
	}
	pv, err := p.Registry.Lookup(rec.Provider)
	if err != nil {
		return journal.Cleanup{Owner: j.Owner, Error: err.Error()}, err
	}
	c := journal.Cleanup{Owner: j.Owner}
	var errs []error
	for _, name := range rec.Phases {
		dir := filepath.Join(r.Directory, name)
		if _, err := os.Stat(filepath.Join(dir, journal.File)); err != nil {
			continue
		}
		pc, err := p.services(nil).Down(ctx, testinfrastructure.Run{Suite: r.Suite, Platform: r.Platform, Directory: dir, Progress: r.Progress})
		if c.Phases == nil {
			c.Phases = map[string]journal.Cleanup{}
		}
		c.Phases[name] = pc
		errs = append(errs, err)
	}
	v := p.provide(ctx, r, pv, rec, j.Owner)
	for _, e := range v.Errors {
		errs = append(errs, fmt.Errorf("%w: %s", ErrRemains, e))
	}
	raw, err := json.Marshal(v)
	errs = append(errs, err)
	c.VCS = raw
	err = errors.Join(errs...)
	c.Passed = err == nil
	if err != nil {
		c.Error = p.redact(err.Error())
	}
	if werr := journal.WriteJSON(filepath.Join(r.Directory, journal.CleanupFile), c); werr != nil {
		c.Passed = false
		err = errors.Join(err, werr)
	}
	return c, err
}

// provide removes what the run made on the provider and the runner, in
// order, recording each failure and going on, so one failure leaves as
// little as it can.
func (p *Provisioner) provide(ctx context.Context, r testinfrastructure.Run, pv Provider, rec *record, owner string) Cleanup {
	spec := pv.Spec()
	v := Cleanup{Provider: spec.Name, Hooks: "none", Tunnel: "none"}
	fail := func(err error) {
		if err != nil {
			v.Errors = append(v.Errors, p.redact(err.Error()))
		}
	}
	h := p.host(r, owner)
	var env map[string]string
	if rec.Started {
		var err error
		env, err = pv.Environment(h)
		fail(err)
		p.secrets(env)
	}
	if rec.Applying && env != nil {
		stage := p.stage(r, pv, env)
		if app, ok := pv.(AppHook); ok {
			err := app.Restore(ctx, h, filepath.Join(r.Directory, HookDirectory))
			fail(err)
			if err == nil {
				v.Hooks = "restored"
			}
		} else {
			hooks, err := p.detach(ctx, stage, pv, owner, rec.Suffix)
			fail(err)
			if hooks && err == nil {
				v.Hooks = "detached"
			}
		}
		var destroyed terraform.Destroyed
		err := p.retry(ctx, stage, func() error {
			var err error
			destroyed, err = stage.Destroy(ctx, owner, applyBound)
			return err //nolint:wrapcheck // the stage names Terraform's failure
		})
		fail(err)
		if err == nil {
			v.Terraform = &destroyed
			if !destroyed.EmptyState {
				fail(fmt.Errorf("%w: the state of %s's root is not empty", errAfterDestroy, spec.Name))
			}
			remaining, err := p.readBack(ctx, h, pv, rec)
			fail(err)
			if err == nil {
				v.Remaining = &remaining
				if !remaining.Absent() {
					fail(fmt.Errorf("%w: %s still has %s", errAfterDestroy, spec.Name,
						strings.Join(slices.Concat(remaining.Repositories, remaining.Hooks), ", ")))
				}
			}
		}
	}
	if rec.Delivering {
		if _, bridged := pv.(Bridged); !bridged {
			err := p.stopTunnel(ctx, filepath.Join(r.Directory, ProviderDirectory, TunnelDirectory))
			fail(err)
			if err == nil {
				v.Tunnel = "stopped"
			}
		}
	}
	if rec.Started {
		err := pv.Stop(ctx, h)
		fail(err)
		v.Stopped = err == nil
	}
	return v
}

// readBack reads back the run's repositories and hooks after the destroy.
// A bridged provider's server is the run's container, so once a cleanup
// has removed that container its API no longer answers, and the
// container's absence is the readback: what the run made went with it.
func (p *Provisioner) readBack(ctx context.Context, h Host, pv Provider, rec *record) (Remaining, error) {
	if b, bridged := pv.(Bridged); bridged {
		exists, err := ContainerExists(ctx, h, b.Container(h))
		if err != nil {
			return Remaining{}, err
		}
		if !exists {
			return Remaining{Repositories: []string{}, Hooks: []string{}, ContainerGone: true}, nil
		}
	}
	return pv.Remaining(ctx, h, Readback{Repositories: Names(rec.Suffix), PublicURL: rec.PublicURL}) //nolint:wrapcheck // the provider names its readback
}

// detach applies the provider's root with no hooks once its state holds
// one, reporting whether it did: the gherkin feature scenarios remove the
// hooks they set, and this removes those a failed one left. A root that was never
// fully applied holds no hook and is left to the destroy.
func (p *Provisioner) detach(ctx context.Context, stage *terraform.Stage, pv Provider, owner, suffix string) (bool, error) {
	if _, err := os.Stat(filepath.Join(stage.Directory, terraform.StateFile)); err != nil {
		return false, nil //nolint:nilerr // a stage without state has no hook
	}
	listed, err := stage.StateList(ctx)
	if err != nil {
		return false, fmt.Errorf("the hooks of %s: %w", stage.Where, err)
	}
	if !slices.ContainsFunc(listed, func(a string) bool { return strings.Contains(a, "hook") }) {
		return false, nil
	}
	vars, err := p.variables(pv, owner, suffix)
	if err != nil {
		return true, fmt.Errorf("detach the hooks of %s: %w", stage.Where, err)
	}
	err = p.retry(ctx, stage, func() error {
		if err := stage.Plan(ctx, vars); err != nil {
			return err //nolint:wrapcheck // the stage names Terraform's failure
		}
		return stage.Apply(ctx, applyBound) //nolint:wrapcheck // the stage names Terraform's failure
	})
	if err != nil {
		return true, fmt.Errorf("detach the hooks of %s: %w", stage.Where, err)
	}
	return true, nil
}

// stopTunnel stops the run's quick tunnel: the one this process opened,
// or, for a cleanup in another process, the session it left. A session
// that never started has nothing to stop.
func (p *Provisioner) stopTunnel(ctx context.Context, dir string) error {
	p.mu.Lock()
	stop := p.open[dir]
	delete(p.open, dir)
	p.mu.Unlock()
	if stop != nil {
		return stop(ctx)
	}
	if _, err := os.Stat(filepath.Join(dir, "session.json")); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := p.tunnels().Stop(ctx, dir); err != nil {
		return fmt.Errorf("stop the quick tunnel: %w", err)
	}
	return nil
}
