package assembly

import (
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// TestRetries hears of the retries of modules' test runs, the back edge
// internal/app binds in the runs domain.
func (d *Domain) TestRetries() runsapi.TestRetries { return d.ver }
