// Package push applies the default branch/path behavior to verified VCS
// deliveries and supplies the account's event-run limit. Policy evaluation,
// ignored-trigger records and provider feedback are separate consumers.
//
// # Input and output
//
// Prepare receives normalized events and immutable delivery identity. It reads
// effective repository bindings and computes each complete push diff outside
// database transactions, bounded by the delivery's received-time deadline.
// Its plan stores full prepared facts once and enqueues small references: one
// child per delivery/stack, preserving the order of every applicable ref.
// A push whose integration triggers a run per commit becomes one prepared
// event per commit, oldest first, each decided as a push of its own.
// The intake processor commits that plan, dispatched state and queue completion
// under the same queue lease fence.
//
// Evaluated rechecks the deadline, delivery, integration and stack ownership,
// holds the stack's creation lock before requesting run stops, and joins run
// creation to the transaction completing the child. Once-per-commit admission
// recognizes duplicates before reserving a delivery slot. A later cap refusal
// preserves earlier admitted events; unexpected failures roll back all effects.
// A tracked branch head can advance without a run, but the tracked commit moves
// only after successful lifecycle admission. Expired or purged work completes
// without creating runs. Refused stacks produce a fixed warning; duplicates are
// silent above debug. Provider diagnostics remain inside intake's safe failure
// boundary rather than becoming retained delivery errors.
//
// A module's child hands each push, tag and opened pull request to the
// registry with its decided outcome: creating a branch proposes whatever
// files it changes, and a request asks for its head's test only where no
// run of the module tested it. The registry creates the runs.
//
// A commit of a plan hands the pushes and deletions of tags to the tags
// service in its own transaction, whether or not a stack tracks them.
//
// Limits reads nullable account settings without a replica cache. Set validates
// the operator bound and commits the setting with its caller-attributed audit
// while holding account ownership. Conditional slot reservation belongs to the
// run-creating transaction. Side effects are durable database/queue writes;
// diagnostic evaluation logs run only after the transaction commits.
//
// # Dependencies
//
// The service uses the platform transaction and queue contracts, accessapi for
// owner holds, stacksapi for effective source/creation locks and projections,
// and runsapi for creation and stop requests. VCS-owned stores and source ports
// retain prepared data and perform provider reads. Provider adapters and other
// domains' persistence remain outside this package.
package push
