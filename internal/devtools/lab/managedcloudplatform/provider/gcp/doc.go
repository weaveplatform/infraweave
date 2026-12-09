// Package gcp is the provider.Provider of the gcp cloud: the gcloud calls
// the managed cloud platform's preflight, run and cleanup decide on,
// issued through provider.CLI. Identity is projects describe, the vCPU
// quota is the region's CPUS quota, one cluster is container clusters
// describe, and an owner's resources are Cloud Asset Inventory's answer to
// a search on the owner label.
//
// Google cannot label networks, subnetworks, routers or node pools, so an
// owner search never lists them; Present describes each by its ID, and
// UnlabelledKinds names those kinds so a readback checks them without
// naming a cloud. Cloud KMS keeps the record of a destroyed key for good,
// so a key or key ring the search lists is dropped.
//
// kubectl reaches the cluster through gke-gcloud-auth-plugin, which
// mints a token from the caller's credentials on each connection. In a job
// the credential file google-github-actions/auth writes names GitHub's
// token endpoint as its credential source, so gcloud, the plugin and
// Terraform's provider renew their own tokens: Refresh does nothing and
// Environment returns its input.
//
// # Input and output
//
// gcloud is started through the provider.CLI the provider is given. Nothing
// else does I/O.
//
// # Dependencies
//
// internal/devtools/lab/managedcloudplatform/provider for the interface and
// the CLI, internal/devtools/lab/command for the exit error,
// internal/devtools/lab/journal for the owner label and
// internal/devtools/lab/kube for the cluster credential.
package gcp
