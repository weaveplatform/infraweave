// Package google checks the Google Cloud prerequisites for the managed cloud lab.
//
// # Input and output
//
// The provider checks access to the explicit project, regional vCPU headroom
// and the status of a borrowed GKE cluster. Errors identify the failed check.
//
// # Dependencies
//
// The authenticated gcloud CLI and the cloudplatform provider contract.
package google
