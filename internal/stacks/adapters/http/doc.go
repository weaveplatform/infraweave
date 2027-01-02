// Package stackshttp is the stacks domain's HTTP adapter: Server, the domain's
// partial of the API's strict server, which serves the Stacks operations
// that create, read, list, search, change, patch, reslug, disable,
// enable, lock, unlock, star and delete a stack, sync its tracked commit
// to its branch's head or set it to a commit, and suggest the values a
// stack search filters by. A read, change or patch answers the
// stack's ETag; a change, patch or delete passes its If-Match to the
// service, and a creation passes its stackObjectID, the state file to
// import. A patch merges its body into the stack's settings as a PUT
// would send them and writes the result through the change, through
// platform/httpkit/strict. The route table has already authorized each
// request on the stack's space, or on the space its body names; Server
// answers a stack in its space's slug, with the actions the caller holds
// there, its attached contexts and config elements from the
// stacksapi.StackConfiguration BindConfiguration binds, read once for a
// whole page and empty until one is bound, with a write-only value left
// out, its AWS and Azure integration attachments, stored and computed from
// labels, from the stacksapi.StackCloudAttachments BindCloudAttachments binds, read
// once for a whole page, without those whose integration lives in a space
// the caller may not read, and empty until one is bound, the computed
// cloud credential variables the stacksapi.StackCredentials
// BindCredentials binds names, with the Google Cloud integration and the
// legacy AWS role it answers in the stack's integrations, listed in its runtimeConfig as computed
// write-only elements unless a stored variable of the same name replaces
// one, and each input a reference of its dependencies maps, listed there
// as a computed element whose stackDependency is its source unless an
// element of the same name replaces it, its branch head and tracked commit as the vcs domain resolved
// them, its state and blocked from the runs domain's projection, its
// blocker from the stacksapi.StackStatus SetStackStatus binds, none until
// one is bound, with the blocker's plan delta while it waits in
// UNCONFIRMED, its outputs from the same StackStatus, each value the
// JSON of the tool's output as a string and none for a sensitive output,
// isDrifted and driftDetectedBy from the run the same StackStatus names
// as having found the stack drifted, false and none without one,
// needsApproval from its answer of which stacks need one,
// isStateRollback from the stacksapi.StateRollbacks BindStateRollbacks
// binds, read once for a whole page and false until one is bound, and its
// scheduled runs, tasks and deletes and its integrations' driftDetection
// from the stacksapi.StackSchedules BindSchedules binds, read once for a
// whole page and empty until one is bound; integrations is answered for
// every stack. Its notificationCount comes from the kernel.NotificationCounts
// BindNotificationCounts binds, 0 until one is bound, and the webhooks and
// chat channels among its integrations from the stacksapi.EventIntegrations
// BindEventIntegrations binds, without the webhooks' secrets. The run that set its state and when, its last apply, its
// failed destroy run and, while it is disabled, the run that destroyed it
// come from the same StackStatus, and its apiHost from the
// stacksapi.PullRequestReader. Unbound
// domain projections retain their empty values. A Terraform or OpenTofu
// stack whose version is a range answers the release it resolves to, and
// an OpenTofu stack which features the lowest release it allows supports. A Terragrunt
// stack reads back as Terragrunt, its useStateManagement whether
// infraweave keeps its state and its effectiveVersions the Terragrunt and
// tool releases its runs' handover would resolve from the
// vendorsapi.Catalog, each vendor and constraint read once a page, null
// where none is listed that the constraint allows.
// The service's errors answer as problems: a missing action 403 naming it, a
// stack locked by another 409 resource-locked naming the holder, a commit
// operation on a stack whose VCS integration was deleted 409
// invalid-state, a taken
// slug 409 already-exists, a missing stack or space 404, and a stale
// If-Match 412. A stack's run and task lists answer empty pages, refusing
// a cursor of another list as 400 invalid-cursor and a runsInRange span
// that is not Unix seconds at most eight days wide as 422, and a run by
// ID answers 404, until the runs domain serves them. It searches and
// suggests the stacks that select a private pool or the public pool.
// It serves the stack dependency operations through the dependency
// package's Service: a dependency and its references are created,
// read, changed and deleted one at a time or in batches, each batch
// refusal pointing into its list; a change or patch of a dependency
// answers its ETag and passes its If-Match; a cycle answers 422 naming
// it, a taken edge or input name 409 already-exists, a stack being
// deleted 409 invalid-state, and a delete of a stack others depend on
// 409 invalid-state naming them. The stack view's dependsOn,
// isDependedOnBy and dependenciesFullGraph come from the same Service,
// empty when none is given.
//
// # Input and output
//
// None of its own: it serves the requests the route table hands it.
//
// # Dependencies
//
// It imports accessapi, stacksapi, vendorsapi, the domain's core and
// dependency packages,
// internal/iac, iac/opentofu, iac/terragrunt, iac/version, internal/kernel, kernel/search,
// platform/gen/api,
// platform/httpkit/apidelta, platform/httpkit/apisearch,
// platform/httpkit/page,
// platform/httpkit/problem and platform/httpkit/strict. The stacks
// domain's root constructs it.
package stackshttp
