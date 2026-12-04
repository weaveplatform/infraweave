package containers

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// Platform runs a suite's scenarios against the dependencies the
// acceptance suite starts on the runner's Docker through testcontainers.
// It provisions nothing beforehand, so every step but the scenarios is
// empty.
type Platform struct{}

var _ platform.Platform = Platform{}

// Preflight requires nothing: the scenarios that need Docker skip without
// it, or fail under INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1.
func (Platform) Preflight(context.Context, platform.Run) (platform.Prerequisites, error) {
	return platform.Prerequisites{}, nil
}

// Up provisions nothing and returns a journal without an owner.
func (Platform) Up(context.Context, platform.Run) (journal.Deployment, error) {
	return journal.Deployment{}, nil
}

// Attach hands the scenarios no manifest.
func (Platform) Attach(context.Context, journal.Deployment) (deployment.Deployment, error) {
	return deployment.Deployment{}, nil
}

// Diagnostics retains nothing: a failed scenario leaves its own evidence.
func (Platform) Diagnostics(context.Context, platform.Run) error { return nil }

// Down removes nothing: each test binary removes its own containers.
func (Platform) Down(context.Context, platform.Run) (journal.Cleanup, error) {
	return journal.Cleanup{Passed: true}, nil
}
