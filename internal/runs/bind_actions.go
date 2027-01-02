package runs

import (
	runshttp "github.com/weaveplatform/infraweave/internal/runs/adapters/http"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// Actions trigger, confirm and discard runs for a domain that has decided
// that its caller may.
func (d *Domain) Actions() runsapi.Actions { return runshttp.NewActions(d.trigger, d.control) }
