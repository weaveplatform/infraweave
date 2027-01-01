package usage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/usage"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// stored answers the time runs spent, and keeps the window it was read over.
type stored struct {
	spent    []usage.Spent
	runs     []usage.RunSpent
	from, to time.Time
	reads    int
	err      error
}

func (s *stored) Spent(_ context.Context, _ kernel.AccountID, from, to time.Time) ([]usage.Spent, error) {
	s.from, s.to, s.reads = from, to, s.reads+1
	return s.spent, s.err
}

func (s *stored) RunsSpent(_ context.Context, _ kernel.AccountID, from, to time.Time) ([]usage.RunSpent, error) {
	var out []usage.RunSpent
	for _, r := range s.runs {
		if !r.At.Before(from) && r.At.Before(to) {
			out = append(out, r)
		}
	}
	return out, s.err
}

// others answers for every other domain, err for the read fail names.
type others struct {
	stacksapi.Stacks
	fail  string
	names map[kernel.ULID]string
}

func (o *others) errOf(read string) error {
	if o.fail == read {
		return kernel.ErrUnavailable
	}
	return nil
}

func (o *others) ByIDs(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID]stacksapi.Stack, error) {
	return map[kernel.ULID]stacksapi.Stack{ids[0]: {Name: "Infra", Slug: "infra"}}, o.errOf("stacks")
}

func (o *others) PoolMetadata(_ context.Context, _ kernel.AccountID, id kernel.ULID) (workersapi.PoolMetadata, error) {
	if name, ok := o.names[id]; ok {
		return workersapi.PoolMetadata{Name: name}, o.errOf("pools")
	}
	return workersapi.PoolMetadata{}, workersapi.ErrNoPool
}

func (o *others) MostRegistered(context.Context, kernel.AccountID, time.Time, time.Time) (int64, error) {
	return 4, o.errOf("most")
}

func (o *others) RegisteredByPool(_ context.Context, _ kernel.AccountID, from, _ time.Time) ([]workersapi.PoolWorkers, error) {
	return []workersapi.PoolWorkers{{At: from, Pool: "builders", Workers: 4}}, o.errOf("registered")
}

func (o *others) SeatsInUse(context.Context, kernel.OrganizationID, kernel.AccountID) (int64, error) {
	return 2, o.errOf("seats")
}

func (o *others) LoginsSince(_ context.Context, _ kernel.AccountID, since time.Time) ([]accessapi.AccountLogin, error) {
	return []accessapi.AccountLogin{{Username: "alice", At: since}}, o.errOf("logins")
}

func (o *others) Quota(context.Context, kernel.OrganizationID, kernel.AccountID, string) (featuresapi.Quota, error) {
	n := int64(5)
	return featuresapi.Quota{Value: &n}, o.errOf("quota")
}

func reporting(store *stored, o *others) *usage.Service {
	return usage.New(usage.Deps{Store: store, Stacks: o, Pools: o, Workers: o, Seats: o, Quotas: o, Now: now})
}

var (
	today = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	now   = func() time.Time { return today.Add(15 * time.Hour) }
)

func day(back int) time.Time { return today.AddDate(0, 0, -back) }

