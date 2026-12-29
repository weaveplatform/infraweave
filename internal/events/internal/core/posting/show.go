package posting

import (
	"cmp"
	"context"
	"errors"
	"fmt"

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

// Look is what the message of run in channel shows, with the run as it is now,
// for a person who pressed a button of it. A message that is not known here,
// such as a copy, or that a delivery is changing shows no planned changes.
func (s *Service) Look(ctx context.Context, account kernel.AccountID, channel string, run kernel.ULID) (Content, error) {
	var p Posted
	err := s.d.Atomic(ctx, func(ctx context.Context) (err error) {
		p, err = s.d.Store.HoldMessage(ctx, Key{Account: account, Channel: channel, Run: run})
		return err //nolint:wrapcheck // the store names the read
	})
	if err != nil && !errors.Is(err, ErrNoChannel) && !errors.Is(err, ErrNotConnected) && !errors.Is(err, ErrBusy) {
		return Content{}, err
	}
	card, err := s.d.Runs.Card(ctx, account, run)
	if err != nil {
		return Content{}, fmt.Errorf("read the run to show: %w", err)
	}
	message, err := s.message(ctx, account, card, p.Shown)
	return Content{Run: &message, Mentions: p.Mentions}, err
}
