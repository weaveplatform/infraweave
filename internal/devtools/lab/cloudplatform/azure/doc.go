// Package azure checks the Azure prerequisites for the managed cloud lab.
//
// # Input and output
//
// The provider checks the tenant and subscription, regional vCPU headroom
// and the status of a borrowed AKS cluster. Errors identify the failed check.
//
// # Dependencies
//
// The authenticated Azure CLI and the cloudplatform provider contract.
package azure
