package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// Threshold is the percentage of the limit at which usage is reported.
//
// ref: report 19 § "Input documents"
const Threshold = 60

// Events appends the event in the transaction on its context.
type Events interface {
	Append(ctx context.Context, ev outbox.Event) (outbox.Event, error)
}

// Deps are the assessment's. A zero Limit turns it off.
type Deps struct {
	Samples    workersapi.AccountSamples
	Store      port.Assessments
	Events     Events
	Atomic     func(context.Context, func(context.Context) error) error
	Limit      int64
	Percentile int
	Now        func() time.Time
}

// Service assesses worker usage.
type Service struct{ d Deps }

// New constructs the assessment on d. Its clock defaults to the process
// clock.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

// Assess assesses every account that has samples this month. One account's
// failure leaves the others assessed, and is answered with theirs.
func (s *Service) Assess(ctx context.Context) error {
	if s.d.Limit == 0 {
		return nil
	}
	now := s.d.Now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	accounts, err := s.d.Samples.SampledAccounts(ctx, start, now)
	if err != nil {
		return fmt.Errorf("list the accounts with workers: %w", err)
	}
	var failed error
	for _, account := range accounts {
		if err := s.assess(ctx, account, start, now); err != nil {
			failed = errors.Join(failed, fmt.Errorf("assess the worker usage of account %s: %w", account, err))
		}
	}
	return failed
}

func (s *Service) assess(ctx context.Context, account kernel.AccountID, start, now time.Time) error {
	concurrency, err := s.d.Samples.BusyPercentile(ctx, account, s.d.Percentile, start, now)
	if err != nil {
		return err //nolint:wrapcheck // the workers domain names the read
	}
	today := now.Truncate(24 * time.Hour)
	return s.d.Atomic(ctx, func(ctx context.Context) error {
		previous, err := s.d.Store.Hold(ctx, account)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if !previous.Day.Before(today) {
			return nil
		}
		if previous.Day.Before(start) {
			previous = port.Assessment{}
		}
		current := port.Assessment{Day: today, Concurrency: concurrency, Over: concurrency*100 >= s.d.Limit*Threshold}
		if err := s.d.Store.Save(ctx, account, current); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if !current.Over || previous.Over {
			return nil
		}
		return s.raise(ctx, account, current, previous, start, now)
	})
}

func (s *Service) raise(ctx context.Context, account kernel.AccountID, current, previous port.Assessment, start, now time.Time) error {
	ratio := func(n int64) float64 { return float64(n) / float64(s.d.Limit) }
	doc, err := json.Marshal(eventsapi.WorkerUsage{
		Severity: "WARNING",
		Message: fmt.Sprintf("Worker usage has reached %.0f%% of the limit: %d of %d workers at the %dth percentile of this month.",
			100*ratio(current.Concurrency), current.Concurrency, s.d.Limit, s.d.Percentile),
		ContractedLimit: s.d.Limit, ContractedPercentile: int64(s.d.Percentile),
		ConcurrencyAtContractedPercentile: current.Concurrency, PreviousConcurrencyAtContractedPercentile: previous.Concurrency,
		LimitRatio: ratio(current.Concurrency), PreviousLimitRatio: ratio(previous.Concurrency),
		CycleStart: start.Unix(), CycleEnd: start.AddDate(0, 1, 0).Unix(),
	})
	if err != nil {
		return fmt.Errorf("encode the usage: %w", err)
	}
	_, err = s.d.Events.Append(ctx, outbox.Event{
		Account: account.ULID, Kind: eventsapi.WorkerUsageKind, SchemaVersion: eventsapi.WorkerUsageVersion,
		Space: account.String(), Subject: outbox.Subject{Kind: "account", ID: account.String()},
		Sequence: current.Day.Unix(), OccurredAt: now, Document: doc,
	})
	return err //nolint:wrapcheck // the outbox names the append
}
