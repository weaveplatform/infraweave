// Package ci holds the GitHub Actions workflows to the catalogue of
// capability profiles and to the shape of the quality gate, by structure
// rather than by the workflows' text. Load parses the workflow files;
// Check applies every rule and returns what breaks each: a pull-request
// capability profile no job runs, a matrix that lists the catalogue by
// hand, a job the gate passes without, a job that runs outside the plan's
// verdict, a Go job off main's cache, a record collected before its
// writer finished, a test job named outside the test taxonomy, a docs
// check that does not run on every pull request, and the rest that Rules
// lists.
//
// # Input and output
//
// Load reads every *.yml at the root of the file system it is given, the
// repository's .github/workflows. Check takes the loaded workflows and a
// capabilityprofile.Catalog and returns its findings, each naming its
// file, job and rule. Nothing is written.
//
// # Dependencies
//
// gopkg.in/yaml.v3 parses the workflows. The plan package supplies the
// gate's jobs, its expression, its outputs and the matrices' membership;
// the lab package supplies the registry of version control providers; and
// test/lab/capabilityprofile supplies the catalogue.
package ci
