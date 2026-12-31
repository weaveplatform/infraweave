// Package azure is the provider.Provider of the azure hosting environment:
// it reads identity, vCPU quota and use, the quota of each node size's
// virtual machine family, the AKS cluster and the resources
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
// was given and, once that has expired, is refused every token it has not
// cached. A command refused so signs in again and runs once more. Outside
// a job neither happens and the CLI keeps the operator's own sign-in.
//
// The provider is also a provider.Reaper: LabResources lists every group and
// resource that carries the owner tag whatever its owner, DeletionOrder names
// the kinds Delete removes, and Delete removes one with a fixed command
// sequence. Azure cannot limit a role by tag, so Delete reads a resource's
// tags first and refuses unless its owner tag equals the owner exactly; every
// delete goes through that one check. Each kind declares the ARM actions its
// commands need, which the reaper's role must grant.
//
// It is also a provider.PrincipalSweeper of the Entra applications the
// product creates for Azure integrations, through Microsoft Graph as the
// CLI's sign-in: Principals lists every application of the tenant, and
// the filter admits one only when its display name starts with
// IntegrationPrefix, Graph names a creation time before the cutoff, and
// its owners include the operator application's service principal, whose
// object ID the identifiers name. DeletePrincipal reads the application and
// its owners again, deletes it only when the filter still admits it, and
// reads it back until Graph answers 404. The delete is Graph's soft delete:
// the application stays in the tenant's deleted items for 30 days, which
// the sweep never calls.
//
// It is also a provider.RoleReporter: CustomRoles lists the custom roles of
// the subscription that a run's hosting root names for its owner.
//
// FlushCoverage restarts the hosting deployment's container app revision:
// each replica's server writes its counters as it exits, and the replica's
// coverage sidecar uploads them to the deployment's blob container under
// provider.CoveragePrefix. It waits until the revision runs its minimum of
// replicas again, each created after the restart. FetchCoverage downloads
// and deletes those blobs as the caller, retrying for two minutes a
// refusal that a role assignment not yet in force explains. The app, the
// storage account and the container come from the deployment's platform
// output. ServerLog queries the Log Analytics workspace the
// inventory names, through az monitor log-analytics, for the server
// container's start lines. ServerPrincipal and WorkerPrincipal are
// provider.ServerPrincipalOf and provider.WorkerPrincipalOf; AuditRecords
// returns provider.ErrNoAuditSource, since an Azure relying party's use is
// proven by its value hash alone.
//
// # Input and output
//
// az runs through a command.Runner. Refresh asks the job's token endpoint
// for a token over HTTPS and writes it to a file readable by its owner
// alone, below a private directory. The principal sweep asks az for a
// Microsoft Graph token and calls Graph over HTTPS with it, following only
// links on Graph's endpoint. FetchCoverage writes each coverage blob below
// the directory it is given.
//
// # Dependencies
//
// internal/devtools/lab/managedcloudplatform/provider for the interface and
// the CLI, internal/devtools/coverflush for the coverage file names,
// internal/devtools/lab/ciidentity for the token endpoint,
// internal/devtools/lab/command for the runner, internal/devtools/lab/evidence
// to scrub failures, internal/devtools/lab/kube for the cluster
// credential and test/lab/deployment for the worker installation whose
// launchers' principal it names.
package azure
