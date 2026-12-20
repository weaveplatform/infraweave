// Package capabilityprofile reads the lab's capability profile files and the
// gherkin placement from test/lab/hosting-environments, the one
// definition that infraweave-lab and the acceptance harness share. It is
// public because the harness lives under test/acceptance/internal and the
// lab under internal/devtools: neither may import the other's internal
// packages.
//
// A capability profile file is <hosting-environment>/<name>.yaml: the
// directory is its hosting environment, one of HostingEnvironments, and
// <hosting-environment>/<name> its ID, the key plans, maps, baselines,
// journals and results name it by. A cloud hosting environment's files
// provision their own cloud, and local-machine's never a cloud.
//
// Placement places every scenario: the first placement group, the
// capability profiles' tag groups before the parallel job partitions, that
// lists one of its tags takes it, the fallback parallel job partition takes
// a scenario no group lists, and a tag that is neither listed nor
// non-placing is an error (TestUnitEveryGherkinTagIsPlaced). Every
// definition placed in a capability profile tag group carries its name.
// Each definition names its target, its platform, the Terraform roots it
// applies, its gherkin placement and tag expression and its feature path.
// A cloud hosting environment's environment.yaml is an Environment: its
// ManagedCloudPlatform holds the roots by RootRole in the order a run
// applies them, the worker pool clouds, the bounds within Limits, the
// capability profiles that run on its one deployment, every
// managed-cloud-platform file of its directory, and the Prerequisites a
// run needs outside the clouds, github-app for every run. A
// managed-cloud-platform file names no roots, clouds or bounds: the
// catalogue fills them from its environment, and its Digest covers both
// files. A managed-cloud-platform file may declare Dimensions, the values
// of worker-pool-cloud, version-control-provider, credential-issuing-path
// and run-deploys-into-cloud its gherkin feature scenarios are tagged
// @<dimension>:<value> for; every combination of them is in scope, as
// Combinations lists them, and no key excludes one. A credential-federation
// root names the cloud its relying parties live in as RunDeploysIntoCloud,
// at most one for each cloud, after every worker pool cloud's roots; a
// version-control-provider root names its provider as
// VersionControlProvider, at most one for each, after them too, and keeps
// its state on the local backend, which LocalBackend reports. A root's
// Cloud is that cloud, its provider or its worker pool cloud. The placement
// parallel-job-partitions runs every
// parallel job partition, one CI job each. A platform that runs entirely on
// the runner (local-testcontainers, local-docker-services, local-k3s-cluster) is runner-local: only
// such a definition runs on a pull request. A definition that runs
// go-packages names its platform alone: it runs the TestAcc tests beside
// the code rather than features. OptionalVersionControlProviders names the
// providers whose missing prerequisites skip rather than fail. Decoding is
// strict: an unknown key, a second document, a misplaced file or a value
// outside the schema refuses the catalogue.
//
// # Input and output
//
// Load decodes the files embedded by test/lab/hosting-environments once per
// process; Parse decodes those of any fs.FS. Neither writes anything or
// touches the network.
//
// # Dependencies
//
// yaml.v3 decodes the files and test/lab/hosting-environments embeds them.
// The tests also read test/acceptance/features with the gherkin parser, to
// place every scenario.
package capabilityprofile
