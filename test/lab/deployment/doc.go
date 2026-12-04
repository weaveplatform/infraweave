// Package deployment reads, validates and verifies the private manifest a
// suite run hands to its acceptance tests. It checks ownership and readiness
// through Docker and the Kubernetes API before a caller borrows the services.
// The manifest also describes managed workers, onboarding and VCS settings.
//
// ref: decision 0016
package deployment