// TestUnitRunMinutes has a run on a public worker plan for 90 s and a run on
// a private worker apply for 30 s, each after it waited in the queue.
func TestUnitRunMinutes(t *testing.T) {
	store := &stored{spent: []usage.Spent{
		{Day: day(2), Type: kernel.RunTypeTracked, State: kernel.RunStateApplying, Private: true, For: 30 * time.Second},
		{Day: day(2), Type: kernel.RunTypeProposed, State: kernel.RunStatePlanning, For: 90 * time.Second},
		{Day: day(2), Type: kernel.RunTypeProposed, State: kernel.RunStateQueued, For: 10 * time.Minute},
		{Day: day(1), Type: kernel.RunTypeTracked, State: kernel.RunStateQueued, Private: true, For: 6 * time.Minute},
	}}
	s := usage.New(usage.Deps{Store: store, Now: now})
	got, err := s.RunMinutes(t.Context(), kernel.NewAccountID(), day(3), today.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	if got.Public != 1.5 || got.Private != 0.5 {
		t.Errorf("totals = %v public, %v private, want 1.5 and 0.5", got.Public, got.Private)
	}
	if !got.From.Equal(day(3)) || !got.To.Equal(today) || !store.to.Equal(today) {
		t.Errorf("window = %s to %s, want it to end at the start of today", got.From, got.To)
	}
	types := []usage.ByType{
		{Day: day(2), Type: kernel.RunTypeProposed, Minutes: 11.5},
		{Day: day(2), Type: kernel.RunTypeTracked, Minutes: 0.5},
		{Day: day(1), Type: kernel.RunTypeTracked, Minutes: 6},
	}
	if len(got.Types) != len(types) {
		t.Fatalf("by type = %v, want %v", got.Types, types)
	}
	for i, want := range types {
		if got.Types[i] != want {
			t.Errorf("by type %d = %v, want %v", i, got.Types[i], want)
		}
	}
	states := []usage.ByState{
		{Day: day(2), State: kernel.RunStateApplying, Minutes: 0.5},
		{Day: day(2), State: kernel.RunStatePlanning, Minutes: 1.5},
		{Day: day(2), State: kernel.RunStateQueued, Minutes: 10},
		{Day: day(1), State: kernel.RunStateQueued, Minutes: 6},
	}
	if len(got.States) != len(states) {
		t.Fatalf("by state = %v, want %v", got.States, states)
	}
	for i, want := range states {
		if got.States[i] != want {
			t.Errorf("by state %d = %v, want %v", i, got.States[i], want)
		}
	}
}

func TestUnitRunMinutesWindow(t *testing.T) {
	for name, c := range map[string]struct {
		from, to time.Time
		want     string
	}{
		"a start past midnight": {day(3).Add(time.Hour), day(1), "startTime and endTime must be midnight UTC, i.e. whole multiples of 86400"},
		"an end past midnight":  {day(3), day(1).Add(time.Second), "startTime and endTime must be midnight UTC, i.e. whole multiples of 86400"},
		"63 days":               {day(64), day(1), "the window may span at most 62 days"},
		"an end at the start":   {day(1), day(1), "endTime must be after startTime"},
		"an end before it":      {day(1), day(2), "endTime must be after startTime"},
	} {
		t.Run(name, func(t *testing.T) {
			s := usage.New(usage.Deps{Store: &stored{}, Now: now})
			_, err := s.RunMinutes(t.Context(), kernel.NewAccountID(), c.from, c.to)
			var w *usage.WindowError
			if !errors.As(err, &w) || w.Error() != c.want {
				t.Errorf("error = %v, want %q", err, c.want)
			}
		})
	}

	t.Run("62 days", func(t *testing.T) {
		s := usage.New(usage.Deps{Store: &stored{}, Now: now})
		if _, err := s.RunMinutes(t.Context(), kernel.NewAccountID(), day(62), today); err != nil {
			t.Error(err)
		}
	})

	t.Run("wholly ahead", func(t *testing.T) {
		store := &stored{spent: []usage.Spent{{Day: today}}}
		s := usage.New(usage.Deps{Store: store, Now: now})
		got, err := s.RunMinutes(t.Context(), kernel.NewAccountID(), day(-2), day(-4))
		if err != nil || store.reads != 0 || !got.From.Equal(got.To) || len(got.Types) != 0 {
			t.Errorf("a future window = %+v, %v after %d reads, want an empty one unread", got, err, store.reads)
		}
	})
}

func TestUnitTrailing(t *testing.T) {
	store := &stored{spent: []usage.Spent{{Day: day(1), State: kernel.RunStatePlanning, For: time.Minute}}}
	s := usage.New(usage.Deps{Store: store, Now: now})
	got, err := s.Trailing(t.Context(), kernel.NewAccountID())
	if err != nil || got.Public != 1 || !store.from.Equal(day(30)) || !store.to.Equal(today) {
		t.Errorf("the trailing usage = %+v, %v over %s to %s", got, err, store.from, store.to)
	}

	store.err = kernel.ErrUnavailable
	if _, err := s.Trailing(t.Context(), kernel.NewAccountID()); !errors.Is(err, store.err) {
		t.Errorf("error = %v, want the store's", err)
	}
}

func TestUnitAccountUsage(t *testing.T) {
	store := &stored{spent: []usage.Spent{
		{Day: day(1), State: kernel.RunStatePlanning, For: 61 * time.Second},
		{Day: day(1), State: kernel.RunStateApplying, Private: true, For: 30 * time.Second},
	}}
	o := &others{}
	got, err := reporting(store, o).Account(t.Context(), kernel.NewOrganizationID(), kernel.NewAccountID())
	if err != nil || got.Minutes != 2 || got.PublicMinutes != 2 || got.PrivateMinutes != 1 || got.Workers != 4 ||
		got.Seats != 2 || *got.SeatLimit != 5 || len(got.Logins) != 1 || !got.Logins[0].At.Equal(day(30)) {
		t.Errorf("the account's usage = %+v, %v", got, err)
	}
	for _, o.fail = range []string{"most", "seats", "logins", "quota"} {
		if _, err := reporting(store, o).Account(t.Context(), kernel.NewOrganizationID(), kernel.NewAccountID()); !errors.Is(err, kernel.ErrUnavailable) {
			t.Errorf("with a failing read of %s the error = %v", o.fail, err)
		}
	}
	store.err = kernel.ErrUnavailable
	if _, err := reporting(store, &others{}).Figures(t.Context(), kernel.NewAccountID()); !errors.Is(err, store.err) {
		t.Errorf("error = %v, want the store's", err)
	}
}

// TestUnitUsageExport exports a stack's run that crosses midnight on a named
// pool, and a module's on a pool that is gone.
func TestUnitUsageExport(t *testing.T) {
	stack, module, crossing, tested := kernel.NewULID(), kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	named, gone := kernel.NewULID(), kernel.NewULID()
	late := day(1).Add(-time.Minute)
	store := &stored{runs: []usage.RunSpent{
		{Run: crossing, State: kernel.RunStatePlanning, At: late, For: time.Minute, Stack: &stack, Pool: &named},
		{Run: crossing, State: kernel.RunStatePerforming, At: late, Stack: &stack, Pool: &named},
		{Run: crossing, State: kernel.RunStateApplying, At: day(1), For: 2 * time.Minute, Stack: &stack, Pool: &named},
		{Run: crossing, State: kernel.RunStateDestroying, At: day(1), For: 3 * time.Minute, Stack: &stack, Pool: &named},
		{Run: tested, State: kernel.RunStatePlanning, At: day(1), For: time.Minute, Module: &module, Name: "Network", Slug: "network", Pool: &gone},
	}}
	o := &others{names: map[kernel.ULID]string{named: "builders"}}
	export := func(byState bool) ([]usage.RunRow, error) {
		var out []usage.RunRow
		err := reporting(store, o).Runs(t.Context(), kernel.NewAccountID(), day(2), today, byState, func(rows []usage.RunRow) error {
			out = append(out, rows...)
			return nil
		})
		return out, err
	}
	states, err := export(true)
	if err != nil || len(states) != 4 || states[0].State != kernel.RunStatePlanning || states[0].StackName != "Infra" ||
		!states[0].IsStack || states[0].PoolName != "builders" || states[0].Public {
		t.Errorf("by state = %+v, %v, want four rows without the empty one", states, err)
	}
	if r := states[3]; r.Stack != module || r.IsStack || r.StackSlug != "network" || r.PoolName != "" || *r.Pool != gone {
		t.Errorf("the module's row = %+v", r)
	}
	types, err := export(false)
	if err != nil || len(types) != 3 || types[0].Minutes != 1 || types[1].Minutes != 5 || types[1].State != "" {
		t.Errorf("by type = %+v, %v, want the crossing run on each of its days", types, err)
	}

	var workers []workersapi.PoolWorkers
	collect := func(rows []workersapi.PoolWorkers) error { workers = append(workers, rows...); return nil }
	s := reporting(store, o)
	if err := s.Workers(t.Context(), kernel.NewAccountID(), day(2), today, collect); err != nil || len(workers) != 2 {
		t.Errorf("the workers of two days = %+v, %v", workers, err)
	}

	for _, o.fail = range []string{"stacks", "pools"} {
		if _, err := export(true); !errors.Is(err, kernel.ErrUnavailable) {
			t.Errorf("with a failing read of %s the error = %v", o.fail, err)
		}
	}
	o.fail = "registered"
	if err := s.Workers(t.Context(), kernel.NewAccountID(), day(2), today, collect); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("error = %v, want the workers domain's", err)
	}
	store.err = kernel.ErrUnavailable
	if _, err := export(true); !errors.Is(err, store.err) {
		t.Errorf("error = %v, want the store's", err)
	}
}

func TestUnitExportWindow(t *testing.T) {
	s := usage.New(usage.Deps{Now: now})
	since, until := day(10), day(5)
	for name, c := range map[string]struct {
		since, until *time.Time
		from, to     time.Time
	}{
		"neither": {nil, nil, day(30), today},
		"since":   {&since, nil, day(10), today},
		"until":   {nil, &until, day(35), day(5)},
		"both":    {&since, &until, day(10), day(5)},
	} {
		from, to, err := s.Window(c.since, c.until)
		if err != nil || !from.Equal(c.from) || !to.Equal(c.to) {
			t.Errorf("%s: %s to %s, %v, want %s to %s", name, from, to, err, c.from, c.to)
		}
	}
}
