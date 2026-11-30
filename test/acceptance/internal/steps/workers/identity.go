package workers

import (
	"context"

	"github.com/cucumber/godog"
)

func (c *controllerSteps) registerIdentity(sc *godog.ScenarioContext) {
	sc.Step(`^the Managed WorkerPool "(\w+)" of capacity (\d+) in the space "(\w+)", `+
		`declaring the Azure managed identity "([^"]+)" of the issuer "([^"]+)", is applied in "(\w+)"$`, c.declaring)
}

// declaring applies a Managed WorkerPool as managed does whose spec
// declares the Azure managed identity subject of issuer, after the
// scenario's names resolve, as the identity its workers hold.
func (c *controllerSteps) declaring(ctx context.Context, name string, capacity int64, space, subject, issuer, in string) error {
	return c.managedOn(ctx, name, capacity, space, in, "", func(spec, _ map[string]any) {
		spec["identity"] = map[string]any{
			"provider": "AZURE_MANAGED_IDENTITY", "issuer": c.w.Resolve(issuer), "subject": c.w.Resolve(subject),
		}
	})
}
