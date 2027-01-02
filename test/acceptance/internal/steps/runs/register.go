package runs

import (
	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// Register registers the runs area's steps on sc, sharing the scenario's
// World w.
func Register(sc *godog.ScenarioContext, w *harness.World) {
	registerSanitization(sc, w)
	(&runSteps{w: w}).register(sc)
	logs := &logSteps{w: w}
	logs.register(sc)
	(&traceSteps{w: w, logs: logs}).register(sc)
	(&diagnosticSteps{w: w}).register(sc)
	(&previewSteps{w: w, archives: map[string][]byte{}}).register(sc)
	(&changeSteps{w: w}).register(sc)
	(&trackedSteps{w: w}).register(sc)
	(&clockSteps{w: w}).register(sc)
	(&scheduledSteps{w: w}).register(sc)
	(&driftSteps{w: w}).register(sc)
	(&policyEvidenceSteps{w: w}).register(sc)
	(&federationSteps{
		w: w, tokens: map[string]string{}, jtis: map[string]string{}, exps: map[string]int64{},
		answers: map[string]int64{},
	}).register(sc)
}
