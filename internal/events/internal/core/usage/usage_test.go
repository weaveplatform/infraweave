package usage_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/usage"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
)

var errStop = errors.New("stop")

type world struct {
	accounts []kernel.AccountID
	busy     int64
	now      time.Time
	from     time.Time
	kept     map[kernel.AccountID]port.Assessment
	raised   []outbox.Event
	fail     string
}

func (w *world) at(step string) error {
	if w.fail == step {
		return errStop
	}
	return nil
}

func (w *world) SampledAccounts(_ context.Context, from, _ time.Time) ([]kernel.AccountID, error) {
	w.from = from
	return w.accounts, w.at("accounts")
}

func (w *world) BusyPercentile(context.Context, kernel.AccountID, int, time.Time, time.Time) (int64, error) {
	return w.busy, w.at("busy")
}

func (w *world) Hold(_ context.Context, account kernel.AccountID) (port.Assessment, error) {
	return w.kept[account], w.at("hold")
}

func (w *world) Save(_ context.Context, account kernel.AccountID, a port.Assessment) error {
	w.kept[account] = a
	return w.at("save")
}

func (w *world) Append(_ context.Context, ev outbox.Event) (outbox.Event, error) {
	w.raised = append(w.raised, ev)
	return ev, w.at("append")
}

func (w *world) service(limit int64) *usage.Service {
	return usage.New(usage.Deps{
		Samples: w, Store: w, Events: w, Limit: limit, Percentile: 95, Now: func() time.Time { return w.now },
		Atomic: func(ctx context.Context, f func(context.Context) error) error { return f(ctx) },
	})
}

func newWorld() *world {
	return &world{accounts: []kernel.AccountID{kernel.NewAccountID()}, now: time.Date(2026, 12, 10, 7, 0, 0, 0, time.UTC), kept: map[kernel.AccountID]port.Assessment{}}
}

func TestUnitUsageIsRaisedOnceItReachesTheThreshold(t *testing.T) {
	w := newWorld()
	s := w.service(10)
	day := func(name string, now time.Time, busy int64, want int) {
		t.Helper()
		w.now, w.busy, w.raised = now, busy, nil
		if err := s.Assess(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(w.raised) != want {
			t.Errorf("%s: %d events, want %d", name, len(w.raised), want)
		}
	}
	at := w.now
	day("just under 60%", at, 5, 0)
	day("60% later that day, which has been assessed", at.Add(time.Hour), 6, 0)
	day("60% the next day", at.AddDate(0, 0, 1), 6, 1)
	var doc eventsapi.WorkerUsage
	if err := json.Unmarshal(w.raised[0].Document, &doc); err != nil {
		t.Fatal(err)
	}
	if want := (eventsapi.WorkerUsage{
		Severity: "WARNING", Message: "Worker usage has reached 60% of the limit: 6 of 10 workers at the 95th percentile of this month.",
		ContractedLimit: 10, ContractedPercentile: 95, ConcurrencyAtContractedPercentile: 6, PreviousConcurrencyAtContractedPercentile: 5,
		LimitRatio: 0.6, PreviousLimitRatio: 0.5,
		CycleStart: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Unix(), CycleEnd: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).Unix(),
	}); doc != want {
		t.Errorf("document %+v\nwant %+v", doc, want)
	}
	kinds := outbox.NewKinds()
	if err := kinds.Register(eventsapi.WorkerUsageKind, eventsapi.WorkerUsageVersion, eventsapi.WorkerUsageSchema); err != nil {
		t.Fatal(err)
	}
	if err := kinds.Validate(eventsapi.WorkerUsageKind, eventsapi.WorkerUsageVersion, w.raised[0].Document); err != nil {
		t.Error(err)
	}
	day("a second day above it", at.AddDate(0, 0, 2), 9, 0)
	day("above it again after a day below", at.AddDate(0, 0, 3), 5, 0)
	day("which counts as a new crossing", at.AddDate(0, 0, 4), 7, 1)
	day("a new month above it", time.Date(2027, 1, 2, 7, 0, 0, 0, time.UTC), 8, 1)
	if !w.from.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("the new month is assessed from %s", w.from)
	}
	if err := json.Unmarshal(w.raised[0].Document, &doc); err != nil || doc.PreviousConcurrencyAtContractedPercentile != 0 {
		t.Errorf("a new month starts from %d, %v", doc.PreviousConcurrencyAtContractedPercentile, err)
	}
}

func TestUnitWithoutALimitNothingIsAssessed(t *testing.T) {
	w := newWorld()
	w.busy, w.fail = 1000, "accounts"
	if err := w.service(0).Assess(t.Context()); err != nil || len(w.raised) != 0 {
		t.Errorf("%v, raised %d", err, len(w.raised))
	}
}

func TestUnitAssessmentFailuresAreAnswered(t *testing.T) {
	for _, step := range []string{"accounts", "busy", "hold", "save", "append"} {
		w := newWorld()
		w.busy, w.fail = 10, step
		if err := w.service(10).Assess(t.Context()); !errors.Is(err, errStop) {
			t.Errorf("%s: %v", step, err)
		}
	}
}
