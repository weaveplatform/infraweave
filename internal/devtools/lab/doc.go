// Package lab is infraweave-lab, the developer command that reads the
// capability profiles under test/lab and runs them. Its capability profiles
// and their parallel job partitions come from test/lab/capabilityprofile,
// the definition the acceptance harness places gherkin feature scenarios
// by, so the two never disagree.
//
// The commands:
//   - capability-profile list prints every capability profile, or one
//     hosting environment's, with its target, platform, gherkin placement,
//     tag expression and worker pool clouds;
//   - capability-profile show --hosting-environment <hosting-environment>
//     --capability-profile <capability-profile> prints one definition as
//     YAML, with its placement's selecting tags and its file's digest;
//   - matrix prints a GitHub Actions matrix from the capability profile
//     files as compact JSON, the only source of a workflow's matrices:
//     matrix parallel-job-partitions (testselection.ParallelJobPartitionMatrix,
//     which the test selection's github-output format shares) every pull request
//     parallel job partition as a shard naming its capability profile and
//     parallel job partition, with the go-acceptance-packages shard first under --fips,
//     and only the parallel job partitions a test selection names under --test-selection, each
//     run whole; matrix capability-profiles
//     (testselection.CapabilityProfileMatrix) the capability profiles of one run
//     trigger cadence, by default the quality gate's; and matrix
//     version-control-providers (testselection.VersionControlProviderMatrix) the
//     runs of a hosted-vcs-providers capability profile, one per
//     provider of the registry, as matrix chat-services
//     (testselection.ChatServiceMatrix) is of a hosted-chat-services one's
//     services;
//   - test selection prints the parallel job partitions, capability profiles,
//     images, FIPS shards and Go jobs a change selects, as JSON of schema
//     3 (the subpackage testselection);
//   - run --hosting-environment <hosting-environment> --capability-profile
//     <capability-profile> runs a capability profile on its provisioned test
//     infrastructure, or on --provisioned-test-infrastructure, and is what make accept and make accept-go-packages
//     call: a capability profile on local-testcontainers through
//     TestAccFeatures, narrowed to one pull request parallel job partition by
//     --parallel-job-partition, any other through TestE2EFeatures against
//     its infrastructure's deployment, and go-acceptance-packages, which runs
//     go-packages, over every package on Go's test cache; --test-selection keeps
//     what a test selection selects, always whole, --features runs exactly the
//     listed feature files, --tags narrows the gherkin feature scenarios,
//     and --fips and --stress set what the Makefile sets (the subpackage
//     acceptancerun);
//   - maps reads -o reads.json --commit <commit> [--base <directory>]
//     <directory> merges the reads recorded runs wrote into the read map,
//     with an entry for every tested package; maps fetch -o <directory>
//     <commit> downloads the read map of a commit or its newest first
//     parent that has one, and maps publish -o <directory> --commit
//     <commit> rekeys a landed run's read map to main's commit (the
//     subpackage readmap); maps check fails when the newest read map is
//     stale or misses a tested package of HEAD (the subpackage drift);
//   - misses --results <directory> --base-results <directory> --base
//     <commit> compares a pull request's failed features with their rerun
//     on its base, a feature that fails on both being a confirmed
//     selection miss, with the capability profile, parallel job partition
//     and FIPS mode that ran it, and misses rerun lists the reruns the base needs (the subpackage
//     misses);
//   - up --hosting-environment <hosting-environment> --capability-profile
//     <capability-profile> provisions its infrastructure, or
//     --provisioned-test-infrastructure's, into a
//     new or empty --directory and writes its deployment manifest,
//     removing what it applied when it fails; down --directory removes
//     that deployment and verifies its absence, and verifies it again
//     when run twice; verify --directory checks a deployment's controls
//     without provisioning or destroying anything: readiness, Terraform
//     state ownership and the owner-labelled resources, failing naming
//     the first that fails, and, for a deployment with a cluster, the
//     cluster control the acceptance harness attaches with; down and verify
//     use the infrastructure the manifest names as having deployed it;
//   - controls prints its help; controls kubernetes provisions two
//     owners' deployments of kubernetes-worker-execution on local-k3s-cluster
//     into a new or empty --directory and proves its ownership and
//     readiness failure controls, destroying both on every exit path and
//     writing controls.json (the subpackage localk3scluster);
//   - progress <directory> prints the acceptance progress traces under the
//     directory every 30 seconds, or --once (the subpackage trace).
//   - tunnel install, run, url and stop install, run, read and stop the
//     hosted VCS provider's quick tunnel (the subpackage tunnel); url waits up to
//     --wait, 60s by default, and fails, naming the bound, when the tunnel
//     does not open;
//   - app secret, check and restore set up, check and restore the
//     hosting environment's test GitHub App (the subpackage app, over test/lab/githubapp);
//     check fails, naming the variable at fault, when the App is not ready;
//   - tls issue writes the TLS fixture of a local deployment's Gitea (the
//     subpackage pki);
//   - password hash prints the pbkdf2 or bcrypt hash of the password on
//     standard input (the subpackage password);
//   - changed decides whether a scheduled job has something to run: it
//     finds the job's last pass and reports whether a path, package
//     input, parallel job partition's feature or inputs file it covers changed since
//     (the subpackage changed);
//   - unit runs every TestUnit test, one go test per package on Go's test
//     cache (the subpackages perpackage and mtimes);
//   - bootstrap applies a one-time cloud root on remote state and writes
//     its GitHub environment secrets (the subpackage bootstrap);
//   - fips-gate record writes a FIPS shard's receipt and the revision it
//     tested, and fips-gate check fails unless every FIPS shard the test selection
//     selects passed on the tested source (the subpackage fipsgate);
//   - mtimes sets each tracked file's modification time to a time derived
//     from its content, so Go's test cache hits in every checkout (the
//     subpackage mtimes);
//   - baseline merge merges a run's coverage with main's baseline into the
//     run's baseline, baseline check reads a baseline back before a job
//     uploads it, baseline fetch downloads the baseline main published
//     for a commit, and baseline publish rekeys a landed run's baseline to
//     the main commit it lands as, both with the coverage of the
//     capability profiles no pull request runs (the subpackage baseline);
//   - gocache age sets every cache entry's time two hours back, gocache
//     pack archives the entries a job used or wrote since that, and
//     gocache unpack writes packed entries into a cache (the subpackage
//     gocache);
//   - identifiers mask registers a cloud job's account identifiers as
//     GitHub log masks, and identifiers check fails when a file about to
//     be uploaded holds one (the subpackage identifiers);
//   - issue opens or comments on the issue that tracks a scheduled job's
//     failures (the subpackage issue).
//
// The root cancels the command's context on an interrupt or SIGTERM.
// Settings come from flag > INFRAWEAVE_LAB_* environment > the --config
// YAML file, decoded strictly; test selection's sit under select-tests, so --base,
// INFRAWEAVE_LAB_SELECT_TESTS_BASE and select-tests.base in the file are one setting, and
// the flags of tunnel, app, tls, password, maps, misses, bootstrap,
// fips-gate, changed, baseline, gocache, identifiers and issue sit under their command's
// name, so tunnel url's --session-directory is tunnel.session-directory.
// up, down, verify, controls kubernetes and capability-profile share run's
// section: their --hosting-environment, --capability-profile, --directory
// and --provisioned-test-infrastructure are run.hosting-environment,
// run.capability-profile, run.directory and
// run.provisioned-test-infrastructure, and the local-docker-services and
// local-k3s-cluster infrastructures' --root, --terraform and
// --docker, which all five take, are run.root, run.terraform and
// run.docker. run's and preflight's --capability-profile, a list, is
// run.capability-profiles.
// Credentials and passwords are no setting: the App's come from the
// environment and a password from standard input. The subpackages journal
// and evidence hold the run directory's records and what may be published
// from it; command runs an external command within its bound, terraform
// runs one owned Terraform stage, and kube reads, diagnoses and cleans a
// capability profile's Kubernetes cluster. onboard creates and removes a
// deployed platform's test organizations, accounts, run space and keys
// through its public API. testinfrastructure is what a capability profile
// runs on, and run's
// Registry holds localtestcontainers, localdockerservices, localk3scluster,
// hostedvcsproviders and hostedchatservices, the subpackages that provision
// the local-testcontainers, local-docker-services, local-k3s-cluster,
// hosted-vcs-providers and hosted-chat-services infrastructures; localdockerservices' Deployed is
// the deployedserver subpackage, which deploys the server image on Docker
// services. Every
// command's help says what each flag does, its values, its default and when
// to use it, and the design document describes every
// command; help_test.go holds both to the command tree.
//
// ref: docs/testing/infraweave-lab.md
//
// # Input and output
//
// The commands read the embedded capability profile files and print to standard output;
// errors and run's progress lines go to standard error, prefixed
// infraweave-lab:. --config names a YAML file to read; matrix reads the
// select-tests file --test-selection names. capability-profile and matrix write nothing; test selection runs git, go and gh, and reaches the network to
// fetch the read map. run runs git and go from the repository
// holding the working directory, writes coverage to cover/accept or
// cover/go-acceptance-packages, or below the run directory, and the log and result.json
// to the run directory, by default
// test/acceptance/out/lab/<hosting-environment>/<capability-profile>; on a
// platform that provisions, run, up, down, verify and controls kubernetes run
// Terraform and Docker, and kubectl after a cluster's failure, and write
// the platform's records to that directory; progress reads trace
// files. The tunnel, app and tls commands write the
// owner-only files their subpackages describe; tunnel install downloads
// the pinned cloudflared, tunnel run starts it, and app restore calls the
// GitHub API. maps check runs git, go and gh, and misses reads the results
// it is given; neither writes anything but misses' --output.
// bootstrap runs Terraform and gh and calls AWS and the GitHub API, as
// its subpackage describes.
//
// # Dependencies
//
// cobra and viper for the command line and its settings, yaml.v3 to print
// a capability profile, test/lab/capabilityprofile for the capability
// profiles and parallel job partitions, the subpackages
// app (over test/lab/githubapp), baseline, bootstrap, changed, command,
// deployedserver, drift, evidence, fipsgate, gocache,
// hostedvcsproviders, issue, journal, kube, localdockerservices,
// localk3scluster, localtestcontainers, misses, mtimes, onboard,
// perpackage, pki, password, sel, readmap, acceptancerun, terraform, testinfrastructure,
// trace and tunnel for their commands, test/deps for the
// deployment manifest, and internal/platform/buildinfo for the version.
// tools/infraweave-lab runs Execute. It may import test/deps,
// internal/platform/testkit/repofiles and the packages under test/lab, and nothing else under
// test/.
package lab
