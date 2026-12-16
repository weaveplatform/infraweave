package azure

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// FlushCoverage returns provider.ErrCoverageNotWired: the azure hosting
// deployment's server runtime writes no coverage to its object store.
func (*Provider) FlushCoverage(context.Context, provider.Deployment) error {
	return provider.ErrCoverageNotWired
}

// FetchCoverage returns provider.ErrCoverageNotWired, as FlushCoverage
// does.
func (*Provider) FetchCoverage(context.Context, provider.Deployment, string) error {
	return provider.ErrCoverageNotWired
}
