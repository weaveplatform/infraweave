// Package suite reads the lab's suite files and the acceptance partitions
// from test/lab/suites, the one definition that infraweave-lab and the
// acceptance harness share. It is public because the harness lives under
// test/acceptance/internal and the lab under internal/devtools: neither may
// import the other's internal packages.
//
// Partitions place every scenario: the first partition, labs before the
// pull request's, that lists one of its tags takes it, the fallback takes
// a scenario no partition lists, and a tag that is neither listed nor
// exempt is an error (TestUnitFeaturePartitions). Each suite names its
// target, its platform, the Terraform roots it applies, the partition and
// tag expression it runs, its features, and for a managed cloud suite its
// clouds, platform cloud and bounds within Limits. A platform that runs
// entirely on the runner (containers, dockerservices, kubecluster) is
// runner-local: only such a suite runs on a pull request. A suite of kind
// packages, native, names its platform alone: it runs the TestAcc tests
// beside the code rather than features. Optional names the providers whose missing prerequisites skip
// rather than fail. Decoding is strict: an unknown key, a second document
// or a value outside the schema refuses the file.
//
// # Input and output
//
// Load decodes the files embedded by test/lab/suites once per process;
// Parse decodes those of any fs.FS. Neither writes anything or touches the
// network.
//
// # Dependencies
//
// yaml.v3 decodes the files and test/lab/suites embeds them. The tests also
// read test/acceptance/features with the gherkin parser, to place every
// scenario.
package suite
