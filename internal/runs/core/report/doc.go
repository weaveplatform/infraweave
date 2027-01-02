// Package report is the runs domain's side of a claimed run's calls
// after its handover: the worker API's reports, upload-urls, log-chunks,
// artifacts and workspace. Service finds the run by its ID alone, as a
// run token names it, locks its row, and refuses one that is not on a
// private pool's worker.
//
// A report moves the run through the edges a worker's report drives: a
// started report of the state the run's preparation leads to ends the
// handover (T10, T32, T35, T48), a succeeded report enters the next phase or
// ends the run, and failed and stopped reports end it. The answer is the
// next step, execute, pause or exit, with the run's state version, which
// the next report names; a report that names an older state version is
// refused, unless it repeats the one that took the run's last transition.
// A report of a phase's end that names how many log chunks the worker
// cut records that count on the state's transition, so readers know of a
// chunk never committed. A succeeded report of PLANNING carries the
// plan's delta, and no other report does; it takes the plan decision with no plan policy attached,
// from the delta and the stack's autodeploy and lock, which the service
// reads through Stacks: Decision moves the run to FINISHED, APPLYING,
// DESTROYING or UNCONFIRMED, and the delta is kept on the run. Plan
// policies are evaluated first, and what they said ends the planning log, in
// one more chunk written before the run moves: that none is attached, or how
// many were evaluated, then each info, warn and deny message. A tracked run's
// succeeded report of APPLYING first replaces its stack's outputs with
// those in the outputs.json its apply recorded at that state version,
// each with its description from the plan.json the run recorded last
// while planning, none once retention removed it, and a sensitive one
// with no value unless the stack's EnableSensitiveOutputUpload allows
// it; a run that recorded no outputs the server reads is refused with
// workersapi.ErrNoOutputs, but for a Terragrunt stack's, whose runner
// records none, which leaves its stack none. A tracked run that
// finishes, after its apply or at the plan decision when its plan
// changes nothing, clears every drift mark of its stack and the stack's
// detecting run, and so does a destroy run's succeeded report of
// DESTROYING, which leaves its stack no outputs either. A drift
// detection run the plan decision finishes reads the plan.json it
// recorded, through iac/plan; it makes the resources the plan would
// change, each change but a no-op or a read, the stack's drifted
// resources, each one already marked keeping the time it was first
// marked, with the run the stack's detecting run, or clears the stack's
// marks when the plan would change none; when there are any it appends
// runsapi.DriftDetected to Events, the stack its subject, naming them,
// and with or without them it hands them as the run's runsapi.Drift to
// each hook BindDriftHooks bound, all in the decision's transaction.
// What the plan's refresh found decides none of these. A plan this server cannot read as a single
// plan, such as a Terragrunt units plan, finds none and leaves the
// stack's marks as they are, as a drift detection run that fails does.
//
// Uploads are keyed <account>/<run>/<state>-<stateVersion>/<name> in
// their kind's store, recorded pending in blob_objects before their PUT
// URLs are signed, and made live when the worker indexes a log chunk in
// run_log_chunks or records another object in run_artifacts. A chunk the
// worker committed as lost is indexed with no object. A run
// artifact is sealed by the runner under a content key derived from the
// run's artifact key and the object's key, which its row holds sealed.
// PurgeObjects deletes a deleted account's chunks and records with their
// objects.
//
// ref: decision 0008 § "Phases, reports and the plan decision"
// ref: decision 0008 § "Logs and artifacts"
// ref: decision 0013 § "Sealed objects"
//
// # Input and output
//
// New takes the Store, the Objects of blob_objects, which also open the
// run artifacts the outputs are read from, the lifecycle, the Stacks the
// plan decision reads, and the database a purge opens transactions on. Each call answers what
// workersapi.Reports says, with workersapi's refusals and a
// *kernel.Invalid for a declaration or upload it refuses. Nothing is
// logged.
//
// # Dependencies
//
// It imports the runs, workers and stacks api packages, internal/iac and
// iac/plan, internal/kernel, platform/crypt, platform/objectstore and its blobs,
// platform/outbox, platform/seal, platform/tx and the domain's lifecycle
// and machine packages. The
// domain's root constructs it over the postgres adapter and the stacks
// domain's Stacks.
package report
