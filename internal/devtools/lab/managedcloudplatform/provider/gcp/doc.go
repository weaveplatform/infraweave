// Package gcp is the provider.Provider of the gcp cloud: the gcloud calls
// the managed cloud platform's preflight, run and cleanup decide on,
// issued through provider.CLI. Identity is projects describe, the vCPU
// quota is the region's CPUS quota, one cluster is container clusters
// describe, and an owner's resources are Cloud Asset Inventory's answer to
// a search on the owner label.
//
// Google Cloud cannot label networks, subnetworks, routers, node pools, workload
// identity pools or service accounts, so an owner search never lists them; Present describes each by its ID,
// except a service account, which it finds in its project's listing because
// IAM answers a describe of a deleted account as it answers one the caller
// may not read, and
// UnlabelledKinds names those kinds so a readback checks them without
// naming a cloud. Cloud KMS keeps the record of a destroyed key for good,
// so a key or key ring the search lists is dropped.
//
// The provider is also a provider.Reaper: LabResources lists every labelled
// resource whatever its owner, then attributes the kinds Google Cloud cannot label
// through names and marks derived from an owner a label names, DeletionOrder
// names the kinds Delete removes, and Delete removes one after checking its ID
// against the project, its kind and the owner. A network named for a cluster
// that no known owner derives is listed without an owner and never deleted,
// and so is a credential federation pool, iwfed-<short ID>, of no known
// owner. Each kind declares the permissions its commands need, which the
// reaper's custom role must grant. Cloud KMS is never deleted.
//
// It is also a provider.NodePoolDrainer: DrainNodePools lists the GKE
// clusters labelled with an owner, scales every managed instance group of
// their node pools to 0 and reads each back until it is stable at 0 or
// gone, failing with ErrUnstable, naming each group by zone and name, when
// its context ends first. A group a zone cannot fill otherwise stays
// unstable and holds its node pool's delete. Delete drains a cluster the
// same way before it deletes it. DeclaredVCPUs refuses a node pool of
// fewer than three distinct zones.
//
// It is also a provider.PoolNodeWaiter: PoolNodeSelector selects the
// nodes of the deployment's cluster.node_pool by GKE's NodePoolLabel, since
// GKE creates an autoscaled pool without a node.
//
// It is also a provider.PrincipalSweeper of the service accounts the
// product creates for stacks, iw- and the stack's ULID in lower case:
// Principals lists every service account of the test project and, when the
// identifiers name one, of the integration project, the servers'
// cloud.gcp.project, and the filter admits one only when its ID has that
// form and the ULID's time is before the cutoff. DeletePrincipal checks
// the ID and its project again and deletes it with the command every service account's delete uses, and
// reads the project's listing until it no longer names the account.
//
// Identifiers that name a federation project, the project of the
// credential federation relying parties, extend every search, listing and
// readback to it, for its buckets, workload identity pools and service
// accounts alone; Delete and Present take a pool or a service account of
// that project by its ID.
//
// kubectl reaches the cluster through gke-gcloud-auth-plugin, which
// mints a token from the caller's credentials on each connection. In a job
// the credential file Google Cloud's GitHub Actions auth action writes names GitHub's
// token endpoint as its credential source, so gcloud, the plugin and
// Terraform's provider renew their own tokens: Refresh does nothing and
// Environment returns its input.
//
// FlushCoverage replaces the hosting deployment's Cloud Run revision,
// since Cloud Run has no restart: it sets the server container's
// COVERAGE_GENERATION, waits until the new revision serves all traffic,
// deletes the old one so none of its instances lingers, and waits until
// the bucket holds a new counters file for each instance the old revision
// kept, which each instance's coverage sidecar uploads under
// provider.CoveragePrefix within Cloud Run's ten-second shutdown.
// FetchCoverage downloads and deletes those objects. The service and the
// bucket come from the deployment's platform output. ServerLog reads the
// service's start lines with gcloud logging read. ServerPrincipal and
// WorkerPrincipal are provider.ServerPrincipalOf and
// provider.WorkerPrincipalOf. AuditRecords reads the federation project's
// Data Access audit log entries of the Security Token Service, IAM
// Credentials and Cloud Storage since a time and keeps the
// granted ones whose caller's principal subject or email names a run asked
// for, or whose object's locator is asked for.
//
// # Input and output
//
// gcloud is started through the provider.CLI the provider is given.
// FetchCoverage writes each coverage object below the directory it is
// given. Nothing else does I/O.
//
// # Dependencies
//
// internal/devtools/lab/managedcloudplatform/provider for the interface and
// the CLI, internal/devtools/coverflush for the coverage file names,
// internal/devtools/lab/command for the exit error,
// internal/devtools/lab/journal for the owner label,
// internal/devtools/lab/kube for the cluster credential and oklog's ulid
// for the time an integration account's ID carries, and test/lab/deployment
// for the worker installation whose launchers' principal it names.
package gcp
