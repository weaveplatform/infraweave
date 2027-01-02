// Package postgres is the schedules domain's PostgreSQL storage: Store, each
// stack's scheduled runs, tasks and deletes in scheduled_jobs, whose
// CHECKs refuse a run or a task with both or neither of a cron list and a
// timestamp, a timezone beside a timestamp, a task without a command and
// a delete with anything but a timestamp; it seals a scheduled run's
// runtime variables to their row and opens them only for the fire that
// hands them to a run, deletes a deleted stack's schedules, records audit
// entries in the caller's transaction, and purges a deleted account's
// schedules a batch at a time. For the ticker it locks the due rows FOR
// UPDATE SKIP LOCKED and moves them to their next fire times in one
// statement; for a fire job it locks one row and records the fire time
// it acted on, which a write clears. Stream is the migration stream that
// creates the table and the index on next_fire_at the ticker reads due
// rows through; Held, the columns that name other domains' rows; and
// SealedColumns, the sealed environment column.
//
// # Input and output
//
// PostgreSQL, through the pool its caller passes; the stream's migrations
// are embedded in the binary.
//
// # Dependencies
//
// It imports the domain's core package, the runs api package,
// internal/kernel, pgx, platform/audit, platform/crypt, platform/sql and
// its integrity and migrate packages, and platform/tx. The schedules
// domain's root constructs it and registers its stream.
package postgres
