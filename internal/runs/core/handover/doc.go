// Package handover builds a claimed run's specification, the runs
// domain's side of the worker API's GET /runs/{run}/spec. Service's
// Handover finds the run by its ID alone, as a run token names it, and
// refuses one that is not on a private pool's worker. It reads the run's
// stack, its labels and its space's slug, and the stack's environment,
// opened, sets the run's overrides over it, each in place of the variable
// of its name and unrendered, and renders each other variable's ${{ … }}
// templates against the environment surface: env, the variables as
// saved with the overrides, stack and run. A write-only value, an
// override of a write-only variable, and a value whose template reads a
// write-only variable go into the secrets, with the in-run API token it mints and the run's
// artifact key; every other value, the TF_VAR_infraweave_ variables a
// variable of the same name overrides, the hooks, the runtime
// configuration and the runner image the run or its stack names go into
// the Spec in clear, with StatePath and the stack's ULID as the state
// backend of a stack whose state infraweave keeps. The Spec also names the
// targets of a run claimed from REPLAN_REQUESTED, the stack's well-known
// secret masking and sensitive output upload, the tool its vendor mounts
// at the catalogue's release for the stack's version constraint, for a
// Terragrunt stack the tool its tool setting drives and Terragrunt itself
// at the release its terragruntVersion allows, with runAll from a runtime
// YAML terragrunt block's use_run_all (false when omitted), otherwise the
// stack's useRunAll, and where the run's worker
// fetches its source by Git, whose credential, minted by RunSources
// before the in-run API token, goes into the secrets. The cloud
// credentials BindCredentials binds answer the phase's side of its stack's
// attachments, which Scope picks from the run's type, its state and its
// stack's autodeploy, before the source's credential is minted: each
// computed variable no stack, context or run variable names goes into the
// Spec by name and into the secrets by value when it is a secret, and a
// role the run's worker assumes goes into the Spec's CloudAssumptions,
// the Entra exchange it makes with its own identity into the Spec's
// AzureExchange, and the Google Cloud one into its GCPExchange; a refusal fails the handover. Before them, each upstream
// output the stack references, which Inputs resolves, goes into the Spec
// under its input name unless a stack, context or run variable or one of
// infraweave's own names it, a sensitive one by name and into the secrets
// by value; Inputs' refusal of a missing output fails the handover, and
// the values stay out of the recorded runtime configuration that plan
// policies read. When the run's account has the
// oidc-federation feature, which the features domain decides at each
// handover, the OIDC federation token of the phase the handover starts
// goes into the secrets beside the in-run API token: the access domain
// picks its scope from the run's type, the state and the stack's
// autodeploy, so a tracked run that waits for confirmation plans with a
// read token and its PREPARING_APPLY handover mints a write token. A run
// of an account without the feature, or a parse run, receives none and
// goes on. A constraint no
// listed release meets is a *kernel.Invalid naming the setting it comes
// from. The workers domain seals the secrets to the pool's key.
//
// ref: decision 0008 § "The run specification and its secrets"
// ref: decision 0013 § "Delivery to runs"
// ref: decision 0024 "Surfaces and their variables", "Determinism"
//
// # Input and output
//
// New takes the Store, the stacks domain's Stacks, the access domain's
// Spaces and in-run and federation token minting, the features domain's
// Options and the account's organization, the dependency chain's Inputs,
// the configuration domain's
// Environment and the vendors domain's Catalog; BindExpressions takes the
// expression registry, BindSources the vcs domain's RunSources, and
// BindCredentials the cloud domain's Credentials.
// Handover answers a workersapi.Handover, or workersapi.ErrNotOnWorker,
// or a *kernel.Invalid for a template that fails to render or a version
// that does not resolve.
// The first successful specification fixes the merged hooks, project root,
// named runner image, vendor settings, tool versions and execution flags
// in a runtimeconfig.Record. Later handovers read that record without
// resolving versions again; variables and mounted files are read and
// rendered afresh. The record is committed with the worker's sealed
// answer and rolled back if handover or sealing fails. An unspecified
// image remains nil so account and launcher defaults keep their meaning.
// The first handover reads .infraweave/config.yml at the run's commit,
// unless its label ignores it or its source is a local archive. Versioned
// defaults and the matching entry merge beneath custom trigger input.
// Repository variables join the sealed overrides atomically with the record;
// the record's source YAML redacts their origins and retains unknown diagnostic
// fields. Notices and typed refusals are replayed for the runner to report
// before INITIALIZING can execute a hook or command.
//
// # Dependencies
//
// It imports the access, cloud, configuration, features, runs, stacks,
// vendors and workers api packages, iac/opentofu, iac/terragrunt, iac/version,
// internal/kernel,
// platform/crypt, platform/expr,
// platform/tx and the domain's lifecycle, references and surface packages. The
// domain's root constructs it over the postgres adapter.
package handover
