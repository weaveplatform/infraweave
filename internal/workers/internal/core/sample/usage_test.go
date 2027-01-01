package sample_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/workers/internal/core/sample"
)

func december(day int) time.Time { return time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC) }

// TestUnitWorkerConcurrency has 2 workers for the whole of 1 December and 10
// for the first 6 hours of the 2nd, with nothing sampled after it, and reads
// the month on the afternoon of the 3rd.
func TestUnitWorkerConcurrency(t *testing.T) {
	st := &store{registered: []sample.Registered{
		{Day: december(1), Workers: 2, Minutes: 1440},
		{Day: december(2), Workers: 10, Minutes: 360},
		{Day: december(3), Workers: 99, Minutes: 60},
	}}
	s := sample.New(sample.Deps{Store: st, Now: func() time.Time { return december(3).Add(15 * time.Hour) }})
	acct, cycle := kernel.NewAccountID(), sample.Cycle{Start: december(1), End: december(1).AddDate(0, 1, 0)}

	// Of the 2,880 closed minutes 1,080 had no worker, 1,440 had 2 and 360
	// had 10: percentiles to 37.5 are 0, and to 87.5 are 2.
	got, err := s.Percentiles(t.Context(), acct, cycle, []int32{95, 37, 38, 87, 88, 0, 100})
	if want := []int64{10, 0, 2, 2, 10, 0, 10}; err != nil || !slices.Equal(got, want) {
		t.Errorf("percentiles = %v, %v, want %v", got, err, want)
	}

	days, err := s.Daily(t.Context(), acct, cycle, []int32{50, 100})
	if err != nil || len(days) != 2 {
		t.Fatalf("the closed days = %v, %v, want two", days, err)
	}
	if d := days[0]; !d.Day.Equal(december(1)) || d.Max != 2 || !slices.Equal(d.Percentiles, []int64{2, 2}) {
		t.Errorf("1 December = %+v", d)
	}
	if d := days[1]; d.Max != 10 || !slices.Equal(d.Percentiles, []int64{2, 10}) {
		t.Errorf("2 December = %+v", d)
	}

	november := sample.Cycle{CyclesAgo: 1, Start: december(1).AddDate(0, -1, 0), End: december(1)}
	if days, err := s.Daily(t.Context(), acct, november, nil); err != nil || len(days) != 30 || days[29].Max != 0 {
		t.Errorf("a past cycle without samples = %d days, %v, want 30 at zero", len(days), err)
	}

	for _, fail := range []string{"Registered", "MostRegistered", "RegisteredByPool"} {
		st.fail = fail
		_, percentiles := s.Percentiles(t.Context(), acct, cycle, nil)
		_, daily := s.Daily(t.Context(), acct, cycle, nil)
		_, most := s.MostRegistered(t.Context(), acct, december(1), december(2))
		_, pools := s.RegisteredByPool(t.Context(), acct, december(1), december(2))
		if !errors.Is(errors.Join(percentiles, daily, most, pools), errInjected) {
			t.Errorf("a failing %s was not answered", fail)
		}
	}

	first := sample.New(sample.Deps{Store: &store{}, Now: func() time.Time { return december(1).Add(time.Hour) }})
	if got, err := first.Percentiles(t.Context(), acct, cycle, []int32{100}); err != nil || got[0] != 0 {
		t.Errorf("a cycle's first day = %v, %v, want 0", got, err)
	}
}
