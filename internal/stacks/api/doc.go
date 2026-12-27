// Package api is what other domains call of the stacks domain: Stacks,
// which reads an account's stack by its ID or slug as a Stack, several by
// their IDs, its Settings, the stacks that track a repository's branch
// the stacks in some spaces that carry some labels, every stack in some
// spaces and some stacks' labels, locks a stack for a run, holds a stack
// for a domain about to store its ID, sets the Commit a stack tracks and
// its branch's head, writes the runs domain's projection of a stack's run
// state, ends a stack's deletion once its destroy run ends, detaches the stacks bound to a deleted VCS integration, and
// repoints attached repository users with a versioned source-change event,
// searches the stacks that use an integration, which Use names, and
// suggests their values;
// ErrNotFound when the account lacks the stack. A domain whose rows name
// stacks registers a StackGuard, which a stack's move asks what the stack
// would lose, as a StackMove, and its delete asks to delete the domain's
// rows of it, both after the stack's row is locked. StackConfiguration is
// what the stack view reads of the configuration domain, a back edge that
// domain implements, with AttachedContext and ConfigElement its answers,
// and StackStatus what it reads of the runs domain, the run blocking each
// stack, each stack's outputs, its RunRecord and the run that found it
// drifted. StackCloudAttachments is what it reads of the cloud domain, the
// AwsAttachment and AzureAttachment lists of each stack its caller may
// read, and StackSchedules
// what it reads of the schedules domain, each stack's Schedule list and
// its DriftDetection configuration. StackDestroyer is what a delete with destroyResources creates its
// destroy run through, another back edge the runs domain implements, with
// Undestroyable for a stack that cannot run one. StackDeletes is the
// stack's delete a domain decides on itself, such as a scheduled delete,
// with or without its destroy run, and ErrDeleting its refusal of a
// stack whose destroy run is under way. ManagedState is what a
// stack's creation opens its default workspace through when infraweave
// keeps its state, importing the state file the caller uploaded when the
// creation names one, a back edge the state domain implements, and
// StateRollbacks what the stack view reads isStateRollback through,
// another. StackSources is what the stack's commit operations resolve refs
// through, a back edge the vcs domain implements, with ErrRefNotFound for
// a ref the repository lacks, and StackIntegrations what a stack's write
// checks the VCS integration it names with, another, with
// ErrNoIntegration for one it may not bind. RepositoryTagReader is what
// the stack view reads a page of stacks' repository tags through, another
// back edge the vcs domain implements. Changed is the event the
// domain appends to the outbox whenever a stack is created, changed,
// locked, unlocked or deleted, marking a change that
// gives or changes its source, with ChangedSchema its document's schema.
// StackDependencies reads the dependency graph for the domains that gate
// and feed runs by it: each Dependency of a stack on another, with its
// References, the direct upstreams and dependants of some stacks, and the
// transitive closure downstream or upstream of them. ReferenceSurface
// names the expression surface a reference's expression is written on,
// with its variables ReferenceValue and ReferenceOutputs.
//
// # Input and output
//
// None; it declares types, interfaces and a JSON Schema.
//
// # Dependencies
//
// It imports the standard library, internal/kernel and kernel/search. The
// domains above
// stacks in the declared graph import it; the stacks domain's assembly
// implements Stacks, StackDeletes and StackDependencies, those domains StackGuard, the configuration domain
// StackConfiguration, the runs domain StackStatus and StackDestroyer, the
// state domain ManagedState and StateRollbacks, the cloud domain
// StackCloudAttachments, the vcs domain StackSources and
// StackIntegrations, and the schedules domain StackSchedules.
package api
