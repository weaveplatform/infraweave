package usage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

const (
	// Day is the unit every window is a whole number of.
	Day = 24 * time.Hour
	// MaxDays is the longest window a caller may name.
	MaxDays = 62
	// TrailingDays is the window of the figures that take none.
	TrailingDays = 30
)

// WindowError refuses a window.
type WindowError struct{ msg string }

func (e *WindowError) Error() string { return e.msg }

// ref: Spacelift as observed, 2027-01-01 (C280): the texts of the first two
var (
	errMidnight = &WindowError{"startTime and endTime must be midnight UTC, i.e. whole multiples of 86400"}
	errTooLong  = &WindowError{"the window may span at most 62 days"}
	errBackward = &WindowError{"endTime must be after startTime"}
)

// Spent is the time an account's runs of one type and kind of worker spent in
// a state they entered on Day.
type Spent struct {
	Day     time.Time
	Type    kernel.RunType
	State   kernel.RunState
	Private bool
	For     time.Duration
}

// RunSpent is the time one run spent in a state it entered At. Pool is nil on
// a public worker. Exactly one of Stack and Module is set, and Name and Slug
// are the module's.
type RunSpent struct {
	Run        kernel.ULID
	Type       kernel.RunType
	State      kernel.RunState
	At         time.Time
	For        time.Duration
	Pool       *kernel.ULID
	Stack      *kernel.ULID
	Module     *kernel.ULID
	Name, Slug string
}

// Store reads the transitions of acct's runs entered from from up to, not
// including, to, and not their run's last.
type Store interface {
	// Spent sums them by day, type, state and kind of worker.
	Spent(ctx context.Context, acct kernel.AccountID, from, to time.Time) ([]Spent, error)
	// RunsSpent lists them, oldest first.
	RunsSpent(ctx context.Context, acct kernel.AccountID, from, to time.Time) ([]RunSpent, error)
}

// Quotas reads an account's effective limits.
type Quotas interface {
	Quota(ctx context.Context, org kernel.OrganizationID, acct kernel.AccountID, limit string) (featuresapi.Quota, error)
}

// Deps are the service's. Now is time.Now when nil.
type Deps struct {
	Store   Store
	Stacks  stacksapi.Stacks
	Pools   workersapi.PoolMetadataReader
	Workers workersapi.AccountWorkers
	Seats   accessapi.AccountSeats
	Quotas  Quotas
	Now     func() time.Time
}

// Service reports usage.
type Service struct{ d Deps }

// New returns the service on d.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

// ByType is the minutes the runs of a type spent on a day.
type ByType struct {
	Day     time.Time
	Type    kernel.RunType
	Minutes float64
}

// ByState is the minutes runs spent in a state on a day.
type ByState struct {
	Day     time.Time
	State   kernel.RunState
	Minutes float64
}

// Minutes are an account's run minutes from From up to, not including, To.
// Types and States have no entry for a day without any, and are in order of
// day, then name.
type Minutes struct {
	From, To        time.Time
	Types           []ByType
	States          []ByState
	Public, Private float64
}

// window is from and to with to moved back to the start of today. A window
// wholly ahead is empty, at from.
func (s *Service) window(from, to time.Time) (time.Time, time.Time, error) {
	switch {
	case from.Unix()%86400 != 0 || to.Unix()%86400 != 0:
		return from, to, errMidnight
	case !to.After(from):
		return from, to, errBackward
	case to.Sub(from) > MaxDays*Day:
		return from, to, errTooLong
	}
	if today := s.today(); to.After(today) {
		to = today
	}
	if to.Before(from) {
		to = from
	}
	return from.UTC(), to.UTC(), nil
}

func (s *Service) today() time.Time { return s.d.Now().UTC().Truncate(Day) }

// trailing is the window of the figures that take none.
func (s *Service) trailing() (time.Time, time.Time) {
	to := s.today()
	return to.AddDate(0, 0, -TrailingDays), to
}

// RunMinutes is acct's run minutes from from up to, not including, to.
func (s *Service) RunMinutes(ctx context.Context, acct kernel.AccountID, from, to time.Time) (Minutes, error) {
	from, to, err := s.window(from, to)
	if err != nil {
		return Minutes{}, err
	}
	return s.minutes(ctx, acct, from, to)
}

