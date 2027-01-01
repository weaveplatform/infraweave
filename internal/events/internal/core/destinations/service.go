package destinations

import (
	"context"
	"log/slog"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/calling"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/shipping"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
)

// Posts sends requests; *calling.Service is one.
type Posts interface {
	Post(ctx context.Context, ep calling.Endpoint, contentType string, body []byte) calling.Reply
}

// Deps are the destinations'. MaxAttempts is how often a batch is sent
// before its destination is paused.
type Deps struct {
	Store       Store
	Posts       Posts
	Payloads    shipping.Payloads
	Events      internalerror.Outbox
	Atomic      func(context.Context, func(context.Context) error) error
	MaxAttempts int
	Version     string
	Now         func() time.Time
	Log         *slog.Logger
}

// Service keeps the accounts' destinations and sends to them.
type Service struct{ d Deps }

// New constructs the service on d. Its clock defaults to the process clock
// and its log to none.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Service{d: d}
}

// List answers account's destinations, oldest first.
func (s *Service) List(ctx context.Context, account kernel.AccountID) ([]Destination, error) {
	return s.d.Store.Destinations(ctx, account) //nolint:wrapcheck // the store names the read
}

// Create saves a destination of p's account, which gets the entry of its own
// creation first. Nothing is saved when its collector refuses the test
// event, which is a *webhooks.Unverified.
func (s *Service) Create(ctx context.Context, p kernel.Principal, in Input) (Destination, error) {
	var errs []kernel.FieldError
	if e := webhooks.CheckEndpoint(in.Endpoint); e != nil {
		errs = append(errs, *e)
	}
	size := int32(DefaultBatch)
	if in.BatchSize != nil {
		size = *in.BatchSize
	}
	if err := refuse(append(append(errs, checkBatch(size)...), checkHeaders("/headers", in.Headers)...)); err != nil {
		return Destination{}, err
	}
	now := s.d.Now()
	d := Destination{
		ID: kernel.NewULID(), Account: p.AccountID, Endpoint: in.Endpoint, Headers: lower(in.Headers), BatchSize: int(size),
		CreatedAt: now, StateChangedAt: now, Version: 1,
	}
	d.HeaderNames = names(d.Headers)
	if err := s.verify(ctx, p, d); err != nil {
		return Destination{}, err
	}
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		if err := s.d.Store.CreateDestination(ctx, d); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if err := s.d.Store.StartLine(ctx, d.line()); err != nil {
			return err //nolint:wrapcheck // as above
		}
		return audit.Change(ctx, p, audit.AuditTrailDestinationCreate, resource(d)) //nolint:wrapcheck // names the entry
	})
	return d, err
}

// Update changes the destination id of p's account. It answers ErrChanged
// when another caller changed it while its collector was tried, and
// kernel.ErrStale when expect does not accept its version. An update that
// names nothing changes nothing.
func (s *Service) Update(ctx context.Context, p kernel.Principal, id kernel.ULID, expect kernel.Expect, u Update) (Destination, error) {
	seen, err := s.d.Store.Destination(ctx, p.AccountID, id, webhooks.NoLock)
	if err != nil {
		return Destination{}, err //nolint:wrapcheck // the store names the read
	}
	if err := expect.Check(seen.Version); err != nil {
		return Destination{}, err //nolint:wrapcheck // kernel.ErrStale, which the HTTP layer answers with 412
	}
	next, test, err := seen.with(u)
	if err != nil {
		return Destination{}, err
	}
	if !test && next.BatchSize == seen.BatchSize {
		return seen, nil
	}
	if test {
		if err := s.verify(ctx, p, next); err != nil {
			return Destination{}, err
		}
	}
	return s.change(ctx, p, id, audit.AuditTrailDestinationUpdate, func(ctx context.Context, d *Destination) (bool, error) {
		if err := expect.Check(d.Version); err != nil {
			return false, err //nolint:wrapcheck // as above
		}
		if d.Version != seen.Version {
			return false, ErrChanged
		}
		d.Endpoint, d.Headers, d.HeaderNames, d.BatchSize, d.Rejections = next.Endpoint, next.Headers, next.HeaderNames, next.BatchSize, 0
		if d.Paused != "" {
			return true, nil
		}
		return true, s.d.Store.HoldLine(ctx, d.line(), false) //nolint:wrapcheck // the store names the write
	})
}

