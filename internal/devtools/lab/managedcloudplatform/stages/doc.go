// Package stages applies a managed cloud platform run's Terraform roots as
// journalled, owner-labelled stages and runs per-cloud work in parallel
// within the run's bound.
//
// Create writes a new run's journal, refusing a directory that holds one,
// with every stage pending, and mirrors it to the run-state store before
// any apply and at every later write. Engine.Apply renews every
// provider's credentials, then initializes, plans and applies one Stage
// from its own directory on the backend the store gives it, refusing a
// root that declares another: backend "s3" for the S3 store and backend
// "local" for the directory store; a version control provider's stage is
// on the local backend on every store. It records the stage in the journal
// as applying before the apply starts and as applied after it passes; a
// stage that fails or is interrupted stays applying, so its teardown
// reads it back. The store receives the stage's variables before
// init and, on the local backend, its state after every apply, and a copy
// that fails fails the stage. An apply or a destroy whose failure
// terraform.Retryable says a later attempt can pass runs again within the
// stage's bound, except a version control provider's, which its caller
// retries. Engine.StateList and Engine.Values read a
// stage's addresses and outputs back for the run's own use. Engine.Check refuses, before a teardown
// destroys anything, a stage whose state or variables name another owner,
// and Engine.Destroy initializes a stage from its directory, which a fresh
// process rebuilt from the store holds, skips one never applied or empty,
// destroys the rest once their owner is verified and saves a local
// stage's state after the destroy. Each runs a
// function per cloud with at most the bound's parallelism, lets every
// started cloud finish after another fails and starts none once the run is
// cancelled. Engine.Output reads another output of an applied stage;
// it, Outputs and Values renew every provider's credentials first.
// Engine.Interrupt stops every Terraform process group the
// engine started and refuses later ones; Engine.KeepFresh renews
// credentials while the run lasts. Engine.Inventory holds a stage's
// inventory to its shape and to the run's owner. Terraform starts from
// the process's environment without its FIPS settings, WithoutFIPS's
// GOFIPS140 and GODEBUG's fips140, since fips140=only refuses the MD5 the
// S3 backend computes.
//
// The package names no cloud: each comes from a provider.Provider.
//
// # Input and output
//
// A stage reads its root below the engine's Root and writes its variables,
// saved plan, log and, on the local backend, its state in its directory
// below the run directory: hosting/ for the hosting deployment, and
// <cloud>/cluster/ and <cloud>/pool-deployment/ for a worker pool cloud.
// The journal is the run directory's deployment.json. Terraform and the
// providers' credential renewals reach the clouds, and the run-state
// store keeps the copies; progress lines go to the engine's
// evidence.Progress.
//
// # Dependencies
//
// internal/devtools/lab/terraform runs a stage, command tracks and stops
// its processes, journal records it, evidence prints and redacts its
// lines, managedcloudplatform/provider is each cloud and
// managedcloudplatform/runstate keeps the run's state; test/lab's
// capabilityprofile names the root roles and the bounds.
package stages
