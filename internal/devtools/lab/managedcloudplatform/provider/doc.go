// Package provider defines what the managed cloud platform needs from a
// cloud. Provider names a cloud's tools and identifiers, the environment
// Terraform and its command line tools start with, how its credentials are
// renewed, and the readbacks preflight, the run and cleanup decide on:
// identity, vCPU quota and use, one exact cluster, the resources an owner's
// tags or labels name, and one resource by its ID. Reaper adds what a reap
// of resources an interrupted run left needs, and PrincipalSweeper the
// sweep of the principals the product creates for integrations, which name
// no run's owner and are kept or deleted by a filter and an age bound.
// NodePoolDrainer scales the node pools' instance groups of an owner's
// clusters to zero and waits until they are stable, which a teardown asks
// before it destroys a worker cluster. PoolNodeWaiter names the label
// selector of a node pool that can stand empty once its cluster stage
// applies, whose first Ready node the run waits for. A readback that cannot reach the
// cloud returns ErrUnavailable, which is never read as absent.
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
// ServerPrincipal and WorkerPrincipal name who the credential federation
// relying parties of a target cloud trust: the server of a Deployment,
// by the AWS role ServerPrincipalARN names, and the launchers of a
// deployment.WorkerHosting, by the identity its pools declare and, for
// gcp, the audience the product's worker exchange requests their token
// for. ServerPrincipalOf and WorkerPrincipalOf are those answers for
// every adapter, and a value they lack is ErrNoPrincipal naming it.
// AuditRecords reads the records a cloud keeps of runs using its relying
// parties, or returns ErrNoAuditSource for a cloud that keeps none a run
// can be matched to.
// RelyingPartyRoot is what an adapter adds whose cloud holds credential
// federation relying parties: the variables its credential-federation
// root takes from the cloud's identifiers, such as aws's region, azure's
// subscription and resource group and gcp's federation project, or an
// ErrIdentifiers error naming the keys it lacks.
//
// CheckIdentifiers holds a cloud's identifiers to its keys and names keys
// only in its errors. CLI runs a cloud's command line tools within
// CommandBound and scrubs a failure's text. Registry maps each cloud ID to
// its Provider.
//
// The package runs no cloud's tools: each adapter lives in a package of its own,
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
// scrubs their failures, internal/devtools/lab/kube is the cluster
// credential type, internal/devtools/lab/journal derives an owner's short
// ID and test/lab/deployment is the worker installation a manifest names.
package provider
