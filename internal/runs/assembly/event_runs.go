package assembly

import policyapi "github.com/weaveplatform/infraweave/internal/policies/api"

// EventRuns supplies the runs behind run_updated events to the domain that
// routes them.
func (d *Domain) EventRuns() policyapi.EventRuns { return d.eventRuns }
