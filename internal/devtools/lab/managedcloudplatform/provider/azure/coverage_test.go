package azure_test

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
)

func TestUnitCoverageIsNotWired(t *testing.T) {
	var p provider.Provider = &azure.Provider{}
	if err := p.FlushCoverage(t.Context(), provider.Deployment{}); !errors.Is(err, provider.ErrCoverageNotWired) {
		t.Errorf("FlushCoverage = %v", err)
	}
	if err := p.FetchCoverage(t.Context(), provider.Deployment{Owner: "iw-lab-owner"}, t.TempDir()); !errors.Is(err, provider.ErrCoverageNotWired) {
		t.Errorf("FetchCoverage = %v", err)
	}
}
