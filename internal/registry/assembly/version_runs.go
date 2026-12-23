package assembly

import (
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// VersionRuns answers the runs domain the version each module test run
// tests, which the registry keeps.
func (d *Domain) VersionRuns() runsapi.VersionRuns { return d.store }
