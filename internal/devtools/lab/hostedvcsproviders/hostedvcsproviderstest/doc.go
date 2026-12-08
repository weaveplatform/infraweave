// Package hostedvcsproviderstest is the contract every VCS provider of the vcs
// platform passes, against a fake of its API: a provider package's test
// calls Run with its Contract.
//
// The contract holds a provider to its spec and to the rule that a
// missing prerequisite fails a run unless the capability profile lists the provider as
// optional, which skips it, recorded as skipped and never as passed. It
// sweeps only lab repositories a day old, following every page; retries
// transient server errors and fails on persistent ones; and reads back,
// deletes and reports what a destroy left, purging what the provider
// keeps after a delete. A whole run goes from the provider's start, its
// webhook path, its root applied (through two transient failures), its
// source contract and its three feature phases to its cleanup, in order,
// and a cleanup another process resumes from the run's journals leaves
// nothing behind.
//
// Store is the repositories, bin and hooks a provider's fake serves.
//
// # Input and output
//
// The contract runs the provider against its fake through an httptest
// server, and the platform against fakes of docker, terraform, go, git
// and the quick tunnel, in temporary directories. Nothing reaches a
// provider, Docker or the network.
//
// # Dependencies
//
// internal/devtools/lab's hostedvcsproviders, localdockerservices, acceptancerun,
// testinfrastructure, journal, evidence and terraform, test/lab/deployment and
// test/lab/capabilityprofile for the types the platform hands its phases,
// and test/deps for the pinned Terraform release.
package hostedvcsproviderstest
