// Package hostedvcsproviders is the hosted-vcs-providers infrastructure: the
// vcs-provider-integration capability profile run against one live VCS
// provider, which --provider names by the suffix of its
// @version-control-provider: tag. A provider is a package that implements
// Provider and is registered in infraweave-lab's Registry; this package
// holds what every provider shares.
//
// RunSuite owns the whole run. Preflight admits the provider: a missing
// prerequisite fails the run unless the capability profile file lists the
// provider as optional, which skips it, recorded in result.json as skipped and never
// as passed. Then the provider starts (a hosted service checks its setup;
// a container is started on the runner), its webhooks get a path to the
// run (a quick tunnel for a hosted service, the Docker bridge for a
// container), a quick tunnel is proved reachable before any hook points
// at it (its hostname resolves through public resolvers and a probe
// through its public URL arrives at the listener's address, within
// tunnel.ReachBound), its run repositories a day old are swept, and its root
// under test/terraform/hosted-vcs-providers is applied with the run's owner and repository
// suffix, retrying the failures terraform.Retryable finds. Before each plan an
// Adopter names the run's repositories the service holds and the state
// lacks, which its root imports rather than creates. The provider's source
// contract, TestE2E<Provider>SourceContract, runs in its adapter's package, and each
// feature file of Phases runs on a Docker services deployment of its own
// whose manifest carries the vcs section. Every phase runs even after one
// fails.
//
// Down removes what the run made and reads back its absence: each phase's
// Docker services, then the run's hooks (an App's restored from the hook
// journals, a repository hook a failed gherkin feature scenario left detached by applying
// the root without one), the root destroyed once its state names the
// owner, the provider's readback of repositories and hooks, which waits
// for a repository the provider still answers for after its delete, then
// deletes and reports what is left and reads back that delete, the tunnel
// and the container. A
// bridged provider's server is its container, so once the container is
// gone its absence is the readback. Down reads the run from vcs.json and
// deployment.json, so a cleanup in another process resumes where a run
// stopped, and a second cleanup verifies absence again.
//
// A run attached to a cloud deployment, which Settings.Deployment names,
// is one version control provider's phases of a cloud run's
// vcs-provider-integration, which Cloud runs: the provider's webhooks go to
// the deployment's public URL, so no tunnel opens and no Docker services
// start; a provider reaches its Attachable form, when it has one, and a
// provider that runs as a container on the runner after all is refused,
// naming the hosting environment; the root is the cloud run's Stage, held
// to the cloud run's owner, and its repositories' suffix always ends with
// the owner's characters. Each phase runs its feature file against the
// deployment's manifest with the provider's vcs section, its tags
// narrowed by the version-control-provider dimension, and Down destroys
// the root through the Stage before the cloud run tears its deployment
// down. Registry.Admit names, before the cloud run provisions anything,
// every variable a provider lacks.
//
// Call is a provider API call that retries server errors and failed
// connections and never quotes an answer's body; Exists, Delete,
// SweepStale and ReadBack build a provider's sweep and readback on it. A
// hosted provider that is Reapable also lists its sweep without deleting
// and reads back what a sweep deleted, and Registry.StaleSweeps hands
// those sweeps to infraweave-lab reap, which runs them outside any run.
// RunContainer, Gateway, RemoveContainer, Poll, Bundle, Mounted and
// Trusting serve a provider the run starts as a container.
//
// ref: decision 0016
//
// # Input and output
//
// Terraform, the Docker CLI, go and git run through a command.Runner
// within their bounds; the providers' APIs are reached over HTTPS; the
// quick tunnel runs the pinned cloudflared. Below the run directory the
// package writes deployment.json and vcs.json before anything is started,
// provider/ with the provider's private files, its Terraform stage and
// the tunnel's session, hooks/ for the gherkin feature scenarios' hook journals, source/
// with the source contract's coverage and log, a directory for each phase,
// and result.json and cleanup.json; a run attached to a cloud deployment
// writes the phases' manifest.json there too, and its stage lives in the
// cloud run's run directory. A phase that fails after a quick tunnel
// delivered its webhooks keeps the tunnel's cloudflared log and one scrape of
// its metrics in its evidence. A quick tunnel that opens but is never
// proved reachable keeps them in the run's evidence before it is stopped,
// and the error names where. The tunnel's URL and host name are redacted
// as [redacted tunnel host], apart from the credentials. Values the run treats as credentials
// are redacted from every record and, in GitHub Actions, masked in the
// job's log.
//
// # Dependencies
//
// internal/devtools/lab's localdockerservices, acceptancerun, terraform, journal,
// evidence, testinfrastructure, command and tunnel; test/lab/deployment for the vcs
// section and test/lab/capabilityprofile for the platform's name.
package hostedvcsproviders
