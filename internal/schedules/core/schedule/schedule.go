package schedule

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Kind is what a schedule does when it fires: a tracked run, a task or
// the stack's deletion.
type Kind string

// The kinds of schedule, as the stacks domain's view names them.
const (
	Run    Kind = stacksapi.ScheduleRun
	Task   Kind = stacksapi.ScheduleTask
	Delete Kind = stacksapi.ScheduleDelete
)

// UTC is the timezone of a cron schedule that names none.
const UTC = "UTC"

// Schedule is one of a stack's scheduled runs, tasks and deletes. A run
// or a task fires on Cron, a list of cron expressions read in Timezone,
// or once at Timestamp; a delete fires once at Timestamp. Name is a run's
// name, empty when it has none; Command a task's command; RuntimeConfig
// a run's custom runtime configuration as runsapi.CheckedRuntimeConfig
// stores it, nil when it sets none, with its variables' values in
// Environment, which the store seals; and DeleteResources whether a delete
// destroys the stack's resources first. NextFire is the next time it
// fires, nil once a timestamp has fired, and FiredAt the latest fire time
// a fire job acted on, nil until one did and again after each write.
// Version counts its writes.
type Schedule struct {
	Account         kernel.AccountID
	ID              kernel.ULID
	Stack           kernel.ULID
	Kind            Kind
	Name            string
	Command         string
	Cron            []string
	Timezone        string
	Timestamp       *time.Time
	NextFire        *time.Time
	FiredAt         *time.Time
	DeleteResources bool
	RuntimeConfig   json.RawMessage
	Environment     []runsapi.Variable
	CreatedAt       time.Time
	UpdatedAt       time.Time
	Version         int64
}

// Input is a schedule's fields as a create or a replace names them. Cron
// is nil when the input names no cron expressions; Timezone and Timestamp
// are nil when it names none. RuntimeConfig is a run's custom runtime
// configuration as the API's RuntimeConfigInput in JSON, nil when it sets
// none. KeepRuntimeConfig keeps the configuration the schedule has, for a
// patch that does not name one.
type Input struct {
	Name              string
	Command           string
	Cron              []string
	Timezone          *string
	Timestamp         *int64
	DeleteResources   bool
	RuntimeConfig     json.RawMessage
	KeepRuntimeConfig bool
}

const invalidDetail = "The schedule is refused."

// timing checks in's cron expressions, timezone and timestamp for a
// schedule of kind and answers them as a schedule holds them, with the
// next time after now it fires. A run or a task takes either cron
// expressions, in an IANA timezone that is UTC when absent, or one
// timestamp, never both nor neither, and a timezone only beside cron
// expressions; a delete takes a timestamp alone. A timestamp already past
// is kept, and fires at the ticker's next pass.
//
// ref: decision 0022 § "Input strictness (PD-09): a rule per input"
// ref: decision 0011 § "Scheduling and cron"
func timing(kind Kind, in Input, now time.Time) (Schedule, error) {
	var errs []kernel.FieldError
	var out Schedule
	if kind == Delete {
		if in.Cron != nil {
			errs = append(errs, kernel.FieldError{
				Pointer: "/cronSchedule", Reason: kernel.ReasonRule,
				Message: "A scheduled delete fires once at timestampSchedule; it takes no cron expressions.",
			})
		}
		if in.Timezone != nil {
			errs = append(errs, kernel.FieldError{
				Pointer: "/timezone", Reason: kernel.ReasonRule,
				Message: "A scheduled delete fires once at timestampSchedule; it takes no timezone.",
			})
		}
		if in.Timestamp == nil {
			errs = append(errs, kernel.FieldError{
				Pointer: "/timestampSchedule", Reason: kernel.ReasonRequired,
				Message: "A scheduled delete names the time it fires.",
			})
		}
		if len(errs) > 0 {
			return Schedule{}, &kernel.Invalid{Detail: invalidDetail, Errors: errs}
		}
		at := time.Unix(*in.Timestamp, 0).UTC()
		out.Timestamp, out.NextFire = &at, &at
		return out, nil
	}
	cronSet := len(in.Cron) > 0
	switch {
	case cronSet && in.Timestamp != nil:
		errs = append(errs, kernel.FieldError{
			Pointer: "/timestampSchedule", Reason: kernel.ReasonRule,
			Message: "A schedule fires on cronSchedule or at timestampSchedule, not both.",
		})
	case !cronSet && in.Timestamp == nil:
		errs = append(errs, kernel.FieldError{
			Pointer: "/cronSchedule", Reason: kernel.ReasonRequired,
			Message: "A schedule fires on cronSchedule or at timestampSchedule; name one.",
		})
	case !cronSet && in.Timezone != nil:
		errs = append(errs, kernel.FieldError{
			Pointer: "/timezone", Reason: kernel.ReasonRule,
			Message: "A timezone applies to cron expressions; a timestamp names its instant.",
		})
	}
	if len(errs) > 0 {
		return Schedule{}, &kernel.Invalid{Detail: invalidDetail, Errors: errs}
	}
	if !cronSet {
		at := time.Unix(*in.Timestamp, 0).UTC()
		out.Timestamp, out.NextFire = &at, &at
		return out, nil
	}
	zone, next, errs := cronTiming(in.Cron, in.Timezone, now, "/cronSchedule")
	if len(errs) > 0 {
		return Schedule{}, &kernel.Invalid{Detail: invalidDetail, Errors: errs}
	}
	out.Cron, out.Timezone, out.NextFire = in.Cron, zone, &next
	return out, nil
}

