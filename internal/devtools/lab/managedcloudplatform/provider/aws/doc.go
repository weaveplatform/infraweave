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
// listings, and the runs' inline policies on ServerRole, the server role
// that outlives every run, each by its name, which is its run's owner;
// DeletionOrder names the kinds Delete removes in dependency order,
// and Delete removes one with a fixed command sequence per kind. Delete refuses
// what it cannot attribute to a valid owner in the identifiers' account and
// region, treats a resource its cloud reports as not existing as deleted, and
// returns any other refusal so the resource stays remaining. Each kind declares
// the IAM actions its commands need, which the reaper role must grant.
// Delete never removes ServerRole, and removes an inline policy on it only
// when the policy's name is the resource's owner. An inline policy takes
// no tags, so the provider is a provider.Unlabelled of that kind: a
// readback reads each one back with iam get-role-policy.
//
// FlushCoverage stops the hosting deployment's ECS service tasks one at a
// time: each task's server writes its counters as it exits, and the task's
// coverage sidecar uploads them to the deployment's bucket under
// provider.CoveragePrefix. It waits for the task to stop with its sidecar
// exited 0 and for the service to run its desired count again before the
// next. FetchCoverage downloads and deletes those objects. The cluster
// comes from the deployment's inventory, the service and bucket from its
// platform output. ServerLog reads the server container's start lines with
// logs filter-log-events on the log group the inventory names.
// ServerPrincipal and WorkerPrincipal are provider.ServerPrincipalOf and
// provider.WorkerPrincipalOf. AuditRecords looks up the CloudTrail events
// AssumeRoleWithWebIdentity and AssumeRole since a time in the region and
// in us-east-1, where launchers outside AWS sign in. It keeps the granted
// ones whose role session name starts with a run asked for or whose token
// subject names a stack asked for.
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
// ends, since object keys never go in a command's arguments. FetchCoverage
// writes each coverage object below the directory it is given. Coverage
// object keys, which infraweave-lab's own sidecar wrote and which name only a
// task's host name and a coverage file, do go in arguments, and stay out
// of every error.
// Nothing else does I/O.
//
// # Dependencies
//
// internal/devtools/lab/managedcloudplatform/provider for the interface and
// the CLI, internal/devtools/coverflush for the coverage file names,
// internal/devtools/lab/ciidentity for the token endpoint,
// internal/devtools/lab/command for the exit error, internal/devtools/lab/journal
// for the owner tag, internal/devtools/lab/kube for the cluster
// credential and test/lab/deployment for the worker installation whose
// launchers' principal it names.
package aws
