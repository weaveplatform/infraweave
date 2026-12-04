// Package deployment defines the private manifest a suite run supplies
// to acceptance tests. It associates services, managed workers, onboarding
// and VCS settings with the suite's platform and owner.
//
// ref: decision 0016
//
// # Input and output
//
// It reads and writes owner-only JSON files. Verification reads Docker
// inspection output and checks the Kubernetes API for cluster readiness
// and namespace ownership.
//
// # Dependencies
//
// test/lab/suite supplies the platform and required sections. The moby
// API types decode Docker inspection results.
package deployment
