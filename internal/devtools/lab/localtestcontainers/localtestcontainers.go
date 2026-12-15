package localtestcontainers

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// Provisioner runs a suite's scenarios against the dependencies the
// acceptance suite starts on the runner's Docker through testcontainers.
// It provisions nothing beforehand, so every step but the scenarios is
// empty.
type Provisioner struct{}

var _ testinfrastructure.Provisioner = Provisioner{}

// Preflight requires nothing: the scenarios that need Docker skip without
// it, or fail under INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1.
func (Provisioner) Preflight(context.Context, testinfrastructure.Run) (testinfrastructure.Prerequisites, error) {
	return testinfrastructure.Prerequisites{}, nil
}

// Up provisions nothing and returns a journal without an owner.
func (Provisioner) Up(context.Context, testinfrastructure.Run) (journal.Deployment, error) {
	return journal.Deployment{}, nil
}

// Attach hands the scenarios no manifest.
func (Provisioner) Attach(context.Context, testinfrastructure.Run, journal.Deployment) (deployment.Manifest, error) {
	return deployment.Manifest{}, nil
}

// Diagnostics retains nothing: a failed scenario leaves its own evidence.
func (Provisioner) Diagnostics(context.Context, testinfrastructure.Run) error { return nil }

// Down removes nothing: each test binary removes its own containers.
func (Provisioner) Down(context.Context, testinfrastructure.Run) (journal.Cleanup, error) {
	return journal.Cleanup{Passed: true}, nil
}
