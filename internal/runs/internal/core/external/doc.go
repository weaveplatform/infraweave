// Package external holds runs on the external dependencies a push policy
// names. Status is a dependency's status: PENDING until a mark completes it
// as FINISHED, FAILED or SKIPPED. Dependency is one a run carries, and
// Hold is what a run's dependencies make of it while it waits in QUEUED:
// the first FAILED one fails it, and it moves on only once each is
// FINISHED or SKIPPED.
//
// Service.Mark is the runExternalDependencyMarkAsCompleted operation. It
// marks an ID for the caller's account in one transaction: it records the
// mark, which locks the ID against a concurrent mark or creation, reads
// every run that carries the ID, refuses with a *Denied unless the caller
// holds SPACE_WRITE in the space of each one's stack, sets the ID's status
// on each, and enqueues run.schedule for each stack with a carrier still
// QUEUED. An ID no run carries is marked too, and the answer says so. A
// PENDING mark completes nothing; once an ID is completed, every later
// mark is refused with ErrCompleted.
//
// ref: report 18 § "6. External dependencies"
// ref: capture C168
//
// # Input and output
//
// None of its own: it reaches storage through Store, the stacks domain
// through stacksapi.Stacks, the access domain through
// accessapi.Authorizer and the queue through lifecycle.Jobs.
//
// # Dependencies
//
// It imports accessapi, stacksapi, the domain's lifecycle,
// internal/kernel, platform/queue and platform/tx. The runs domain's
// assembly constructs it.
package external
