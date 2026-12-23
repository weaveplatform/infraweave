package registry

import (
	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// Register registers the registry area's steps on sc.
func Register(sc *godog.ScenarioContext, w *harness.World) {
	(&moduleSteps{w: w}).register(sc)
	(&searchSteps{w: w}).register(sc)
	(&attachmentSteps{w: w}).register(sc)
	(&gpgKeySteps{w: w}).register(sc)
	(&versionSteps{w: w}).register(sc)
	(&testRunSteps{w: w}).register(sc)
	(&protocolSteps{w: w}).register(sc)
	inits := &initSteps{w: w}
	inits.register(sc)
	(&fileSteps{w: w, init: inits}).register(sc)
	(&loginSteps{w: w}).register(sc)
	(&shareSteps{w: w}).register(sc)
	(&consumerSteps{w: w}).register(sc)
	versions := &providerVersionSteps{w: w}
	versions.register(sc)
	(&providerInstallSteps{init: inits, versions: versions}).register(sc)
	(&providerDocsSteps{w: w}).register(sc)
	(&tarballSteps{w: w}).register(sc)
	(&runFrontSteps{w: w, init: inits}).register(sc)
	(&proposedChangeSteps{w: w}).register(sc)
}
