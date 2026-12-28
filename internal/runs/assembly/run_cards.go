package assembly

import runsapi "github.com/weaveplatform/infraweave/internal/runs/api"

// RunCards reads what a chat message shows of a run.
func (d *Domain) RunCards() runsapi.RunCards { return d.changes }
