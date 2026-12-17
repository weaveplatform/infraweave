// Package testinfrastructure is what infraweave-lab runs a capability
// profile on. A Provisioner checks its prerequisites and returns the tools it found, which
// result.json records (Preflight), provisions what the
// gherkin feature scenarios run against (Up), hands it to them as a
// deployment manifest (Attach),
// retains evidence of a failed run (Diagnostics) and removes everything
// the run owns (Down). A Finisher also finishes a run between its passing
// gherkin feature scenarios and Down, while what it deployed still runs. A Registry maps
// each capability profile platform of
// test/lab/capabilityprofile to the Provisioner that provides it; a platform without an
// entry cannot run.
//
// # Input and output
//
// The package defines the interface and the registry and does no I/O of
// its own; each Provisioner reads and writes below the run directory Run
// names.
//
// # Dependencies
//
// test/lab/capabilityprofile for the capability profiles and their
// platforms, test/deps for the
// deployment manifest, internal/devtools/lab/journal for the journal and
// cleanup records, and internal/devtools/lab/evidence for progress lines.
package testinfrastructure
