package assembly

import (
	"context"

	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// ParseHook is the registry's side of each module's PARSE run's end,
// which internal/app binds to the runs domain.
func (d *Domain) ParseHook() runsapi.ParseHook { return parseHook{d} }

type parseHook struct{ d *Domain }

func (h parseHook) Ended(ctx context.Context, e runsapi.ParseEnded) error {
	return h.d.ver.ParseEnded(ctx, e) //nolint:wrapcheck // the service names each step
}
