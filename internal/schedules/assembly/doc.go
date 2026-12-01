// Package assembly constructs the schedules domain, each stack's
// scheduled runs, tasks and deletes, after vcs. API is its partial of the
// API's strict server, aliased SchedulesAPI; Stream is its migration
// stream, which internal/app registers after vcs'; Held and SealedColumns
// are its columns for the orphan count and the key rotation; StackGuard
// is its say in stack deletes and moves, deleting a deleted stack's
// schedules in the delete's transaction; Schedules is the stack view's
// reader, the back edge internal/app binds in the stacks domain; Purge
// deletes a deleted account's schedules PurgeBatch rows at a time, which
// internal/app runs for each accessapi.Deleted. Source is the
// scheduled_jobs table as a cron.Source, which internal/app hands the
// scheduler's ticker, and Jobs the fire job's registration, gated on the
// scheduling feature, which fires each due time through the runs
// domain's runsapi.Creator or the stacks domain's stacksapi.StackDeletes.
//
// # Input and output
//
// None.
//
// # Dependencies
//
// It imports the domain's core, http and pg packages, the access, runs
// and stacks api packages, internal/kernel, platform/cron, crypt and
// queue, and platform/sql/integrity and migrate. Only internal/app and
// cmd/ import it, as the constructors rule enforces.
package assembly
