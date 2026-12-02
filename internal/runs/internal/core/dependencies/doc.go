// Package dependencies runs a stack's dependants after it: Chain is the
// lifecycle's lifecycle.Chain. When a tracked run is created, Follow
// creates in the same transaction the TRACKED run of each stack that
// depends on its stack, directly or through others, on that stack's
// tracked commit, each waiting in QUEUED for the runs of its upstreams in
// the chain and sharing the chain's workflow, the ID of its first run. A
// batch follows its runs together, so a stack shared by several gets one
// run. Waiting finds the stacks of the runs waiting for a run that ended,
// whose scheduling the lifecycle enqueues. Gates decides, for the
// scheduler, whether a QUEUED run still waits for an upstream run, ends
// SKIPPED because one did not finish or because nothing it references
// changed, or moves on.
//
// # Input and output
//
// None of its own: it reads and writes run edges through Store, the stack
// graph through stacksapi.StackDependencies, stacks through
// stacksapi.Stacks and creates runs through Creator.
//
// # Dependencies
//
// It imports accessapi, stacksapi, the domain's lifecycle and
// internal/kernel. The runs domain's assembly constructs it and binds it
// to the lifecycle and the scheduler.
package dependencies
