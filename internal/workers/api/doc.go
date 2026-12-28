// Package api is what other domains call of the workers domain: Pools,
// which holds an account's worker pool for a stack about to name it, when
// the stack's space reaches the pool; ErrNoPool when it does not. A domain
// whose rows name pools registers a PoolGuard, which a pool's delete and
// move ask for the rows that name it, as PoolUses. Scheduler is the back
// edge the runs domain implements: a worker's Claim of the run that has
// waited longest in its pool's first tier, answered as an Assignment, and
// the Handover of a claimed run, its Spec in clear and its secrets for
// the workers domain to seal to the pool's key, the FederationToken it
// reissues for a long phase, and the Queued runs of each pool that a pool
// Sample counts; ErrNotOnWorker when the run is not on a worker, and
// ErrNotInPhase when a token is asked for outside a phase. Waiting is the notification payload that wakes a held poll
// for a run. Liveness is the back edge through which the reap and a poll
// fail runs, and Signals the one through which a busy worker's poll
// delivers its run's stop or kill. Samples is the read of a pool's minute
// samples that the usage assessment and the usage read models make.
// PoolIdentities reads the WorkerIdentity each private pool declares its
// workers hold, which an Azure integration's federated credentials trust,
// WorkerUpdated is the document of the WorkerUpdatedKind event a private
// worker's registration, drain, absence, return and end append.
// AzureExchange is the Entra exchange a Spec asks the worker to make
// with that identity, and GCPExchange the Google Cloud exchange.
//
// # Input and output
//
// None; it declares types and interfaces.
//
// # Dependencies
//
// It imports the standard library and internal/kernel. The stacks domain
// imports it and implements PoolGuard; the runs domain imports it and
// implements Scheduler, Reports, Liveness and Signals; the workers
// domain's assembly implements Pools, PoolIdentities
// and Samples; the cloud domain reads PoolIdentities.
package api
