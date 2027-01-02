// Package scheduleshttp is the schedules domain's HTTP adapter: Server, the
// domain's partial of the API's strict server, which serves the Stacks
// operations that read, create, replace, patch and delete a stack's
// scheduled runs, tasks and deletes. A replace or a patch answers the
// schedule's ETag, and a replace, patch or delete passes its If-Match to
// the service. A patch merges its body into the schedule's input as a
// replace would send it and writes the result through the replace,
// through platform/httpkit/strict; a run's input view leaves its runtime
// configuration out, whose variables' values no read answers, so a patch
// that does not name runtimeConfig keeps the one the run has. Each
// schedule answers its cron list, timezone and timestamp as stored, its
// next fire time in Unix seconds, and a run's runtime configuration as a
// run's customRuntimeConfig, every variable's value left out. The
// service's errors answer as problems: a missing action 403 naming it, a
// missing stack or schedule 404, a refused input 422 validation-failed
// pointing at the field, and a stale If-Match 412.
//
// It serves the Drift Detection operations too, which create, replace,
// patch and delete a stack's drift detection configuration, one per
// stack, the patch as a schedule's is. Each answers the configuration as
// a DriftDetectionIntegration, its nextSchedule null while a detection or
// its reconciliation is in progress, and a delete answers it marked
// deleted with no nextSchedule. A second create answers 409
// already-exists, and a stack with no configuration 404.
//
// # Input and output
//
// None of its own: it serves the requests the route table hands it.
//
// # Dependencies
//
// It imports the access and stacks api packages, the domain's core
// package, internal/kernel, platform/gen/api and platform/httpkit's
// problem and strict packages. The schedules domain's root constructs
// it.
package scheduleshttp
