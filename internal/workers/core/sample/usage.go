package sample

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Registered is how many minutes of Day an account's pools had Workers
// registered together.
type Registered struct {
	Day              time.Time
	Workers, Minutes int64
}

// DayUsage is a closed day of a cycle: the most workers registered together
// in one of its minutes, and the number at each percentile asked for over the
// cycle's minutes up to the day's end.
type DayUsage struct {
	Day         time.Time
	Max         int64
	Percentiles []int64
}

// histogram counts minutes by how many workers were registered in them.
type histogram map[int64]int64

// at is the number of workers at percentile p of minutes, as PostgreSQL's
// percentile_disc reads one. The minutes h does not count had no worker.
func (h histogram) at(p, minutes int64) int64 {
	var sampled int64
	for _, n := range h {
		sampled += n
	}
	below := minutes - sampled
	for _, workers := range slices.Sorted(maps.Keys(h)) {
		if below > 0 && below*100 >= p*minutes {
			return 0
		}
		below += h[workers]
		if below*100 >= p*minutes {
			return workers
		}
	}
	return 0
}

// closed is the end of c's days that have closed, which a figure stops at so
// that it does not change once read.
func (s *Service) closed(c Cycle) time.Time {
	today := s.now().UTC().Truncate(24 * time.Hour)
	if today.Before(c.End) {
		return today
	}
	return c.End
}

// Percentiles is how many workers acct's pools had registered together at
// each of percentiles of c's closed minutes, in their order.
func (s *Service) Percentiles(ctx context.Context, acct kernel.AccountID, c Cycle, percentiles []int32) ([]int64, error) {
	end := s.closed(c)
	read, err := s.store.Registered(ctx, acct, c.Start, end)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	h := histogram{}
	for _, r := range read {
		h[r.Workers] += r.Minutes
	}
	return h.all(percentiles, c.Start, end), nil
}

func (h histogram) all(percentiles []int32, from, to time.Time) []int64 {
	out := make([]int64, len(percentiles))
	for i, p := range percentiles {
		out[i] = h.at(int64(p), int64(to.Sub(from)/time.Minute))
	}
	return out
}

// Daily is acct's usage on each of c's closed days, oldest first.
func (s *Service) Daily(ctx context.Context, acct kernel.AccountID, c Cycle, percentiles []int32) ([]DayUsage, error) {
	end := s.closed(c)
	read, err := s.store.Registered(ctx, acct, c.Start, end)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := []DayUsage{}
	h := histogram{}
	for day := c.Start; day.Before(end); day = day.AddDate(0, 0, 1) {
		u := DayUsage{Day: day}
		for len(read) > 0 && read[0].Day.Equal(day) {
			h[read[0].Workers] += read[0].Minutes
			u.Max = max(u.Max, read[0].Workers)
			read = read[1:]
		}
		u.Percentiles = h.all(percentiles, c.Start, day.AddDate(0, 0, 1))
		out = append(out, u)
	}
	return out, nil
}
