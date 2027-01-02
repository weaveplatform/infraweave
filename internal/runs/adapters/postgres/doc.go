// Package postgres is the runs domain's PostgreSQL storage: Stream, its
// migration stream, whose runs table keys each run by its account and
// ULID, with the stack it runs on, its type, state, state_version and
// commit; run_state_transitions holds each transition a run went through,
// stack_run_locks the run that holds each stack's run lock,
// stack_run_state each stack's tracked run and last apply, stack_outputs the outputs of
// its last applied run, stack_drift the drift detection run that found
// each drifted stack's drift, stack_drifted_resources the resources it
// marked, each with when drift was first detected on it, and run_comments
// the comments on each run;
// external_dependencies holds each external dependency ID an account's runs
// carry or a caller marked, with its status, and run_external_dependencies
// the IDs each run carries. No
// table carries a foreign key to a stack,
// since stacks belong to the stacks domain. Store reads the run that
// holds each of some stacks' run lock, deletes a deleted stack's runs,
// with their transitions, and its run lock, tracked run, outputs and
// drift,
// reads each tracked run's neighbours on its branch and the workspace it
// saved last, reads a run's account, stack and state by its ID alone without locking
// its row, for the state access its token asks, reads a stack's runs
// that have not ended with their types and states, for the state
// domain's import, and which of an account's runs have not ended, for its
// retention, and purges a deleted account's rows a batch a statement.
// It is also the lifecycle's store: it locks a run's row, moves a run and
// records its transition, inserts a run, seals a proposed run's environment
// variable overrides to its row in env_overrides_sealed, finds a stack's
// run of a type and commit that has not ended and has no overrides, makes a
// run its stack's tracked run, releases the run lock a run holds, and reads
// a stack's state and blocked from its tracked run's transitions and its
// run lock. For the scheduler it reads a stack's queued runs, oldest first,
// and takes a stack's run lock for a run when no run holds it, and it
// reads the external dependencies runs carry. For a mark of an external
// dependency it records the mark unless one completed the ID, under the
// ID's row lock a run's creation takes too, reads the runs that carry it
// and sets its status on each. For a
// worker's claim it reads and locks a pool's next run, skipping locked
// rows, records the run's worker, counts a pool's drift runs on workers
// under a per-pool advisory lock, and reports whether a worker holds a run;
// Announce notifies infraweave_runs that a run waits in its pool. For
// run.timers, Due reads and locks the runs a timer's cutoffs end, oldest
// state change first, skipping locked rows, over the runs_waiting index.
// For a
// run's handover it reads and locks a run by its ID alone, as a run token
// names it, and makes the run's artifact key once, sealed to its row in
// artifact_key_sealed, opening it on every later read, and opens the
// run's overrides. For a tracked run's apply it replaces its stack's
// outputs, each value sealed to its row in value_sealed whether or not it
// is sensitive, and NULL for a sensitive output with no value, and the
// stack's read reads them, opening the value of each that is not
// sensitive. For a drift detection run's finish it replaces its stack's
// drifted resources and names the run the stack's detecting run, or
// clears both, as it does for a tracked run that finishes and a destroy,
// and the stack's and the changes' reads read them.
// SealedColumns names the three sealed
// columns. For a stop or kill it records the request and notifies
// infraweave_runs with the run's pool alone, and for a poll it reads and
// locks the runs a worker holds with a request not yet delivered and
// records each delivery. For the run actions it records and reads a
// run's comments, records a targeted replan's addresses, reads a stack's
// runs that wait, oldest first, and deletes a run's logs, answering their
// objects. Held names the columns
// that hold the access domain's accounts and the stacks domain's stacks,
// and Keys declares the runs' key, which other domains' held columns name.
// Every method joins the transaction its context carries.
//
// # Input and output
//
// It reads and writes PostgreSQL through the querier it is given, and
// seals and opens the artifact key, the overrides and the outputs'
// values through the Sealer it is given.
//
// # Dependencies
//
// It imports pgx, runsapi, stacksapi, workersapi, the domain's core, changes,
// control, external, handover, lifecycle, logs, read, report, schedule and timers,
// internal/iac/plan, internal/kernel and kernel/search, platform/crypt,
// platform/objectstore, platform/sql and its integrity, migrate, notify
// and search, and platform/tx. The runs domain's root constructs it
// over the platform's keyring.
package postgres
