// Package aws checks the AWS prerequisites for the managed cloud lab.
//
// # Input and output
//
// The provider checks the caller account, regional service quotas and the
// status of a borrowed EKS cluster. Errors identify the failed check.
//
// # Dependencies
//
// The authenticated AWS CLI and the cloudplatform provider contract.
package aws
