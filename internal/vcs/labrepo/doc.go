// Package labrepo describes the repositories the scheduled
// vcs-provider-integration job provisions on each real provider: the history test/terraform/hosted-vcs-providers/seed.sh
// pushes to every one, whose commit hashes are fixed because the script
// fixes every date and reads no configuration, and the environment
// variables through which the job names one provider's lab to the tests.
//
// ref: decision 0016
//
// # Input and output
//
// FromEnv reads the variables and reports ErrNotConfigured, naming each
// required one that is unset; nothing else reads or writes anything.
//
// # Dependencies
//
// It imports the standard library alone. Each provider's cloud test and
// the acceptance suite's @vcs-provider-integration steps read it; no
// production code imports it.
package labrepo
