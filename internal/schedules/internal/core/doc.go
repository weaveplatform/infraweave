// Package core is the schedules domain's model and rules: a stack's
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
// # Input and output
//
// None: the store, the stacks, the authorizer and the runtime
// configuration check are interfaces its callers pass.
//
// # Dependencies
//
// It imports the access, runs and stacks api packages, internal/kernel,
// platform/cron and platform/tx. The schedules domain's assembly
// constructs it over the pg store.
package core
