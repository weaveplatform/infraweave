// Package aws is the provider.Provider of the aws cloud: the AWS CLI calls
// the managed cloud platform's preflight, run and cleanup decide on,
// issued through provider.CLI. Identity is sts get-caller-identity, the
// vCPU quota is Service Quotas' running On-Demand Standard instance vCPUs
// with one EKS cluster slot to spare, one cluster is eks describe-cluster,
// and an owner's resources are the Resource Groups Tagging API's answer
// read back from each resource's own service. The tag search lags a
// delete, so a hit of a kind readback.go names counts only when its
// service still reports it; a kind it does not name counts as present.
//
// The provider is also a provider.Reaper: LabResources lists the resources of
// every owner, through the tag search and, since IAM is global and that
// search lists no IAM role and IAM OIDC providers in us-east-1 alone, the
// owner-tagged roles under RolePathPrefix and providers through IAM's own
// listings;
// DeletionOrder names the kinds Delete removes in dependency order,
// and Delete removes one with a fixed command sequence per kind. Delete refuses
// what it cannot attribute to a valid owner in the identifiers' account and
// region, treats a resource its cloud reports as not existing as deleted, and
// returns any other refusal so the resource stays remaining. Each kind declares
// the IAM actions its commands need, which the reaper role must grant.
//
// A job that can mint GitHub tokens lets the CLI, Terraform's provider and
// its S3 backend assume AWS_ROLE_ARN themselves: Environment swaps static
// keys for a web identity token file and Refresh keeps that file holding a
// token that is still valid, since the SDKs read it again whenever their
// session expires. Outside a job the caller's own profile is used.
//
// # Input and output
//
// The aws CLI is started through the provider.CLI it is given; Refresh
// writes one token file in the credentials directory and asks the job's
// token endpoint for a token. Deleting a bucket's objects stages each page
// in a private file in the credentials directory, removed when the command
// ends, since object keys never go in a command's arguments. Nothing else
// does I/O.
//
// # Dependencies
//
// internal/devtools/lab/managedcloudplatform/provider for the interface and
// the CLI, internal/devtools/lab/ciidentity for the token endpoint,
// internal/devtools/lab/command for the exit error, internal/devtools/lab/journal
// for the owner tag and internal/devtools/lab/kube for the cluster
// credential.
package aws
