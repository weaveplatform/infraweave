// Package runshttp is the runs domain's HTTP adapter: Server, the domain's
// partial of the API's strict server. It triggers runs through the
// trigger service, answering a stack another caller has locked 409
// resource-locked and a disabled stack or one with no commit to run 409
// invalid-state; reads runs, a
// stack's lists of runs and a search of them through the read service,
// each as the API's Run with its history oldest first, its comments, and
// its guards as canRetry, canPromote, canConfirm and the sentences of their
// blockers; acts on runs through the control service, answering a
// *control.Refused 409 invalid-state with what the action needs and a
// *control.Blocked 403 forbidden with the blocking variant the caller
// lacks; reads a run's changes through the changes service; and reads,
// downloads and deletes a run's logs through the logs service, whose
// retention in days runLogRetentionDays answers. It marks an external
// dependency through the external service WithExternal binds, answering
// an *external.Denied 403 forbidden naming SPACE_WRITE and a completed
// dependency 409 invalid-state, and a run's externalDependencies from its
// view. The domain's other
// operations answer 501, or answer from the stacks domain's partial
// where it serves them empty. Its tests hold internal/kernel's run
// states, run types, stack states and run priorities to the API's enums,
// RunCommentRequest.body's bounds to control.MaxComment and
// RunTargetedReplanRequest.targets' to kernel.MaxTargets and
// kernel.MaxTarget. It searches and suggests a private pool's and the
// public pool's queues of runs waiting for a worker.
// NewActions gives another domain the same trigger, confirm and discard, with
// the same words for a refusal.
//
// # Input and output
//
// The router passes it each request, and NewActions takes the services the
// operations use.
//
// # Dependencies
//
// It imports the generated API, accessapi, iac/plan, internal/kernel and
// kernel/search, platform/httpkit's apidelta, apisearch, page and
// problem, stacksapi, and the domain's changes, control, external,
// lifecycle, logs, read and trigger. The runs domain's root constructs it.
package runshttp
