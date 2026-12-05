// Package runstate stores the durable state and recovery inputs of a cloud lab run.
//
// # Input and output
//
// A validated owner ID selects a run prefix in the state bucket. Each
// cloud and Terraform root has its own state, lockfile and private input
// object. The deployment journal uses conditional writes so an old
// snapshot cannot overwrite an update made by another process.
//
// # Dependencies
//
// The AWS SDK uses the state profile independently of the cloud provider
// credentials. Terraform accesses state and locks using the same profile.
package runstate
