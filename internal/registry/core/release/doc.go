// Package release tells the rest of the server how a module version
// turned out: one module_version event for a version that leaves PENDING,
// and a request to evaluate the module's trigger policies on one that
// becomes ACTIVE.
//
// # Input and output
//
// Service takes a version in the transaction that changes its state and
// appends the event, whose document is the notification policy's
// module_version input as of that moment. It answers a release, the
// module, the version and the stacks that consume the version it follows,
// for the module's trigger policies.
//
// # Dependencies
//
// It imports the registry's api, port and version packages, the access,
// policies, runs and workers api packages, internal/kernel and
// platform/outbox.
package release
