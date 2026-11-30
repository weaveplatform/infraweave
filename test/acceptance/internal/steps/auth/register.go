package auth

import (
	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// Register registers the auth area's steps on sc, each step group sharing
// the scenario's World w.
func Register(sc *godog.ScenarioContext, w *harness.World) {
	(&authSteps{w: w}).register(sc)
	keys := &keySteps{w: w, keys: map[string]*createdKey{}}
	keys.register(sc)
	keys.registerPersonal(sc)
	(&browserSteps{w: w}).register(sc)
	(&oauthSteps{w: w}).register(sc)
	(&kmsSteps{w: w}).register(sc)
	(&providerSteps{w: w}).register(sc)
	(&issuerSteps{w: w}).register(sc)
	sso := &ssoSteps{w: w}
	sso.register(sc)
	sso.registerGroups(sc)
	(&discoverySteps{w: w}).register(sc)
	(&gitHubSignInSteps{w: w}).register(sc)
	(&mfaSteps{w: w}).register(sc)
	(&relyingPartySteps{w: w}).register(sc)
	(&scimSteps{w: w, clients: map[string]scimClient{}}).register(sc)
}
