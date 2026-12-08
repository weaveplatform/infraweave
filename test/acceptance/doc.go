// Package acceptance runs the Gherkin features in features/ with godog
// against the binary a user runs. Each area of the product has its
// features in features/<area>/<topic>.feature and its steps in
// internal/steps/<area>, whose Register adds them to every scenario;
// TestAccFeatures hands internal/harness the areas, and the harness gives
// each scenario a World the areas' steps share. No step group reaches
// into another, and no step text matches the steps of two areas.
//
// TestAccFeatures builds cmd/infraweave with coverage once, gives each
// scenario that needs a server its own infraweave all subprocess (or
// scheduler, for a scenario about that mode), reading its listeners from
// the JSON logs on its stdout, and starts the dependencies a selected
// scenario's tags name (@postgres, @objectstore, @oidc, @saml, @vault, @vcs,
// @docker, @terraform, @tofu, @terragrunt) once, on first use, from test/deps. Without a Docker daemon it skips the
// scenarios that need one, unless INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1, which
// fails the run instead. A failed scenario leaves its evidence in
// out/<scenario>/. INFRAWEAVE_ACCEPT_GHERKIN_PLACEMENT selects one placement
// group of test/lab/hosting-environments/gherkin-placement.yaml, which
// internal/harness reads through test/lab/capabilityprofile, and each
// capability profile's run sets it: make accept PARALLEL_JOB_PARTITION=core
// runs the core parallel job partition of product-feature-acceptance through
// infraweave-lab run, and empty runs every scenario outside the capability
// profiles' tag groups. The vcs-provider-integration group holds the
// @vcs-provider-integration scenarios, which reach the real VCS providers
// only vcs-provider-integration's run provisions, and which every other run
// excludes; likewise the scim-protocol-compliance group holds the
// @scim-protocol-compliance scenario, which runs scim2-tester against
// /scim/v2 in the optional SCIM compliance job.
// INFRAWEAVE_ACCEPT_TAGS narrows a run further, as the vcs platform does to
// one provider's @version-control-provider: tag, with a Cucumber tag
// expression such as
// "@op:a or (@op:b and not @quarantine)"; godog's ",", "&&" and "~" mean
// or, and and not there too. INFRAWEAVE_ACCEPT_FEATURES lists the feature
// directories and files to read, joined by ";" on every operating system. A run
// narrowed by either that selects no scenario fails, naming both.
// INFRAWEAVE_ACCEPT_FEATURE_COVERAGE=1 gives each feature's processes a
// GOCOVERDIR of their own below the coverage directory, from which
// infraweave-lab run --record-features writes the feature map.
// TestE2EFeatures runs the same features against the deployment of an
// infraweave-lab run, which INFRAWEAVE_LAB_MANIFEST names, on the target
// its capability profile names; without the manifest or a Docker daemon it
// fails rather than skips. TestAccFeatures refuses the manifest, before
// any scenario starts. infraweave-lab's run command runs TestAccFeatures for a
// capability profile on local-testcontainers and TestE2EFeatures for every other. On a deployed target the @target:deployed scenarios run
// against one server at its public URL; a selected scenario that uses a
// process-only step is refused, naming the step, before any starts.
// TestUnitDeployedFeaturesUseNoProcessOnlyStep holds every
// @target:deployed scenario to that; the deployed suite runs them against
// the pull request's own server image, which infraweave-lab deploys and
// onboards on Docker services.
// INFRAWEAVE_ACCEPT_PROGRESS=1 also writes incremental, body-free progress to
// out/progress.jsonl, retaining completed boundaries if the process times out.
//
// TestAccCaptures replays the capture fixtures in test/fixtures/captures
// (LoadCaptures, Replay) against the same binary; a failed expectation is a
// parity bug named by its capture. TestUnitCaptureRedaction fails on a
// fixture that Leaks a credential or a real e-mail address. A capture a
// feature stands in for until it is recorded runs as a skipped subtest.
// TestAccRunnerImages pulls the released runner images by digest and holds
// a container of each to the runner image contract.
// TestAccRuntimeCryptoMode checks the executed application's crypto mode
// and module against the test process and records the verified result for CI.
//
// ref: decision 0016, report 30
//
// # Input and output
//
// It reads features/, test/fixtures/captures, the open-questions register
// in docs/data/open-questions.json, the committed reference and bundle,
// and the runner image definitions in deploy/images; builds and runs
// infraweave and starts containers from pinned images through the Docker
// daemon; and writes godog's cucumber report and the subprocesses'
// coverage to make accept's -test.gocoverdir, cover/accept. The runtime
// check writes runtime-crypto-mode.txt beside that coverage.
//
// # Dependencies
//
// internal/harness runs the scenarios and internal/steps holds each area's
// steps; test/deps starts the containers they need. Every step and every
// capture replay calls the API through pkg/sdk, never the generated client
// beneath it (TestUnitStepsUseTheSDK).
package acceptance
