package azure_test

import (
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
)

// Azure relying parties rely on the value hash alone, so the adapter
// keeps no audit source and runs no command for one.
func TestUnitAzurePassesTheFederationContractWithoutAnAuditSource(t *testing.T) {
	r := providertest.NewRecorded(t)
	providertest.RunFederation(t, providertest.FederationSubject{
		Provider: azure.New(provider.CLI{Commands: r}), Identifiers: provider.Identifiers{}, NoAuditSource: true,
	})
}
