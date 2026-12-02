// Package lab is infraweave-lab, the developer command that reads the lab's
// suites and, as the later commands land, runs them. Its suites and the
// acceptance partitions come from test/lab/suite, the definition the
// acceptance harness places scenarios by, so the two never disagree.
//
// The commands:
//   - suite list prints every suite with its target, platform, partition,
//     tags and clouds;
//   - suite show <suite> prints one suite's definition as YAML, with its
//     partition's selecting tags, its platform cloud and its file's digest;
//   - matrix prints the acceptance CI matrix as compact JSON, native and
//     every pull request partition, byte for byte as
//     test/acceptance/cmd/fips-matrix prints it;
//   - plan prints the tests, features, suites and images a change selects
//     (the subpackage plan).
//
// The root cancels the command's context on an interrupt or SIGTERM.
// Settings come from flag > INFRAWEAVE_LAB_* environment > the --config
// YAML file, decoded strictly; plan's sit under plan, so --base,
// INFRAWEAVE_LAB_PLAN_BASE and plan.base in the file are one setting. The
// subpackages journal and evidence hold the run directory's records and
// what may be published from it; command runs an external command within
// its bound, terraform runs one owned Terraform stage, and kube reads,
// diagnoses and cleans a suite's Kubernetes cluster.
//
// # Input and output
//
// The commands read the embedded suite files and print to standard output;
// errors go to standard error, prefixed infraweave-lab:. --config names a
// YAML file to read. Nothing is written; only plan runs git, go and gh,
// and reaches the network to fetch the selection maps.
//
// # Dependencies
//
// cobra and viper for the command line and its settings, yaml.v3 to print
// a suite, test/lab/suite for the suites and partitions, the subpackage
// plan for the plan command, and internal/platform/buildinfo for the
// version. tools/infraweave-lab runs
// Execute. It may import test/deps and test/lab/suite and nothing else
// under test/.
package lab
