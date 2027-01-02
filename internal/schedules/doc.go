// Package schedules constructs the schedules domain, each stack's
// scheduled runs, tasks and deletes and its drift detection
// configuration, after vcs. API is its partial of the API's strict
// server, aliased SchedulesAPI; Stream is its migration stream, which
// internal/app registers after vcs'; Held and SealedColumns are its
// columns for the orphan count and the key rotation; StackGuard is its
// say in stack deletes and moves, deleting a deleted stack's schedules
// and drift detection configuration in the delete's transaction;
// Schedules is the stack view's reader, the back edge internal/app binds
// in the stacks domain; DriftHook is the runsapi.DriftHook internal/app
// binds in the runs domain, which reconciles the drift a detection run
// found; Purge deletes a deleted account's schedules and configurations
// PurgeBatch rows at a time, which internal/app runs for each
// accessapi.Deleted. Sources are the scheduled_jobs and drift_detection
// tables as cron.Sources, which internal/app hands the scheduler's
// ticker, and Jobs the fire jobs' registrations, gated on the scheduling
// and drift-detection features, which fire each due time through the
// runs domain's runsapi.Creator or the stacks domain's
// stacksapi.StackDeletes.
//
// # Input and output
//
// None.
//
// # Dependencies
//
// It imports the domain's core, http and postgres packages, the access, runs
// and stacks api packages, internal/kernel, platform/cron, crypt and
// queue, and platform/sql/integrity and migrate. Only internal/app and
// cmd/ import it, as the constructors rule enforces.
package schedules
