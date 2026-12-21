// Package registry holds the acceptance steps of features/registry: the
// modules of an account, created from the scenario's Git repositories.
//
// # Input and output
//
// It sends requests to the scenario's servers through pkg/sdk and reads
// their answers.
//
// # Dependencies
//
// It builds on harness.World, the repositories the vcs area's steps
// serve, and kernel for the IDs it checks.
package registry
