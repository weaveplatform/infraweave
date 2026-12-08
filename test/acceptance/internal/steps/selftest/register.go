package selftest

import (
	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// Register registers the harness self-test steps on sc, sharing the
// scenario's World w.
func Register(sc *godog.ScenarioContext, w *harness.World) {
	(&harnessSteps{w: w}).register(sc)
}