// Trailing is acct's run minutes of the 30 days before today.
func (s *Service) Trailing(ctx context.Context, acct kernel.AccountID) (Minutes, error) {
	from, to := s.trailing()
	return s.minutes(ctx, acct, from, to)
}

func (s *Service) minutes(ctx context.Context, acct kernel.AccountID, from, to time.Time) (Minutes, error) {
	out := Minutes{From: from, To: to}
	if !from.Before(to) {
		return out, nil
	}
	spent, err := s.d.Store.Spent(ctx, acct, from, to)
	if err != nil {
		return out, err //nolint:wrapcheck // the store names the read
	}
	type key struct {
		day  int64
		name string
	}
	order := func(a, b key) int { return cmp.Or(cmp.Compare(a.day, b.day), cmp.Compare(a.name, b.name)) }
	types, states := map[key]time.Duration{}, map[key]time.Duration{}
	var public, private time.Duration
	for _, v := range spent {
		types[key{v.Day.Unix(), string(v.Type)}] += v.For
		states[key{v.Day.Unix(), string(v.State)}] += v.For
		switch {
		case !v.State.OnWorker():
		case v.Private:
			private += v.For
		default:
			public += v.For
		}
	}
	for _, k := range slices.SortedFunc(maps.Keys(types), order) {
		out.Types = append(out.Types, ByType{time.Unix(k.day, 0).UTC(), kernel.RunType(k.name), types[k].Minutes()})
	}
	for _, k := range slices.SortedFunc(maps.Keys(states), order) {
		out.States = append(out.States, ByState{time.Unix(k.day, 0).UTC(), kernel.RunState(k.name), states[k].Minutes()})
	}
	out.Public, out.Private = public.Minutes(), private.Minutes()
	return out, nil
}

// Account is what an account used over the 30 days before today. The minutes
// are rounded up, and SeatLimit is nil without one.
type Account struct {
	Minutes, PublicMinutes, PrivateMinutes int64
	Workers, Seats                         int64
	SeatLimit                              *int64
	Logins                                 []accessapi.AccountLogin
}

// Account is what acct, of org, used.
func (s *Service) Account(ctx context.Context, org kernel.OrganizationID, acct kernel.AccountID) (Account, error) {
	f, err := s.Figures(ctx, acct)
	if err != nil {
		return Account{}, err
	}
	out := Account{
		Minutes: up(f.PublicMinutes + f.PrivateMinutes), PublicMinutes: up(f.PublicMinutes),
		PrivateMinutes: up(f.PrivateMinutes), Workers: f.PrivateWorkers,
	}
	if out.Seats, err = s.d.Seats.SeatsInUse(ctx, org, acct); err != nil {
		return out, err //nolint:wrapcheck // the access domain names the read
	}
	from, _ := s.trailing()
	if out.Logins, err = s.d.Seats.LoginsSince(ctx, acct, from); err != nil {
		return out, err //nolint:wrapcheck // the access domain names the read
	}
	q, err := s.d.Quotas.Quota(ctx, org, acct, featuresapi.Seats)
	if err != nil {
		return out, err //nolint:wrapcheck // the features domain names the read
	}
	out.SeatLimit = q.Value
	return out, nil
}

func up(minutes float64) int64 { return int64(math.Ceil(minutes)) }

// Figures implements accessapi.UsageFigures.
func (s *Service) Figures(ctx context.Context, acct kernel.AccountID) (accessapi.AccountFigures, error) {
	m, err := s.Trailing(ctx, acct)
	if err != nil {
		return accessapi.AccountFigures{}, err
	}
	workers, err := s.d.Workers.MostRegistered(ctx, acct, m.From, m.To)
	if err != nil {
		return accessapi.AccountFigures{}, err //nolint:wrapcheck // the workers domain names the read
	}
	return accessapi.AccountFigures{
		From: m.From, To: m.To, PublicMinutes: m.Public, PrivateMinutes: m.Private, PrivateWorkers: workers,
	}, nil
}

var _ accessapi.UsageFigures = (*Service)(nil)

// Window is the export's window: the caller's, under RunMinutes' rules, or
// the trailing 30 days where the caller leaves an end out.
func (s *Service) Window(from, to *time.Time) (time.Time, time.Time, error) {
	start, end := s.trailing()
	if to != nil {
		end = *to
		start = end.AddDate(0, 0, -TrailingDays)
	}
	if from != nil {
		start = *from
	}
	return s.window(start, end)
}

