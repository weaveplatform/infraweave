// Package azure is the provider.Provider of the azure hosting environment:
// it reads identity, vCPU quota and use, the AKS cluster and the resources
// an owner's tag names through the Azure CLI, and reaches the cluster with
// an Entra ID token that kubelogin mints on each connection, so no token
// is written to a kubeconfig. Every command names the subscription from
// the identifiers; nothing selects or changes the CLI's default
// subscription.
//
// In a GitHub Actions job that may mint tokens, Refresh writes a federated
// token for the Entra ID token exchange to the token file kubelogin's
// workloadidentity login reads, and signs the CLI in again with it when
// the last sign-in is half an hour old: the CLI caches the assertion it
// was given and fails once that and its access token have both expired.
// Outside a job it does nothing and the CLI keeps the operator's own
// sign-in.
//
// The provider is also a provider.Reaper: LabResources lists every group and
// resource that carries the owner tag whatever its owner, DeletionOrder names
// the kinds Delete removes, and Delete removes one with a fixed command
// sequence. Azure cannot limit a role by tag, so Delete reads a resource's
// tags first and refuses unless its owner tag equals the owner exactly; every
// delete goes through that one check. Each kind declares the ARM actions its
// commands need, which the reaper's role must grant.
//
// A run's worker deployment adds a federated identity credential named
// for its owner to LauncherIdentity, workers-identity/azure's launchers'
// identity, which takes no tags and outlives every run. LabResources,
// Owned and Present read the credentials of that one identity, each whose
// name is a run's owner, and Delete removes one only when its ID names
// that identity and a credential named exactly its owner; it never
// removes the identity.
//
// FlushCoverage restarts the hosting deployment's container app revision:
// each replica's server writes its counters as it exits, and the replica's
// coverage sidecar uploads them to the deployment's blob container under
// provider.CoveragePrefix. It waits until the revision runs its minimum of
// replicas again, each created after the restart. FetchCoverage downloads
// and deletes those blobs as the caller, retrying for two minutes a
// refusal that a role assignment not yet in force explains. The app comes
// from the deployment's inventory, the storage account and container from
// its platform output. ServerLog queries the Log Analytics workspace the
// inventory names, through az monitor log-analytics, for the server
// container's start lines.
//
// # Input and output
//
// az runs through a command.Runner. Refresh asks the job's token endpoint
// for a token over HTTPS and writes it to a file readable by its owner
// alone, below a private directory. FetchCoverage writes each coverage
// blob below the directory it is given.
//
// # Dependencies
//
// internal/devtools/lab/managedcloudplatform/provider for the interface and
// the CLI, internal/devtools/coverflush for the coverage file names,
// internal/devtools/lab/ciidentity for the token endpoint,
// internal/devtools/lab/command for the runner, internal/devtools/lab/evidence
// to scrub failures and internal/devtools/lab/kube for the cluster
// credential.
package azure
