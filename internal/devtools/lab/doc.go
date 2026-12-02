// Package lab is infraweave-lab, the developer command that reads the lab's
// suites and runs them. Its suites and the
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
//     (the subpackage plan);
//   - run <suite> runs a suite on its platform, or on --platform: a suite
//     on platform containers through TestAccFeatures as make accept
//     PARTITION=<partition> does, any other through TestE2EFeatures against
//     its platform's deployment, and native, of kind packages, as make
//     accept-native does or over the acc packages of --plan; --features
//     runs exactly the listed feature files, --tags narrows the scenarios,
//     and --fips and --stress set what the Makefile sets (the subpackage
//     scenario);
//   - progress <directory> prints the acceptance progress traces under the
//     directory every 30 seconds, or --once (the subpackage trace).
//
// The root cancels the command's context on an interrupt or SIGTERM.
// Settings come from flag > INFRAWEAVE_LAB_* environment > the --config
// YAML file, decoded strictly; plan's sit under plan, so --base,
// INFRAWEAVE_LAB_PLAN_BASE and plan.base in the file are one setting. The
// subpackages journal and evidence hold the run directory's records and
// what may be published from it; command runs an external command within
// its bound, terraform runs one owned Terraform stage, and kube reads,
// diagnoses and cleans a suite's Kubernetes cluster. platform is what a
// suite runs on, and run's Registry holds one: containers, the subpackage
// of that name.
//
// # Input and output
//
// The commands read the embedded suite files and print to standard output;
// errors and run's progress lines go to standard error, prefixed
// infraweave-lab:. --config names a YAML file to read. plan runs git, go
// and gh, and reaches the network to fetch the selection maps. run runs
// git and go from the repository holding the working directory, writes
// coverage to cover/accept or cover/native, or below the run directory,
// and the log and result.json to the run directory, by default
// test/acceptance/out/lab/<suite>; progress reads trace files. Nothing
// else is written.
//
// # Dependencies
//
// cobra and viper for the command line and its settings, yaml.v3 to print
// a suite, test/lab/suite for the suites and partitions, the subpackages
// plan, scenario, platform, containers and trace for the plan, run and
// progress commands, and internal/platform/buildinfo for the version.
// tools/infraweave-lab runs
// Execute. It may import test/deps and test/lab/suite and nothing else
// under test/.
package lab
