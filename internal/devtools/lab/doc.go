// Package lab is infraweave-lab, the developer command that reads the lab's
// suites and, as the later commands land, runs them. Its suites and the
// acceptance partitions come from test/lab/suite, the definition the
// acceptance harness places scenarios by, so the two never disagree.
//
// The commands:
//   - suite list prints every suite with its target, partition, tags and
//     clouds;
//   - suite show <suite> prints one suite's definition as YAML, with its
//     partition's selecting tags, its platform cloud and its file's digest;
//   - matrix prints the acceptance CI matrix as compact JSON, native and
//     every pull request partition, byte for byte as
//     test/acceptance/cmd/fips-matrix prints it.
//
// The root cancels the command's context on an interrupt or SIGTERM.
// Settings come from flag > INFRAWEAVE_LAB_* environment > the --config
// YAML file, decoded strictly. The subpackages journal and evidence hold
// the run directory's records and what may be published from it.
//
// # Input and output
//
// The commands read the embedded suite files and print to standard output;
// errors go to standard error, prefixed infraweave-lab:. --config names a
// YAML file to read. Nothing is written and nothing touches the network.
//
// # Dependencies
//
// cobra and viper for the command line and its settings, yaml.v3 to print
// a suite, test/lab/suite for the suites and partitions, and
// internal/platform/buildinfo for the version. tools/infraweave-lab runs
// Execute. It may import test/deps and test/lab/suite and nothing else
// under test/.
package lab
