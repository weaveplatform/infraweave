// Package feedback owns VCS feedback target selection and transaction-bound
// enqueueing for the events domain, and queued commit checks, deployments and
// pull request comments to providers.
//
// # Input and output
//
// Kinds names run_updated through runsapi and module_version through
// registryapi. Targets takes either's outbox event.
// Enqueue validates a target and joins the active transaction; it creates a
// VCS job with an account-scoped delivery identity and performs no provider
// request. Deployment eligibility reads the runs domain's transition history
// through the event's exact sequence, rather than inferring reached phases
// from event delivery order or the run's current state.
//
// # Deployment ordering
//
// The first eligible transition fixes the run's credential-free binding and
// environment. A GitHub deployment is identified by the run payload. GitLab's
// native identity is host, project, environment, ref and SHA, so runs sharing it
// also share a queue ordering key and a newest-eligibility cursor. The first
// eligible transition, with creation time and ID as ties, orders these runs.
//
// A report owns a non-retrying transaction holding the account, job generation
// and resource row across its bounded provider effect. Cursor acknowledgement
// and fenced job completion commit together. Native lookup recovers an effect
// whose response or local acknowledgement was lost on a later queue attempt.
// A provider call inside that effect that fails or takes longer than five
// seconds leaves the adapters' "provider call slow or failed" log line with
// the provider, the route template, the status and the duration, so a
// report that spends its bound names the call it waited on.
//
// # Commit check ordering
//
// Individual GitHub resources retain run identity. Native status providers
// share a commit/name resource whose newest run reserves ownership while its
// target is enqueued; later retries of older runs cannot overwrite it. Shared
// aggregate jobs refresh all eligible current run facts after locking their
// resource, so another run's progress cannot be hidden by a per-run sequence.
// Run histories validate event eligibility; current plan deltas are never
// presented as historical transition snapshots. Captured source metadata has
// no credentials, and each worker opens the selected integration only for its
// bounded effect. Known native repository identities retain a shared resource
// fence across renames; reporting holds their current map row and settles a
// removed identity without falling back to a reused path. Stack deletion removes bindings and queued requests while
// historical native cursors remain to fence old work. Account purge removes
// all three tables. Cap failures enqueue in the evaluator's completing
// transaction and never create a synthetic run. A module version's outcome
// binds a check of its own to the version's commit.
//
// # Plan comments
//
// A tracked or proposed run leaving PLANNING selects every open current head
// at its commit, only with feature:add_plan_pr_comment. Historical run facts
// identify the exact planning state version. Runs supplies its stored masked
// text through PlanningLogs; VCS builds the provider-sized tail, heading and
// final recovery marker. Provider requests never run during event fan-out.
//
// A persistent mapping reserves plan:<run> on each native pull request. Its
// queued handler holds the account, queue generation, integration, request
// and mapping through a non-retrying bounded completion transaction. Current
// head movement is rechecked before posting; the native marker recovers a
// lost create response. Native identity, prior-plan minimization and queue
// acknowledgement commit together. Run creation time and ID order previous
// plans even when a delayed older run reports after a newer one. Non-GitHub
// providers acknowledge minimization as a no-op and keep all native comments.
//
// # Notification comments
//
// Find answers the open pull requests of a stack's or module's current
// repository by number, head and base, and none when its source names no
// native integration, so a policy reaches no other repository. Upsert keeps
// the policy a comment is from for its failure's report, and its keys cannot
// use the reserved plan: namespace. A body over the provider's limit is
// refused, or cut at its end with a note that says so when the rule allows it.
//
// # Dependencies
//
// It implements vcsapi.Feedback using runsapi, stacksapi, registryapi for a
// module's source and its commits' test cases, provider ports,
// platform/outbox, queue and tx.
// the vcs domain's root constructs it; events calls only its vcsapi port.
package feedback
