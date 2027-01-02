// Package statetest holds the state domain's test doubles: Store, an in-memory
// port.Store and port.Stacks; Objects, in-memory object stores; DB, whose
// transactions commit nothing; Fixture, a stack with held and free workspaces;
// and state files an import takes.
//
// # Input and output
//
// None beyond RecordedEncryptedState, which reads a file of test/fixtures.
//
// # Dependencies
//
// Only tests import it. It imports internal/kernel, internal/platform,
// state/api, state/core/model and the access and stacks domains' api.
package statetest
