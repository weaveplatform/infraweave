package assembly

import (
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/adapters/http"
)

// Actions trigger, confirm and discard runs for a domain that has decided
// that its caller may.
func (d *Domain) Actions() runsapi.Actions { return http.NewActions(d.trigger, d.control) }
