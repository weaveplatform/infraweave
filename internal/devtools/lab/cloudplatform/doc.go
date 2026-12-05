// Package cloudplatform coordinates the managed cloud suites in infraweave-lab.
//
// # Input and output
//
// Preflight takes a suite, its repository, the private input paths and a
// provider for every cloud. It returns the validated inputs for all selected
// clouds together or an error naming the prerequisites that failed.
//
// # Dependencies
//
// The suite catalog in test/lab/suite defines the clouds and resource bounds.
// Each provider supplies the read-only cloud checks.
package cloudplatform
