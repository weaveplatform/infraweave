package assembly

import runsapi "github.com/weaveplatform/infraweave/internal/runs/api"

// PhaseLogs reads the end of a phase's masked log, for text that quotes it.
func (d *Domain) PhaseLogs() runsapi.PhaseLogs { return d.phaseLogs }
