package azure

import (
	"context"
	"fmt"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// ServerPrincipal is provider.ServerPrincipalOf.
func (*Provider) ServerPrincipal(_ context.Context, d provider.Deployment, targetCloud string) (provider.TrustedPrincipal, error) {
	return provider.ServerPrincipalOf(d, targetCloud) //nolint:wrapcheck // the helper names the missing value
}

// WorkerPrincipal is provider.WorkerPrincipalOf.
func (*Provider) WorkerPrincipal(_ context.Context, w deployment.WorkerHosting, target provider.Target) (provider.TrustedPrincipal, error) {
	return provider.WorkerPrincipalOf(w, target) //nolint:wrapcheck // the helper names the missing value
}

// AuditRecords returns provider.ErrNoAuditSource: an Azure relying party's
// use is proven by the value hash a run reads back alone, and no Azure
// log is read for it.
func (*Provider) AuditRecords(context.Context, provider.Identifiers, time.Time, []string) ([]provider.AuditRecord, error) {
	return nil, provider.ErrNoAuditSource
}

// RelyingPartyVariables are the azure relying-party root's subscription
// and the resource group every resource of the root lives in: the worker
// stages' group, where the CI identity may build and the reaper may
// delete.
func (*Provider) RelyingPartyVariables(ids provider.Identifiers) (map[string]any, error) {
	out := map[string]any{}
	for variable, key := range map[string]string{"subscription_id": SubscriptionKey, "resource_group_name": ResourceGroupKey} {
		if ids[key] == "" {
			return nil, fmt.Errorf("azure: %w: the relying parties need %s", provider.ErrIdentifiers, key)
		}
		out[variable] = ids[key]
	}
	return out, nil
}
