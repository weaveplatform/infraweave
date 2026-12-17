// Package acceptancerun runs a capability profile's tests: Build turns a
// definition of test/lab/capabilityprofile and the run's options into one
// go test command, and Lab.Run takes the capability profile through its
// platform around it.
//
// A capability profile that runs gherkin features on local-testcontainers
// runs TestAccFeatures, its coverage and cucumber.json in cover/accept. One
// on any other platform, its own or the one the run names, runs TestE2EFeatures
// against the deployment manifest its platform hands over, its coverage,
// cucumber report and evidence below the run directory.
// go-acceptance-packages, which runs go-packages, runs every TestAcc but
// TestAccFeatures in every package, Go's test cache deciding which run
// again, its coverage in cover/go-acceptance-packages. make accept and make
// accept-go-packages run these capability profiles through infraweave-lab
// run. A run hands the acceptance harness the selected parallel job partition
// or the capability profile's reserved group, its tags narrowed by the
// run's focus, the listed feature files joined by ";", and FIPS and stress settings as the
// Makefile sets them; every variable it sets replaces the inherited one,
// and the rest of the environment passes through.
//
// Lab.Run asks git for the revision, runs the platform's Preflight, Up
// and Attach, writes the manifest, runs the command into an emptied
// coverage directory while copying its output to evidence/acceptance.log,
// finishes a platform that is a testinfrastructure.Finisher once the command has
// passed, and reads the cucumber census. A features run on any platform passes
// only with at least one gherkin feature scenario and every step passed, so
// a skipped or undefined step fails it where go test alone passes, and a run
// of listed features only when every gherkin feature scenario came from the
// list and, without a tag
// expression, every listed feature ran. Diagnostics
// follows a failure and Down every exit once Up provisioned anything;
// result.json records the outcome.
//
// Lab.Profile is the part of Lab.Run that runs one capability profile
// against a manifest already written: Build, the go test and the census
// checks, recorded in the result it is given. A platform that runs
// several capability profiles on one deployment runs each through it,
// with the selection and dimension selections Options carries.
//
// # Input and output
//
// Build reads nothing. Lab.Run runs git, go list and go test through a
// command.Runner, writes the manifest, the log and result.json into the
// run directory, empties and fills the coverage directory, and reads the
// cucumber report. ReadCensus reads one cucumber report. Nothing touches the network but what the tests do.
//
// # Dependencies
//
// test/lab/capabilityprofile for the capability profiles, test/deps for
// the manifest and the image
// pins, and internal/devtools/lab's testinfrastructure, command, journal
// and evidence for the platform interface, the bounded commands,
// result.json and the progress lines.
package acceptancerun
