package acceptance

import (
	"fmt"
	"os"
	"testing"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/api"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/auth"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/authz"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/cli"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/cloud"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/configuration"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/events"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/expressions"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/organization"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/platform"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/policies"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/registry"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/runs"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/selftest"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/stacks"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/state"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/tiers"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/vcs"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/vendors"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/steps/workers"
)

// areas register each area's steps on every scenario. No step text
// matches the steps of two areas, so their order changes nothing.
var areas = []func(*godog.ScenarioContext, *harness.World){
	api.Register,
	auth.Register,
	authz.Register,
	organization.Register,
	tiers.Register,
	stacks.Register,
	configuration.Register,
	cloud.Register,
	expressions.Register,
	vcs.Register,
	vendors.Register,
	runs.Register,
	workers.Register,
	state.Register,
	platform.Register,
	policies.Register,
	events.Register,
	registry.Register,
	cli.Register,
	selftest.Register,
}

func TestMain(m *testing.M) {
	finish, err := progressTrace()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := harness.MainWithBuild(m)
	if err := finish(code); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}

func TestAccFeatures(t *testing.T) { harness.Features(t, areas) }

func TestE2EFeatures(t *testing.T) { harness.E2EFeatures(t, areas) }
