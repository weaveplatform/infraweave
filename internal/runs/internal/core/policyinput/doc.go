// Package policyinput materializes run facts for the policy-owned typed builder.
//
// ref: decision 0009
//
// # Input and output
//
// Read returns the fenced current run and its immediately preceding account/
// stack run with committed flag snapshots. Facts and StructuralChanges convert
// persisted runtime settings and structural metadata into explicit public DTOs.
// Unknown facts remain absent. Runtime keys select their original winning
// values from the run's sealed overrides, including for a previous run. Current
// configuration values never replace historical runtime values. Target names the
// stack or the module whose attached policies judge a run, and Metadata.Owner
// fills in that owner: a stack from its policy snapshot, a module from what the
// run carries of it.
//
// # Effects
//
// Read joins the caller's transaction and locks the current run. Metadata reads
// account-owned stack, role, context, space and pool facts, and opens recorded
// sealed structural artifacts. Conversion is pure. No function evaluates a gate,
// changes state or copies flag ownership.
//
// # Dependencies
//
// The kernel, transaction platform, IaC structural types, runs lifecycle and
// evidence contracts, and public access, configuration, policy, stack and worker
// APIs. The objects port supplies decrypted recorded artifacts.
package policyinput
