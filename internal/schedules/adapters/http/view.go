package scheduleshttp

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
	"github.com/weaveplatform/infraweave/internal/schedules/core/schedule"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// timing is p's cron list, timestamp and next fire time as the API's
// schedules answer them: Unix seconds, the next fire time in the int32
// the API carries, which holds seconds until 2038.
func timing(p stacksapi.Schedule) (cron *[]string, at *float32, next *int32) {
	if p.Cron != nil {
		cron = new(slices.Clone(p.Cron))
	}
	if p.Timestamp != nil {
		at = new(float32(p.Timestamp.Unix()))
	}
	if p.NextFire != nil {
		next = new(int32(p.NextFire.Unix())) //nolint:gosec // as above
	}
	return cron, at, next
}

// runView is p, a scheduled run, as the API answers it; its runtime
// configuration is the API's RuntimeConfig as JSON, which the runs
// domain writes.
func runView(p stacksapi.Schedule) (api.ScheduledRun, error) {
	cron, at, next := timing(p)
	v := api.ScheduledRun{
		Id: p.ID.String(), Name: p.Name, CronSchedule: cron, Timezone: p.Timezone,
		TimestampSchedule: at, NextSchedule: next,
	}
	if p.RuntimeConfig != nil {
		v.CustomRuntimeConfig = &api.RuntimeConfig{}
		if err := json.Unmarshal(p.RuntimeConfig, v.CustomRuntimeConfig); err != nil {
			return api.ScheduledRun{}, fmt.Errorf("schedules: runtime configuration of %s: %w", p.ID, err)
		}
	}
	return v, nil
}

// taskView is p, a scheduled task of the stack slug, as the API answers
// it.
func taskView(p stacksapi.Schedule, slug string) api.ScheduledTask {
	cron, at, next := timing(p)
	return api.ScheduledTask{
		Id: p.ID.String(), Stack: slug, Command: p.Command, CronSchedule: cron,
		Timezone: p.Timezone, TimestampSchedule: at, NextSchedule: next,
	}
}

// deleteView is p, a scheduled delete of the stack slug, as the API
// answers it.
func deleteView(p stacksapi.Schedule, slug string) api.ScheduledDelete {
	_, at, next := timing(p)
	return api.ScheduledDelete{
		Id: p.ID.String(), Stack: slug, ShouldDeleteResources: p.DeleteResources,
		TimestampSchedule: at, NextSchedule: next,
	}
}

// etag is sc's entity tag.
func etag(sc schedule.Schedule) *string { return new(strict.ETag(sc.Version)) }

// timestampInput is a schedule's timestamp as its input carries it.
func timestampInput(sc schedule.Schedule) *int32 {
	if sc.Timestamp == nil {
		return nil
	}
	return new(int32(sc.Timestamp.Unix())) //nolint:gosec // the API's int32 holds seconds until 2038
}

// cronInput is a schedule's cron list and timezone as its input carries
// them.
func cronInput(sc schedule.Schedule) (*[]string, *string) {
	if sc.Cron == nil {
		return nil, nil
	}
	return new(slices.Clone(sc.Cron)), new(sc.Timezone)
}

// runInput is sc, a scheduled run, as its input names it, without its
// runtime configuration, whose variables' values no read answers.
func runInput(sc schedule.Schedule) api.ScheduledRunInput {
	cron, zone := cronInput(sc)
	return api.ScheduledRunInput{
		Name: sc.Name, CronSchedule: cron, Timezone: zone, TimestampSchedule: timestampInput(sc),
	}
}

// taskInput is sc, a scheduled task, as its input names it.
func taskInput(sc schedule.Schedule) api.ScheduledTaskInput {
	cron, zone := cronInput(sc)
	return api.ScheduledTaskInput{
		Command: sc.Command, CronSchedule: cron, Timezone: zone, TimestampSchedule: timestampInput(sc),
	}
}

// deleteInput is sc, a scheduled delete, as its input names it.
func deleteInput(sc schedule.Schedule) api.ScheduledDeleteInput {
	return api.ScheduledDeleteInput{
		ShouldDeleteResources: sc.DeleteResources, TimestampSchedule: timestampInput(sc),
	}
}

// int64Of is a timestamp input as the service takes it.
func int64Of(at *int32) *int64 {
	if at == nil {
		return nil
	}
	return new(int64(*at))
}

// cronOf is a cron list input as the service takes it: nil when absent.
func cronOf(c *[]string) []string {
	if c == nil {
		return nil
	}
	return *c
}

// ofRun is a scheduled run's input as the service takes it.
func ofRun(in api.ScheduledRunInput) (schedule.Input, error) {
	out := schedule.Input{
		Name: in.Name, Cron: cronOf(in.CronSchedule), Timezone: in.Timezone,
		Timestamp: int64Of(in.TimestampSchedule),
	}
	if in.RuntimeConfig != nil {
		raw, err := json.Marshal(in.RuntimeConfig)
		if err != nil {
			return schedule.Input{}, fmt.Errorf("schedules: encode the runtime configuration: %w", err)
		}
		out.RuntimeConfig = raw
	}
	return out, nil
}

// ofTask is a scheduled task's input as the service takes it.
func ofTask(in api.ScheduledTaskInput) schedule.Input {
	return schedule.Input{
		Command: in.Command, Cron: cronOf(in.CronSchedule), Timezone: in.Timezone,
		Timestamp: int64Of(in.TimestampSchedule),
	}
}

// ofDelete is a scheduled delete's input as the service takes it.
func ofDelete(in api.ScheduledDeleteInput) schedule.Input {
	return schedule.Input{
		Cron: cronOf(in.CronSchedule), Timezone: in.Timezone,
		Timestamp: int64Of(in.TimestampSchedule), DeleteResources: in.ShouldDeleteResources,
	}
}
