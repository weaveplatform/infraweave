package testinfrastructure_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

type named string

func (named) Preflight(context.Context, testinfrastructure.Run) (testinfrastructure.Prerequisites, error) {
	return testinfrastructure.Prerequisites{}, nil
}

func (named) Up(context.Context, testinfrastructure.Run) (journal.Deployment, error) {
	return journal.Deployment{}, nil
}

func (named) Attach(context.Context, testinfrastructure.Run, journal.Deployment) (deployment.Manifest, error) {
	return deployment.Manifest{}, nil
}
func (named) Diagnostics(context.Context, testinfrastructure.Run) error { return nil }
func (named) Down(context.Context, testinfrastructure.Run) (journal.Cleanup, error) {
	return journal.Cleanup{}, nil
}

func TestUnitRegistryLooksUpWhatWasRegistered(t *testing.T) {
	var r testinfrastructure.Registry
	if _, err := r.Lookup(capabilityprofile.InfrastructureLocalTestcontainers); !errors.Is(err, testinfrastructure.ErrUnregistered) {
		t.Errorf("an empty registry: %v", err)
	}
	r.Register(capabilityprofile.InfrastructureLocalK3sCluster, named("cluster"))
	r.Register(capabilityprofile.InfrastructureLocalTestcontainers, named("old"))
	r.Register(capabilityprofile.InfrastructureLocalTestcontainers, named("containers"))
	if p, err := r.Lookup(capabilityprofile.InfrastructureLocalTestcontainers); err != nil || p != named("containers") {
		t.Errorf("containers = %v, %v; want the later registration", p, err)
	}
	if got := r.Names(); !slices.Equal(
		got,
		[]capabilityprofile.Infrastructure{capabilityprofile.InfrastructureLocalTestcontainers, capabilityprofile.InfrastructureLocalK3sCluster},
	) {
		t.Errorf("Names = %v", got)
	}
	_, err := r.Lookup(capabilityprofile.InfrastructureManagedCloudPlatform)
	if !errors.Is(err, testinfrastructure.ErrUnregistered) || !strings.Contains(err.Error(), "managed-cloud-platform (available: [local-testcontainers local-k3s-cluster])") {
		t.Errorf("an unregistered platform: %v", err)
	}
}
