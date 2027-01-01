package destinations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/shipping"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
)

// mostRejections is how many answers in a row may refuse the settings.
//
// ref: decision 0015 § "Destinations"
const mostRejections = 3

// Open implements shipping.Receiver.
func (s *Service) Open(ctx context.Context, l shipping.Line) (shipping.Outlet, error) {
	d, err := s.d.Store.Destination(ctx, l.Account, l.Receiver, webhooks.NoLock)
	if errors.Is(err, ErrNotFound) {
		return nil, nil //nolint:nilnil // Receiver answers nil for a receiver that is gone
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	if d.Paused != "" {
		return nil, nil //nolint:nilnil // as above
	}
	return outlet{s, d}, nil
}

type outlet struct {
	*Service

	to Destination
}

func (o outlet) Batch() int { return o.to.BatchSize }

// Runs is false: only a webhook is sent run state changes.
func (outlet) Runs() bool { return false }

func (o outlet) Send(ctx context.Context, items []shipping.Item) (shipping.Result, error) {
	sent, err := o.post(ctx, o.to, items, false)
	if err != nil {
		return shipping.Result{}, err
	}
	if sent.failure != nil {
		return shipping.Result{Failure: sent.failure, Wait: sent.after}, nil
	}
	if sent.rejected > 0 {
		// OTLP forbids sending a batch again that was taken in part.
		o.d.Log.WarnContext(ctx, "a collector took a batch of audit entries in part",
			"account", o.to.Account, "destination", o.to.ID, "rejected", sent.rejected, "error", sent.why)
	}
	return shipping.Result{Record: func(ctx context.Context) error {
		return o.d.Store.Delivered(ctx, o.to.Account, o.to.ID, sent.at) //nolint:wrapcheck // the store names the write
	}}, nil
}

// Failed counts the failure, and pauses the destination at the last one it
// may have. It decides nothing about a destination that was changed since
// the batch was sent.
func (o outlet) Failed(ctx context.Context, _ []shipping.Item, attempts int, r shipping.Result) (shipping.Next, error) {
	d, err := o.d.Store.Destination(ctx, o.to.Account, o.to.ID, webhooks.Update)
	if errors.Is(err, ErrNotFound) || err == nil && d.Version != o.to.Version {
		return shipping.Stop, nil
	}
	if err != nil {
		return shipping.Stop, err //nolint:wrapcheck // the store names the read
	}
	failed, _ := errors.AsType[*Failure](r.Failure)
	was := d.Rejections
	d.Rejections = 0
	switch failed.Status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden:
		d.Rejections = was + 1
	}
	switch {
	case d.Rejections >= mostRejections:
		return shipping.Stop, o.pause(ctx, d, SettingsRejected, failed)
	case attempts >= o.d.MaxAttempts:
		return shipping.Stop, o.pause(ctx, d, DeliveryFailing, failed)
	case d.Rejections == was:
		return shipping.Retry, nil
	}
	return shipping.Retry, o.d.Store.WriteDestination(ctx, d) //nolint:wrapcheck // the store names the write
}

// pause keeps d's place in the trail and reports the failure. The report
// concerns a delivery, so no notification policy sends it on.
func (o outlet) pause(ctx context.Context, d Destination, why Reason, failed *Failure) error {
	d.Paused, d.PauseError, d.Rejections, d.StateChangedAt = why, failed, 0, o.d.Now()
	d.Version++
	if err := errors.Join(o.d.Store.WriteDestination(ctx, d), o.d.Store.HoldLine(ctx, d.line(), true)); err != nil {
		return err //nolint:wrapcheck // the store names each write
	}
	return internalerror.Append(ctx, o.d.Events, internalerror.Report{Account: d.Account, Document: internalerror.Document{ //nolint:wrapcheck // names the failure
		Error: "An audit trail destination was paused.", Code: "audit_destination.paused", Cause: internalerror.Delivery,
		Message: fmt.Sprintf("The destination %s gets no entries until it is resumed (%s). The last failure, at %s: %s.",
			d.ID, why, failed.At.UTC().Format(time.RFC3339), failed),
	}})
}

var _ shipping.Receiver = (*Service)(nil)