// cronTiming checks exprs, cron expressions at the input's pointer, and
// zone, an IANA timezone that is UTC when nil, and answers the zone and
// the expressions' next instant after now in it, or the field errors that
// refuse them.
func cronTiming(exprs []string, zone *string, now time.Time, pointer string) (string, time.Time, []kernel.FieldError) {
	var errs []kernel.FieldError
	schedules := make([]cron.Schedule, 0, len(exprs))
	for i, expr := range exprs {
		s, err := cron.Parse(expr)
		if err != nil {
			errs = append(errs, kernel.FieldError{
				Pointer: pointer + "/" + strconv.Itoa(i), Reason: kernel.ReasonFormat,
				Message: cronMessage(err),
			})
			continue
		}
		schedules = append(schedules, s)
	}
	name := UTC
	if zone != nil {
		name = *zone
	}
	loc, err := Location(name)
	if err != nil {
		errs = append(errs, kernel.FieldError{
			Pointer: "/timezone", Reason: kernel.ReasonFormat, Message: err.Error(),
		})
	}
	if len(errs) > 0 {
		return "", time.Time{}, errs
	}
	return name, cron.NextOf(schedules, now, loc), nil
}

// cronMessage is err's reason as the API answers it, without the
// grammar's sentinel prefix.
func cronMessage(err error) string {
	msg := strings.TrimPrefix(err.Error(), cron.ErrSyntax.Error()+": ")
	return "Not a five-field cron expression: " + msg + "."
}

// errZone refuses a timezone that is not an IANA name.
var errZone = errors.New("not an IANA timezone")

// Location is the IANA timezone name, from the tzdata the binary embeds,
// so a schedule fires as its zone's clocks read whatever the host's
// zone. Abbreviations the database lacks, such as PST, numeric offsets,
// and the host's own Local are refused; a name the database holds, such
// as CET or Europe/London, is accepted.
//
// ref: decision 0022 § "Input strictness (PD-09): a rule per input"
func Location(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, fmt.Errorf("%w: %q", errZone, name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("%w: %q", errZone, name)
	}
	return loc, nil
}

// Projection is s as the stacks domain's view reads it, with its runtime
// configuration already shown as the API's RuntimeConfig, public.
func (s Schedule) Projection(public json.RawMessage) stacksapi.Schedule {
	p := stacksapi.Schedule{
		ID: s.ID, Kind: string(s.Kind), Name: s.Name, Command: s.Command, Cron: s.Cron,
		Timestamp: s.Timestamp, NextFire: s.NextFire, DeleteResources: s.DeleteResources,
		RuntimeConfig: public,
	}
	if s.Cron != nil {
		p.Timezone = new(s.Timezone)
	}
	return p
}
