// Package schedule is the schedules domain's model and rules: a stack's
// Schedule, a scheduled run, task or delete by its Kind. A run or a task
// fires on a list of five-field cron expressions read in an IANA timezone,
// UTC when the input names none, or once at a timestamp, never both; a
// delete fires once at a timestamp and destroys the stack's resources
// first only when asked. Service reads, creates, replaces and deletes a
// stack's schedules, each write holding the stack in one transaction with
// its audit entry, and computes each schedule's next fire time on write
// with platform/cron: the cron expressions' next instant after the write,
// or the timestamp, which may already be past. A cron expression outside
// the grammar, a timezone the embedded database lacks, a timezone beside
// a timestamp, and a delete given cron expressions or a timezone are a
// *kernel.Invalid pointing at the field. A task's command is checked as a
// task trigger's. A run's custom runtime configuration needs
// RUN_TRIGGER_WITH_CUSTOM_RUNTIME_CONFIG on the stack's space, refused as
// a *Denied, and is checked as a run trigger's through the runs domain's
// runsapi.RuntimeConfigs, its variables' values kept apart for the store
// to seal. A schedule on a stack of the public worker pool is stored as
// any other. The Service is also the stacks domain's
// stacksapi.StackSchedules, the stack view's reader, and its
// stacksapi.StackGuard, which deletes a deleted stack's schedules and
// lets a moved one keep them.
//
// Source is the schedules as the scheduler's cron.Source: each tick it
// locks the due rows FOR UPDATE SKIP LOCKED, enqueues a FireKind job per
// row keyed by the schedule and its fire time with policy Ignore, and
// moves each row to its first fire time after now, so every replica may
// tick and a schedule missed while none did fires once; a fired timestamp
// fires no more. Handle is that job's handler, which the queue runs only
// for an account entitled to Feature: in one transaction completed with
// CompleteTx it creates a run schedule's TRACKED run or a task
// schedule's TASK through runsapi.Creator, admitted only while the stack
// selects a private worker pool, or deletes a delete schedule's stack
// through stacksapi.StackDeletes, each triggered by TriggeredBy, and
// records the fire time so a job that runs twice fires once. A fire the
// stack refuses, on the public pool among them, creates nothing and is
// logged; a one-shot schedule then moves Postpone on.
//
// # Input and output
//
// None: the store, the stacks, the authorizer, the runtime configuration
// check, the queue and the runs and stacks domains' ports are interfaces
// its callers pass. Handle logs each fire that created nothing at info,
// and Source a schedule whose stored timing no longer parses at warn.
//
// # Dependencies
//
// It imports the access, runs and stacks api packages, internal/kernel,
// platform/cron, platform/queue and platform/tx, and log/slog. The
// schedules domain's root constructs it over the postgres store.
package schedule
