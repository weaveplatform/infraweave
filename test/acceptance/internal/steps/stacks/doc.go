// Package stacks holds the acceptance steps of features/stacks: stacks,
// their search, the wait for a stack's deletion that a destroy run
// commits, the outputs an upstream stack's run kept, sealed as the server
// seals them, and a dependant's referenced inputs as its environment
// lists them.
//
// # Input and output
//
// It sends requests to the scenario's servers through pkg/sdk and seeds
// their database through SQL.
//
// # Dependencies
//
// It builds on harness.World, internal/kernel and platform/crypt.
package stacks
