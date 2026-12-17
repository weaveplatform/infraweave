package testinfrastructure

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// Run is one capability profile run as its infrastructure sees it.
type Run struct {
	Suite capabilityprofile.Definition
	// Platform is where the run's gherkin feature scenarios run: the
	// capability profile's infrastructure, or
	// the one the run names instead.
	Platform capabilityprofile.Infrastructure
	// Directory is the run directory, absolute; the platform keeps its
	// journal, state and evidence there.
	Directory string
	// Owner labels every resource the run owns.
	Owner    string
	Progress *evidence.Progress
}

// Prerequisites are the tools Preflight found, which result.json records.
type Prerequisites struct {
	// TerraformVersion is the version of the Terraform the platform
	// applies its roots with; empty for a platform that applies none.
	TerraformVersion string
}

// Provisioner provisions what a capability profile's
// gherkin feature scenarios run against, hands it to them, and removes it.
type Provisioner interface {
	// Preflight fails, naming the missing prerequisite, before anything is
	// provisioned, and returns the versions of the tools it found.
	Preflight(ctx context.Context, r Run) (Prerequisites, error)
	// Up provisions the platform and returns the run's journal. A journal
	// without an owner records that nothing was provisioned, and the run
	// then calls neither Diagnostics nor Down.
	Up(ctx context.Context, r Run) (journal.Deployment, error)
	// Attach returns the deployment manifest the gherkin feature scenarios read for the
	// journal j of the run r. A platform reads the run's directory and
	// capability profile from r when its manifest needs them. A manifest of
	// schema 0 hands the gherkin feature scenarios nothing, and they start their own
	// dependencies.
	Attach(ctx context.Context, r Run, j journal.Deployment) (deployment.Manifest, error)
	// Diagnostics retains the evidence of a failed run.
	Diagnostics(ctx context.Context, r Run) error
	// Down removes everything the run owns and verifies its absence.
	Down(ctx context.Context, r Run) (journal.Cleanup, error)
}

// Finisher is a platform with work between a run's passing
// gherkin feature scenarios and Down, such as copying a deployed server's
// coverage out of it while it still runs, so the capability profile's coverage holds it. Down
// finishes a run whose gherkin feature scenarios ended first.
type Finisher interface {
	Finish(ctx context.Context, r Run) error
}

// ErrUnregistered is returned for a platform no Registry entry provides.
var ErrUnregistered = errors.New("the platform is not available to infraweave-lab")

// Registry holds the platforms infraweave-lab can run a capability profile
// on.
type Registry struct {
	platforms map[capabilityprofile.Infrastructure]Provisioner
}

// Register makes p the platform called name, replacing any before it.
func (r *Registry) Register(name capabilityprofile.Infrastructure, p Provisioner) {
	if r.platforms == nil {
		r.platforms = map[capabilityprofile.Infrastructure]Provisioner{}
	}
	r.platforms[name] = p
}

// Lookup returns the platform called name, or ErrUnregistered naming the
// platforms there are.
func (r *Registry) Lookup(name capabilityprofile.Infrastructure) (Provisioner, error) {
	if p, ok := r.platforms[name]; ok {
		return p, nil
	}
	return nil, fmt.Errorf("%w: %s (available: %v)", ErrUnregistered, name, r.Names())
}

// Names are the registered platforms, in the order of capabilityprofile.Infrastructures.
func (r *Registry) Names() []capabilityprofile.Infrastructure {
	var out []capabilityprofile.Infrastructure
	for _, name := range capabilityprofile.Infrastructures {
		if _, ok := r.platforms[name]; ok {
			out = append(out, name)
		}
	}
	return slices.Clip(out)
}
