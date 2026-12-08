package platform_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

type named string

func (named) Preflight(context.Context, platform.Run) (platform.Prerequisites, error) {
	return platform.Prerequisites{}, nil
}

func (named) Up(context.Context, platform.Run) (journal.Deployment, error) {
	return journal.Deployment{}, nil
}

func (named) Attach(context.Context, journal.Deployment) (deployment.Manifest, error) {
	return deployment.Manifest{}, nil
}
func (named) Diagnostics(context.Context, platform.Run) error { return nil }
func (named) Down(context.Context, platform.Run) (journal.Cleanup, error) {
	return journal.Cleanup{}, nil
}

func TestUnitRegistryLooksUpWhatWasRegistered(t *testing.T) {
	var r platform.Registry
	if _, err := r.Lookup(capabilityprofile.PlatformContainers); !errors.Is(err, platform.ErrUnregistered) {
		t.Errorf("an empty registry: %v", err)
	}
	r.Register(capabilityprofile.PlatformKubeCluster, named("cluster"))
	r.Register(capabilityprofile.PlatformContainers, named("old"))
	r.Register(capabilityprofile.PlatformContainers, named("containers"))
	if p, err := r.Lookup(capabilityprofile.PlatformContainers); err != nil || p != named("containers") {
		t.Errorf("containers = %v, %v; want the later registration", p, err)
	}
	if got := r.Names(); !slices.Equal(got, []capabilityprofile.Platform{capabilityprofile.PlatformContainers, capabilityprofile.PlatformKubeCluster}) {
		t.Errorf("Names = %v", got)
	}
	_, err := r.Lookup(capabilityprofile.PlatformAWS)
	if !errors.Is(err, platform.ErrUnregistered) || !strings.Contains(err.Error(), "aws (available: [containers kubecluster])") {
		t.Errorf("an unregistered platform: %v", err)
	}
}