// RunRow is a line of the run minutes export. State is empty in an export by
// type.
type RunRow struct {
	At                   time.Time
	Minutes              float64
	Public, IsStack      bool
	State                kernel.RunState
	Type                 kernel.RunType
	Run, Stack           kernel.ULID
	StackName, StackSlug string
	PoolName             string
	Pool                 *kernel.ULID
}

// days calls f with each day from from up to, not including, to, so that a
// long export never holds more than a day's rows.
func days(from, to time.Time, f func(from, to time.Time) error) error {
	for day := from; day.Before(to); day = day.Add(Day) {
		if err := f(day, day.Add(Day)); err != nil {
			return err
		}
	}
	return nil
}

// Runs calls write with the rows of acct's run minutes of each day in the
// window: one for each state a run entered with byState, and otherwise one
// for each run that entered any, at the first. No row has zero minutes.
func (s *Service) Runs(ctx context.Context, acct kernel.AccountID, from, to time.Time, byState bool, write func([]RunRow) error) error {
	pools := map[kernel.ULID]string{}
	return days(from, to, func(from, to time.Time) error {
		spent, err := s.d.Store.RunsSpent(ctx, acct, from, to)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if !byState {
			spent = byRun(spent)
		}
		rows, err := s.rows(ctx, acct, spent, pools)
		if err != nil {
			return err
		}
		return write(rows)
	})
}

// byRun adds up each run's states, at its first.
func byRun(spent []RunSpent) []RunSpent {
	at := map[kernel.ULID]int{}
	var out []RunSpent
	for _, v := range spent {
		i, ok := at[v.Run]
		if !ok {
			v.State = ""
			at[v.Run] = len(out)
			out = append(out, v)
			continue
		}
		out[i].For += v.For
	}
	return out
}

func (s *Service) rows(ctx context.Context, acct kernel.AccountID, spent []RunSpent, pools map[kernel.ULID]string) ([]RunRow, error) {
	ids := map[kernel.ULID]bool{}
	for _, v := range spent {
		if v.Stack != nil {
			ids[*v.Stack] = true
		}
	}
	var stacks map[kernel.ULID]stacksapi.Stack
	if len(ids) > 0 {
		var err error
		if stacks, err = s.d.Stacks.ByIDs(ctx, acct, slices.Collect(maps.Keys(ids))); err != nil {
			return nil, err //nolint:wrapcheck // the stacks domain names the read
		}
	}
	out := make([]RunRow, 0, len(spent))
	for _, v := range spent {
		if v.For <= 0 {
			continue
		}
		r := RunRow{
			At: v.At, Minutes: v.For.Minutes(), Public: v.Pool == nil, IsStack: v.Stack != nil,
			State: v.State, Type: v.Type, Run: v.Run, StackName: v.Name, StackSlug: v.Slug, Pool: v.Pool,
		}
		if v.Stack != nil {
			st := stacks[*v.Stack]
			r.Stack, r.StackName, r.StackSlug = *v.Stack, st.Name, st.Slug
		} else if v.Module != nil {
			r.Stack = *v.Module
		}
		if v.Pool != nil {
			name, err := s.pool(ctx, acct, *v.Pool, pools)
			if err != nil {
				return nil, err
			}
			r.PoolName = name
		}
		out = append(out, r)
	}
	return out, nil
}

// pool is the name of acct's pool id, empty for a deleted one.
func (s *Service) pool(ctx context.Context, acct kernel.AccountID, id kernel.ULID, seen map[kernel.ULID]string) (string, error) {
	if name, ok := seen[id]; ok {
		return name, nil
	}
	p, err := s.d.Pools.PoolMetadata(ctx, acct, id)
	if err != nil && !errors.Is(err, workersapi.ErrNoPool) {
		return "", fmt.Errorf("runs: name the worker pool %s: %w", id, err)
	}
	seen[id] = p.Name
	return p.Name, nil
}

// Workers calls write with each private pool's registered workers in each
// minute of the window that it had any.
func (s *Service) Workers(ctx context.Context, acct kernel.AccountID, from, to time.Time, write func([]workersapi.PoolWorkers) error) error {
	return days(from, to, func(from, to time.Time) error {
		rows, err := s.d.Workers.RegisteredByPool(ctx, acct, from, to)
		if err != nil {
			return err //nolint:wrapcheck // the workers domain names the read
		}
		return write(rows)
	})
}
