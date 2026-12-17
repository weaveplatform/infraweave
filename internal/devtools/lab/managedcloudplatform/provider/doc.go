// Package provider defines what the managed cloud platform needs from a
// cloud. Provider names a cloud's tools and identifiers, the environment
// Terraform and its command line tools start with, how its credentials are
// renewed, and the readbacks preflight, the run and cleanup decide on:
// identity, vCPU quota and use, one exact cluster, the resources an owner's
// tags or labels name, and one resource by its ID. Reaper adds what a reap
// of resources an interrupted run left needs, and PrincipalSweeper the
// sweep of the principals the product creates for integrations, which name
// no run's owner and are kept or deleted by a filter and an age bound. A
// readback that cannot reach the cloud returns ErrUnavailable, which is
// never read as absent.
//
// FlushCoverage and FetchCoverage collect a coverage run's server
// coverage: the first makes every server instance of a Deployment exit
// and be replaced and returns once it is steady, and the second moves the
// objects below CoveragePrefix of its bucket into a directory. A
// provider whose server runtime does not collect coverage returns
// ErrCoverageNotWired from both, and from FlushCoverage of a zero
// Deployment, which preflight asks before anything exists. ServerLog
// reads a Deployment's server log from the cloud's log service, every
// ServerStartMessage line among it, which a --fips run reads each server
// process's FIPS 140-3 mode and module from.
//
// CheckIdentifiers holds a cloud's identifiers to its keys and names keys
// only in its errors. CLI runs a cloud's command line tools within
// CommandBound and scrubs a failure's text. Registry maps each cloud ID to
// its Provider.
//
// The package names no cloud: each adapter lives in a package of its own,
// the fake in provider/fake, and provider/providertest is the contract
// every one of them passes.
//
// # Input and output
//
// CLI starts the command it is given through a command.Runner and returns
// its output; nothing else here does I/O.
//
// # Dependencies
//
// internal/devtools/lab/command runs the tools, internal/devtools/lab/evidence
// scrubs their failures, and internal/devtools/lab/kube is the cluster
// credential type.
package provider
