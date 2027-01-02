// Package policytrigger consumes the durable trigger policy work of terminal
// runs and of released module versions.
//
// # Input and output
//
// Handle evaluates the committed source and creates requested tracked runs on
// their own tracked commits. It returns only after its queue generation and
// all run/evidence writes commit together. A release is evaluated on its
// module, over the stacks that consume the version it follows.
//
// # Effects
//
// Source receipts and flags, child creation, notifications and queue completion
// share a fenced transaction. Account-scoped fan-out serialization precedes
// source/target ownership locks. A child receives no source-owned flags.
// A release has no run to hold receipts: a target its policy cannot reach is
// an internal error event of the module.
//
// # Dependencies
//
// Owner ports from access, stacks, policies and the domain that keeps module
// versions, the runs lifecycle/input owners,
// and the platform transaction/queue packages. It owns no dependency graph.
package policytrigger
