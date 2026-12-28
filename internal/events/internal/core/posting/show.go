package posting

import (
	"cmp"
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Show makes the message of run in channel show the planned changes, or hide
// them. message is the one the person pressed the button on, which is the
// run's when it was forgotten here.
func (s *Service) Show(ctx context.Context, account kernel.AccountID, channel, message string, run kernel.ULID, shown bool) error {
	return s.outcome(s.show(ctx, Key{Account: account, Channel: channel}, run, func(p *Posted) bool {
		changed := p.Shown != shown
		p.ID, p.Shown = cmp.Or(p.ID, message), shown
		return changed
	}))
}
