// Package capabilityprofile reads the lab's capability profile files and the
// acceptance partitions from test/lab/hosting-environments, the one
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
// Partitions place every scenario: the first partition, the reserved
// groups before the pull request's, that lists one of its tags takes it,
// the fallback takes a scenario no partition lists, and a tag that is
// neither listed nor exempt is an error (TestUnitFeaturePartitions). Each
// definition names its target, its platform, the Terraform roots it
// applies, its gherkin placement and tag expression, its feature path, and
// for a cross-cloud workers definition its worker pool clouds and bounds
// within Limits. The placement parallel-job-partitions runs every pull
// request partition, one CI job each. A platform that runs entirely on the
// runner (local-testcontainers, local-docker-services, local-k3s-cluster) is runner-local: only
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
