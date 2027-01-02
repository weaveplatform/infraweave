// Package providertest is the contract every cloud provider of the managed
// cloud platform passes, and the recorded command line answers an
// adapter's test stages its cloud with. An adapter's test, and the fake's,
// calls Run, and RunReaper for a provider.Reaper, with a Subject: the
// provider, valid identifiers of its account and of another, the resource
// its Present scenes stage, and an Arrange that stages each Scene.
//
// The contract holds a provider to its names, its identifier keys (a
// missing or corrupt identifier is refused naming the key, never the
// value), its identity check, its quota headroom, its cluster readback
// (absent, not ready, ready, and ErrUnavailable for any other failure),
// its cluster ID and token-free credential, its owner search (nothing,
// the owner's alone, and ErrUnavailable with nothing), its readback of
// one resource, its credential refresh outside a job, its environment
// (PATH and HOME kept), and errors that name no identifier value. A
// reaper returns every owner's resources, deletes a resource already gone
// without an error and refuses a kind outside its deletion order.
// RunCoverage holds a provider whose cloud collects coverage to its
// CoverageSubject's deployment: the zero Deployment is wired, and a flush
// leaves meta and counters files below a host name that one fetch
// downloads and deletes, so the next fetch finds nothing. RunServerLog
// holds a provider to its ServerLogSubject's deployment: the two staged
// start lines read back in order, a refusing cloud is ErrUnavailable, and
// the zero Deployment is refused. RunFederation holds a provider to its
// FederationSubject: the server's principal for aws is the deployment's
// ARN and every other answer is ErrNoPrincipal; each FederationWorkers
// installation's principal is its declared identity, with the gcp
// audience its exchange requests; a worker without an identity, a gcp
// target without its federation project number and an unknown cloud are
// ErrNoPrincipal naming what is missing; and AuditRecords returns the
// staged records of the runs asked for alone, ErrUnavailable from a
// refusing cloud, or ErrNoAuditSource from a cloud that keeps none.
//
// Recorded is a command.Runner that answers each command with the first
// rule that matches its tool and argument substrings, fails the test on
// any other command, and keeps the commands and their standard input.
//
// # Input and output
//
// LoadRecorded reads a rules file through internal/platform/testkit/repofiles. The contract
// sets the token endpoint variables empty for its refresh clause and
// otherwise drives the provider; nothing here touches a cloud or the
// network.
//
// # Dependencies
//
// internal/devtools/lab/managedcloudplatform/provider for the interface,
// internal/devtools/lab/ciidentity for the token endpoint,
// internal/devtools/lab/command for the runner, test/lab/deployment for
// the worker installations RunFederation asks about, and internal/platform/testkit/repofiles.
package providertest
