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
// token endpoint for a token. Nothing else does I/O.
//
// # Dependencies
//
// internal/devtools/lab/managedcloudplatform/provider for the interface and
// the CLI, internal/devtools/lab/ciidentity for the token endpoint,
// internal/devtools/lab/command for the exit error, internal/devtools/lab/journal
// for the owner tag and internal/devtools/lab/kube for the cluster
// credential.
package aws
