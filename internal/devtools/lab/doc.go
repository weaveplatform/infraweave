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
//     (the subpackage plan);
//   - tunnel install, run, url and stop install, run, read and stop the
//     VCS lab's quick tunnel (the subpackage tunnel); url waits up to
//     --wait, 60s by default, and fails, naming the bound, when the tunnel
//     does not open;
//   - app secret, check and restore set up, check and restore the GitHub
//     lab's dedicated App (the subpackage githubapp); check fails, naming
//     the variable at fault, when the App is not ready;
//   - tls issue writes the TLS fixture of a lab deployment's Gitea (the
//     subpackage pki);
//   - password hash prints the pbkdf2 or bcrypt hash of the password on
//     standard input (the subpackage password).
//
// The root cancels the command's context on an interrupt or SIGTERM.
// Settings come from flag > INFRAWEAVE_LAB_* environment > the --config
// YAML file, decoded strictly; plan's sit under plan, so --base,
// INFRAWEAVE_LAB_PLAN_BASE and plan.base in the file are one setting, and
// the flags of tunnel, app, tls and password sit under their command's
// name, so tunnel url's --session-directory is tunnel.session-directory.
// Credentials and passwords are no setting: the App's come from the
// environment and a password from standard input. The subpackages journal
// and evidence hold the run directory's records and what may be published
// from it; command runs an external command within its bound, terraform
// runs one owned Terraform stage, and kube reads, diagnoses and cleans a
// suite's Kubernetes cluster.
//
// # Input and output
//
// The commands read the embedded suite files and print to standard output;
// errors go to standard error, prefixed infraweave-lab:. --config names a
// YAML file to read. suite, matrix and plan write nothing; only plan runs
// git, go and gh, and reaches the network to fetch the selection maps.
// The tunnel, app and tls commands write the owner-only files their
// subpackages describe; tunnel install downloads the pinned cloudflared,
// tunnel run starts it, and app restore calls the GitHub API.
//
// # Dependencies
//
// cobra and viper for the command line and its settings, yaml.v3 to print
// a suite, test/lab/suite for the suites and partitions, the subpackages
// plan, tunnel, githubapp, pki and password for their commands, and
// internal/platform/buildinfo for the version. tools/infraweave-lab runs
// Execute. It may import test/deps and test/lab/suite and nothing else
// under test/.
package lab
