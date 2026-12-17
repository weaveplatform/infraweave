// Package cloudresources is the bootstrapped-cloud-resources
// infrastructure: a cloud hosting environment's capability profile that
// runs go test functions against the resources of the one-time bootstrap
// roots, such as object-storage-drivers' buckets, signed in as each
// identity its file names. It provisions, hands over and removes nothing:
// Up returns a journal without an owner, so Down is never called, and
// Attach a manifest of schema 0.
//
// The Provisioner is also an acceptancerun.SuiteRunner. Preflight, and
// RunSuite before anything runs, names every variable the file's inputs
// and identities read that is unset or empty, in one error, and fails
// with ciidentity.ErrNoTokenEndpoint outside a GitHub Actions job that may
// mint tokens; neither ever skips. RunSuite then signs in as each identity
// in the file's order through ciidentity.SignIn and runs go test -count=1
// -v -run <run> <path> for each package in the file's order, in the
// repository, with ciidentity.Clean of infraweave-lab's environment, GOWORK=off,
// each input's to=<value of from>, the sign-in's variables and
// INFRAWEAVE_TEST_CLOUD_IDENTITY=<identity>. Each identity is one
// journal.Phase named after it; every package of an identity runs, and a
// failed identity ends the run before the next.
//
// # Input and output
//
// It reads the capability profile definition, the environment it is
// handed and the job's token endpoint, and runs go through infraweave-lab's
// command.Runner. Below the run directory it writes
// profiles/<capability profile>/: each identity's log, <identity>.log,
// which infraweave-lab's output also receives, with the value of every variable
// the file reads replaced by [<variable>]; result.json, the
// journal.Result; and identities.json, each identity's name, cloud and
// the names, never the values, of the variables that held its principal.
// Each identity's token and credentials files lie in sign-in/<identity>,
// outside profiles/, created 0700 and removed once its packages have run.
//
// # Dependencies
//
// internal/devtools/lab/ciidentity signs in, internal/devtools/lab/command
// runs go, internal/devtools/lab/acceptancerun supplies the run and the
// run's options, internal/devtools/lab/journal the records,
// internal/devtools/lab/evidence the redaction and progress lines,
// internal/devtools/lab/testinfrastructure the interface it implements,
// and test/lab/capabilityprofile and test/lab/deployment the definition
// and the empty manifest.
package cloudresources