// Pause sends nothing more to the destination id of p's account.
func (s *Service) Pause(ctx context.Context, p kernel.Principal, id kernel.ULID) (Destination, error) {
	return s.change(ctx, p, id, audit.AuditTrailDestinationPause, func(ctx context.Context, d *Destination) (bool, error) {
		if d.Paused == Requested {
			return false, nil
		}
		if d.Paused == "" {
			d.StateChangedAt = s.d.Now()
		}
		d.Paused, d.PauseError, d.Rejections = Requested, nil, 0
		return true, s.d.Store.HoldLine(ctx, d.line(), true) //nolint:wrapcheck // the store names the write
	})
}

// Resume sends to the destination id of p's account again: what it missed
// when infraweave paused it, and only later entries when an admin did.
func (s *Service) Resume(ctx context.Context, p kernel.Principal, id kernel.ULID) (Destination, error) {
	return s.change(ctx, p, id, audit.AuditTrailDestinationResume, func(ctx context.Context, d *Destination) (bool, error) {
		was := d.Paused
		if was == "" {
			return false, nil
		}
		d.Paused, d.PauseError, d.Rejections, d.StateChangedAt = "", nil, 0, s.d.Now()
		if was == Requested {
			return true, s.d.Store.StartLine(ctx, d.line()) //nolint:wrapcheck // the store names the write
		}
		return true, s.d.Store.HoldLine(ctx, d.line(), false) //nolint:wrapcheck // as above
	})
}

// Delete deletes the destination id of p's account; kernel.ErrStale when
// expect does not accept its version.
func (s *Service) Delete(ctx context.Context, p kernel.Principal, id kernel.ULID, expect kernel.Expect) error {
	return s.d.Atomic(ctx, func(ctx context.Context) error {
		d, err := s.d.Store.Destination(ctx, p.AccountID, id, webhooks.Update)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if err := expect.Check(d.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale, which the HTTP layer answers with 412
		}
		if err := s.d.Store.DeleteDestination(ctx, d.Account, d.ID); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return audit.Change(ctx, p, audit.AuditTrailDestinationDelete, resource(d)) //nolint:wrapcheck // names the entry
	})
}

// Test sends a test event to the destination id of p's account, in any
// state, and answers why its collector did not take it, nil when it did.
func (s *Service) Test(ctx context.Context, p kernel.Principal, id kernel.ULID) (*Failure, error) {
	d, err := s.d.Store.Destination(ctx, p.AccountID, id, webhooks.NoLock)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	failed, err := s.try(ctx, p, d)
	if err != nil {
		return nil, err
	}
	return failed, s.d.Atomic(ctx, func(ctx context.Context) error {
		return audit.Change(ctx, p, audit.AuditTrailDestinationTest, resource(d)) //nolint:wrapcheck // names the entry
	})
}

// change runs write on the destination id under its lock, and writes and
// records what write changed.
func (s *Service) change(ctx context.Context, p kernel.Principal, id kernel.ULID, action string, write func(context.Context, *Destination) (bool, error)) (Destination, error) {
	var d Destination
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		var err error
		if d, err = s.d.Store.Destination(ctx, p.AccountID, id, webhooks.Update); err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		changed, err := write(ctx, &d)
		if err != nil || !changed {
			return err
		}
		d.Version++
		if err := s.d.Store.WriteDestination(ctx, d); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return audit.Change(ctx, p, action, resource(d)) //nolint:wrapcheck // names the entry
	})
	return d, err
}

func (s *Service) verify(ctx context.Context, p kernel.Principal, d Destination) error {
	failed, err := s.try(ctx, p, d)
	if err != nil {
		return err
	}
	if failed != nil {
		return &webhooks.Unverified{Why: failed.Error()}
	}
	return nil
}

func (s *Service) try(ctx context.Context, p kernel.Principal, d Destination) (*Failure, error) {
	e, err := audit.Draft(ctx, p, audit.AuditTrailDestinationTest, resource(d))
	if err != nil {
		return nil, err //nolint:wrapcheck // names the entry
	}
	e.Body, e.Operation = nil, ""
	sent, err := s.post(ctx, d, []shipping.Item{{ID: e.ID, At: e.CreatedAt, Entry: &e}}, true)
	if err != nil {
		return nil, err
	}
	if sent.failure == nil && sent.rejected > 0 {
		return &Failure{Status: sent.status, Message: sent.why, At: sent.at}, nil
	}
	return sent.failure, nil
}

func resource(d Destination) kernel.AuditResource {
	return audit.Described("", d.ID, map[string]string{"id": d.ID.String()})
}
