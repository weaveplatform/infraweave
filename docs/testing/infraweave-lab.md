# infraweave-lab

`TestUnitDesignDocumentDescribesEveryCommand` holds this file to the
command tree, `TestUnitDesignDocumentNamesEverySetting` holds its
[Settings](#settings) to the settings `infraweave-lab` decodes, and
`TestUnitHelpDescribesEveryCommandAndFlag` holds `--help` to the same
standard (`internal/devtools/lab/help_test.go`).

`infraweave-lab` (`tools/infraweave-lab`, logic in `internal/devtools/lab`)
is the one entry point to every acceptance run, locally and in CI:
`make accept` calls it, and no workflow or Make target runs
`go test ./test/acceptance` directly. It selects what a change selects, runs
a capability profile on the infrastructure it needs, provisions and
removes that infrastructure on its own, and prepares the
`hosted-vcs-providers` fixtures. This file is its design: the model it
works in, every command, every setting, when to use what, and the rules
the maintainer has decided. The other pages of this directory say what
each capability profile proves; this file says how the tool runs them.

`infraweave-lab --help` and `infraweave-lab <command> --help` carry the
same descriptions: every command has a description and an example, and
every flag says what it does, its values, its default and when to use it.
Each command's flag table below copies those lines.

## The model

A run is named by its platform hosting environment and its platform
capability profile: `infraweave-lab run --hosting-environment
<hosting-environment> --capability-profile <capability-profile>`. The
capability profile names the provisioned test infrastructure the run
stands up; the gherkin feature scenarios or go test functions it runs
then run against it. The terms are those of
[GLOSSARY.md](../../GLOSSARY.md)'s Testing section.

### Hosting environments

A platform hosting environment is where the infraweave under test runs:
one directory of
[`test/lab/hosting-environments`](../../test/lab/hosting-environments).

| Hosting environment | Directory | Capability profiles today |
|---|---|---|
| `local-machine` | `test/lab/hosting-environments/local-machine` | `chat-service-integration`, `deployed-server-journeys`, `go-acceptance-packages`, `kubernetes-worker-execution`, `policy-workflows`, `product-feature-acceptance`, `scim-protocol-compliance`, `vcs-provider-integration` |
| `aws` | `test/lab/hosting-environments/aws` | `cross-cloud-workers`, `deployed-server-journeys` |
| `azure` | `test/lab/hosting-environments/azure` | `cross-cloud-workers`, `deployed-server-journeys` |
| `gcp` | `test/lab/hosting-environments/gcp` | `cross-cloud-workers`, `deployed-server-journeys` |

`--hosting-environment` takes exactly these four names, which
`capabilityprofile.HostingEnvironments` lists; any other fails, listing
them. A directory holds capability profile files and, for a cloud
hosting environment, its own file, `environment.yaml`
([below](#hosting-environment-files)).

### Capability profiles

A capability profile is one YAML file of a hosting environment's
directory, `<hosting-environment>/<capability-profile>.yaml`. The file's
base name is the capability profile, and
`<hosting-environment>/<capability-profile>` is its ID, the name selects,
maps, baselines, journals and results key it by. The binary embeds the
files, and the acceptance harness reads the same files through
`test/lab/capabilityprofile`, so the tool and the harness never disagree
about which gherkin feature scenarios a capability profile runs. The
files are strict YAML: an unknown key fails every command that reads
them.

| Key | Meaning | Values |
|---|---|---|
| `runs` | what the capability profile runs | empty: gherkin feature scenarios; `go-packages`: on `local-testcontainers`, every `TestAcc` go test function beside the code but `TestAccFeatures` (`go-acceptance-packages`), and on `bootstrapped-cloud-resources` the `packages` it lists |
| `target` | the infraweave the gherkin feature scenarios run against | `process`: built from the checkout and started by the harness; `deployed`: a server the capability profile deploys; empty for `go-packages` |
| `provisionedTestInfrastructure` | what `infraweave-lab` provisions before anything runs ([below](#provisioned-test-infrastructure-and-the-registry)); required | `local-testcontainers`, `local-docker-services`, `local-k3s-cluster`, `hosted-vcs-providers`, `hosted-chat-services`, `managed-cloud-platform` or `bootstrapped-cloud-resources`; a cloud hosting environment's files name one of the last two |
| `terraformRoots` | the Terraform roots the capability profile applies; a change under one selects it. A `managed-cloud-platform` file names none: it applies its hosting environment's `environment.yaml` roots, which `capability-profile show` prints here | repository paths under `test/terraform`, such as `test/terraform/local-docker-services` |
| `gherkinPlacement` | the placement group whose gherkin feature scenarios it runs ([below](#gherkin-placement-and-parallel-job-partitions)) | a capability profile tag group's name, such as `vcs-provider-integration`; `parallel-job-partitions`, every parallel job partition, one CI job each; empty: every gherkin feature scenario outside the capability profile tag groups |
| `gherkinTagExpression` | narrows the placement | a Cucumber tag expression, such as `@policy-workflows` or `@target:deployed and not @cross-cloud-workers` |
| `gherkinFeaturePath` | the feature directory or file | a path relative to `test/acceptance`, such as `features` or `features/workers/cross_cloud_workers.feature` |
| `optionalVersionControlProviders` | version control providers whose missing prerequisites skip their run, reported as skipped, never as passed | provider names, such as `bitbucket-data-center` |
| `packages` | a `bootstrapped-cloud-resources` file's go test functions, each `{path, run}`; required there and refused elsewhere | `path` a clean package path under `./internal/`; `run` an anchored `TestE2E` pattern, such as `^TestE2ES3Cloud$` |
| `inputs` | the variables its go test functions read, each `{from, to}`: `to` takes the value of `from`, which the run reads from its own environment, where the GitHub environment's secret of that name puts it; required there and refused elsewhere | variable names, `^[A-Z][A-Z0-9_]*$`; no `to` twice |
| `identities` | the cloud principals it signs in as, in order, each `{name, aws\|azure\|gcp}`; required there and refused elsewhere | one or two of `writer`, `deleter` and `ci`, each once, with exactly one cloud block, the hosting environment's: `aws: {role, region}`, `azure: {clientId, tenantId, subscriptionId}` or `gcp: {workloadIdentityProvider, serviceAccount}`, each value the name of a variable, never an identifier |
| `postgresNext` | that the nightly next-PostgreSQL run covers the capability profile, with `INFRAWEAVE_POSTGRES=next`; `infraweave-lab matrix postgres-next` prints its matrix from every file that sets it | a local-machine `local-testcontainers` file alone; `{parallelJobPartitions: [...]}` naming, each once, the parallel job partitions of `gherkin-placement.yaml` it runs of a file placed in `parallel-job-partitions`, none for any other file, which runs whole; `packages`, `go list` patterns starting `./`, and `paths`, whose change reruns every file's part of the run |
| `stress` | that the weekly stress run covers the capability profile; `infraweave-lab matrix stress` prints its matrix | a local-machine `local-testcontainers` file placed in `parallel-job-partitions` alone; `{parallelJobPartitions: [...]}` naming, each once, the parallel job partitions of `gherkin-placement.yaml` it runs |
| `vendorsUpstream` | the go test function the nightly release index run runs against the vendors' real indexes; `infraweave-lab matrix vendors-upstream` prints its matrix | a local-machine `go-packages` file alone; `{package, test}`: one package, `./<path>`, and a `TestAcc` function |

`infraweave-lab capability-profile list` prints them all and
`capability-profile show` one, with its SHA-256 digest, which a deployment
journal records. A `managed-cloud-platform` file's digest covers its own
bytes followed by its `environment.yaml`'s, so a change of the bounds a
reviewer approved changes the digest a run journals.

### Hosting environment files

Each cloud hosting environment's directory holds `environment.yaml`,
whose `managedCloudPlatform` key describes the one deployment every
`managed-cloud-platform` capability profile of the directory runs on.
`local-machine` has none. The file is strict YAML, and
`test/lab/capabilityprofile` refuses it, naming the file and the key, when
any rule below breaks.

| Key, below `managedCloudPlatform` | Meaning | Values |
|---|---|---|
| `roots` | the Terraform roots, in the order a run applies them; the capability profiles' `terraformRoots` are their paths | `runner-services` (the runner's Docker services) and `hosting-deployment` once each, without `workerPoolCloud`; then for each worker pool cloud a `worker-cluster` before its `worker-pool-deployment`, each naming the cloud in `workerPoolCloud`; then any `credential-federation` root, naming its cloud in `runDeploysIntoCloud`, and any `version-control-provider` root, naming its provider in `versionControlProvider` as its `@version-control-provider:` tag's suffix; every `path` clean, repository-relative and without `..` |
| `workerPoolClouds` | the clouds whose worker pools attach to the platform, whichever cloud hosts it | `[aws, azure, gcp]`, in that order |
| `bounds` | the resource, cost and time limits a reviewer approves before billable provisioning | `parallelism`, `ttlMinutes`, `vcpus`, `poolCapacity`, `provisionSeconds`, `readinessSeconds` and `cleanupSeconds`, each an integer within `capabilityprofile.Limits`, where `readinessSeconds` is at least `capabilityprofile.MinReadinessSeconds`, 930, to outlast the 900 seconds a resolver may cache the deployment's new name as absent on Route 53; `TestUnitCloudHostingEnvironmentsKeepTheApprovedBounds` pins the committed values |
| `capabilityProfiles` | the capability profiles that run on the deployment | at least one, none repeated: every `<name>.yaml` of the directory whose infrastructure is `managed-cloud-platform`, and nothing else |
| `prerequisites` | what a run needs outside the clouds before it starts; `name`, and optionally `capabilityProfiles`, the listed profiles it applies to, every run when empty | `github-app` (every run: the source repository is cloned through the hosting environment's test GitHub App), `gitlab-token`, `server-cloud-trust` or `launcher-cloud-identity`, none repeated; `github-app` is required and names no capability profile |

The file names no App and no secret: `github-app` in
`aws/environment.yaml` means the App of `aws`, which the run's
credentials select, so the three files carry the same line. A
`managed-cloud-platform` capability profile file that sets
`terraformRoots`, `workerPoolClouds` or `bounds` is refused; no other file
sets the last two either.

### Gherkin placement and parallel job partitions

`test/lab/hosting-environments/gherkin-placement.yaml` is no capability
profile: it places each gherkin feature scenario in one placement group,
the first that lists one of its tags.

| Key | Holds |
|---|---|
| `capabilityProfileTags` | the groups named after the one capability profile that runs each: `vcs-provider-integration`, `chat-service-integration`, `kubernetes-worker-execution`, `cross-cloud-workers` and `scim-protocol-compliance`, each with its tag (`@vcs-provider-integration` and so on); no parallel job partition runs their gherkin feature scenarios |
| `parallelJobPartitions` | the pull request's parallel job partitions, in placement order, each one CI job: `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials`, `runs`, `integrations`, `identity` and `core` |
| `fallbackParallelJobPartition` | `core`, which takes every gherkin feature scenario no group lists |
| `nonPlacingTags` | the tags and tag prefixes that place nothing, such as `@case:`, `@version-control-provider:`, `@chat-service:` and `@policy-workflows`; any other tag no group lists fails `TestUnitEveryGherkinTagIsPlaced` |

`local-machine/product-feature-acceptance`, whose `gherkinPlacement` is
`parallel-job-partitions`, runs the parallel job partitions:
`--parallel-job-partition` selects one, and `matrix parallel-job-partitions` prints them as the
CI matrix. [product-feature-acceptance.md](product-feature-acceptance.md) describes them.

### Provisioned test infrastructure and the registry

A capability profile's provisioned test infrastructure is what
`infraweave-lab` provisions before its gherkin feature scenarios start,
and so whether a pull request may run it at all.

| Provisioned test infrastructure | What it provisions | Runs on the runner | In the registry |
|---|---|---|---|
| `local-testcontainers` | nothing: testcontainers starts what each gherkin feature scenario's tags name | yes | yes, `localtestcontainers` |
| `local-docker-services` | Terraform-owned PostgreSQL, RustFS, TLS Gitea and Dex on the runner's Docker, from `test/terraform/local-docker-services`, and for a capability profile of target `deployed` the server image beside them | yes | yes, `localdockerservices` |
| `local-k3s-cluster` | the Docker services and a privileged k3s cluster beside them | yes | yes, `localk3scluster` |
| `hosted-vcs-providers` | one version control provider's repositories, from its root in `test/terraform/hosted-vcs-providers`, its webhook path, its container for GitLab and Bitbucket Data Center, and the Docker services once for each feature file | no | yes, `hostedvcsproviders`, with its five version control providers |
| `hosted-chat-services` | a relay to one chat service, which alone holds its credentials, for `teams` a quick tunnel, and the Docker services | no | yes, `hostedchatservices`, with `slack` and `teams` |
| `managed-cloud-platform` | the platform in the hosting environment's cloud and worker pools in all three clouds | no; its controls run on the fake provider on the runner | yes, `managedcloudplatform`, with the `aws`, `azure` and `gcp` providers |
| `bootstrapped-cloud-resources` | nothing: its go test functions reach the resources of the hosting environment's one-time bootstrap roots, signed in as each identity through the job's GitHub token | no | yes, `cloudresources` |

The registry (`registry` in `internal/devtools/lab/run.go`, a
`testinfrastructure.Registry`) maps each provisioned test infrastructure
to the package that provides it. `run` and `up` refuse an infrastructure
without an entry, naming it. `up` provisions a cloud hosting
environment's capability profile on `managed-cloud-platform`, and refuses
it before anything is provisioned without `--cloud-inputs`,
`--worker-artifacts`, `--server-image` and `--run-state`, naming each one
missing. The test selection's selection keeps its own
table of those packages (`infrastructurePackages` in
`internal/devtools/lab/testselection/select.go`), and fails on an infrastructure it
lacks. Every provided infrastructure does the same five things in order:
Preflight checks the prerequisites and applies nothing when one is
missing; Up provisions; Attach writes the deployment manifest from the run and the
journal Up returned; Diagnostics
keeps evidence of a failure; Down removes everything the run owns and
verifies its absence.

A capability profile on `local-testcontainers` runs `TestAccFeatures`,
which refuses a deployment manifest; one on any other infrastructure runs
the same feature files through `TestE2EFeatures` against the deployment.
That is the only path from a manifest to the gherkin feature scenarios.
`--provisioned-test-infrastructure` on `run` and `up` replaces the
capability profile's.

#### The clouds of `managed-cloud-platform`

`internal/devtools/lab/managedcloudplatform` holds what
`managed-cloud-platform` is built from. The
hosting root it applies runs Dex, the deployment's identity provider,
beside the server. Each cloud is reached through one interface,
`provider.Provider` in
`internal/devtools/lab/managedcloudplatform/provider`, which names no
cloud. A readback that cannot reach the cloud returns
`provider.ErrUnavailable`, which cleanup never reads as absent. The `aws`,
`azure` and `gcp` adapters are packages of their own, and
`provider.Registry` maps each cloud ID to its adapter. `cloudProviders`
in `internal/devtools/lab/cloudproviders.go`, the one file outside the
adapters that names a cloud, registers all three.

`managedcloudplatform/inputs` reads what a run starts from, naming no
cloud either: each cloud's private inputs file, which `--cloud-inputs`
names, and the release pins of `--worker-artifacts`, `--server-image` and
the checkout's `HEAD`. It refuses every input the tool sets itself, and
its errors name keys, never values. The file's keys are in
[provisioned-test-infrastructure.md](provisioned-test-infrastructure.md#inputs).
`run`, `up`, `verify` and `down` refuse them, and `--job-timeout-minutes`,
on every other provisioned test infrastructure, and `verify` and `down`
on the journal of one.

| Method | What it answers | Implemented by |
|---|---|---|
| `ID`, `TerraformName` | the cloud ID, and the `cloud.provider` value its roots validate | `aws`, `azure`, the fake |
| `Tools` | the executables preflight requires on `PATH` | `aws`, `azure`, the fake |
| `IdentifierKeys` | the identifiers the cloud's inputs carry; `provider.CheckIdentifiers` refuses a missing, malformed or unknown one, naming keys only | `aws`, `azure`, the fake |
| `Environment` | the environment Terraform and the cloud's CLIs start with, never without `PATH` and `HOME` | `aws`, `azure`, the fake |
| `Refresh` | renews the credentials from GitHub's token endpoint (`ciidentity`); a no-op outside a job with `id-token: write` | `aws`, `azure`, the fake |
| `VerifyIdentity` | whether the caller's credentials resolve to the identifiers | `aws`, `azure`, the fake |
| `AvailableVCPUs` | the regional vCPU quota's headroom | `aws`, `azure`, the fake |
| `DeclaredVCPUs` | the vCPUs the cluster inputs, the worker cluster stage's variables, declare, read in preflight before anything is applied, or "not declared", never a guess | `aws` answers not declared; `azure` reads the cluster inputs' `node_pools`, `gcp` their `node_pool` and the fake their `vcpus` |
| `RunningVCPUs` | the vCPUs an owner's instances run | `aws`, `azure`, the fake |
| `Cluster`, `ClusterID`, `ClusterCredential` | one exact cluster's state (absent, not ready, ready), its ID, and the token command kubectl runs for it | `aws`, `azure`, the fake |
| `Owned` | the resources whose tags or labels name an owner | `aws`, `azure`, the fake |
| `Present` | one resource read back by its kind and ID, for a kind the owner search cannot see or still lists after a delete | `aws`, `azure`, the fake |
| `LabResources`, `DeletionOrder`, `Delete` (`provider.Reaper`) | every owner's resources, the order kinds are deleted in, and the delete | `aws`, `azure`, `gcp`, the fake; [`reap`](#infraweave-lab-reap) deletes through them, and reports what a cloud without them holds as remaining |

`provider.CLI` runs a cloud's command line tools, each bounded by
`provider.CommandBound` (60 seconds): a tool that cannot start or does not
answer is unavailable, and a failure's text is scrubbed through the run's
redactor before it is returned.

**The fake.** `provider/fake` is a cloud in a directory: one JSON file per
resource, `<directory>/<kind>/<sanitised id>.json`, holding its kind, ID,
scope, labels and, for a cluster, its state. `fake.Provider` implements
both interfaces over it, with faults a test programs: `Unavailable` (the
next call of a method refuses), `Lag` (a removed resource is still listed
by the next owner searches, as AWS's tag search does), `VCPUs` and `Hide`
(a kind only `Present` reads back, as Google Cloud's unlabelled kinds).
`fake.Terraform` stands in for Terraform under `terraform.Stage`: it
answers `version`, `init`, `plan`, `apply`, `output`, `state list`,
`show` and `destroy` for the fixture roots, writing and removing each
root's resource file and keeping a state file that names its owner, with
the faults `FailApply`, `BlockApply` and `LeaveBehind`. The fixture roots
in `internal/devtools/lab/managedcloudplatform/provider/fake/roots`
(`hosting`, `cluster` and `pool-deployment`) are the same three roots for
real Terraform: they take a stage's variables, print outputs of the real
roots' shapes (`platform` and `inventory`; `cluster`; `hosting`), which
`TestUnitFixtureRootsPrintTheRealOutputShapes` holds to the real roots and
modules, and create and remove the resource files with `terraform_data`
and `local-exec` (a POSIX shell), in the directory
`fake.Provider.Environment` passes as `TF_VAR_fake_cloud_directory`.

**The contract.** `provider/providertest.Run` holds a provider to twelve
clauses, one subtest each: its names, its identifier keys, identity,
quota, the three cluster states and an unavailable readback, the cluster
ID and a token-free credential, the owner search, the readback of one
resource, a refresh outside a job, its environment, and errors that name
no identifier value. `RunReaper` adds the reaper's. A subject stages each
`providertest.Scene`: the fake through its `Cloud` and faults, an adapter
through `providertest.Recorded`, which answers each command line with the
first recorded rule (`{cli, match, stdout, stderr, exit}`) whose tool and
argument substrings match and fails the test on any other. The contract
package is excluded from the coverage gate, as `hostedvcsproviderstest`
is.

### Version control providers

A version control provider is one hosted source control service a
platform reaches: `github`, `gitlab`, `bitbucket-cloud`,
`bitbucket-data-center` or `azure-devops`, the suffix of its
`@version-control-provider:` tag, which `--version-control-provider` and
`optionalVersionControlProviders` take. A provider is required unless its
capability profile lists it under `optionalVersionControlProviders`; an
optional provider whose prerequisites are missing reports as skipped.
`bitbucket-data-center`, which runs only with a licence, is the one
optional provider. A `TestE2E` go test function fails, and never skips,
when any other prerequisite is missing. `local-docker-services` refuses a
capability profile that declares an optional provider, since nothing it
provisions is optional.

### hosted-vcs-providers

`run --hosting-environment local-machine --capability-profile
vcs-provider-integration --version-control-provider <provider>` runs the
version control provider integration against one provider; `vcs-provider-integration.yml` runs it once for
each. The `hostedvcsproviders` package does the
whole run, in order, and the run fails at the first step that fails:

1. **Preflight.** Every prerequisite the provider declares is set, or,
   for a provider the capability profile lists under
   `optionalVersionControlProviders`, the run is skipped: `result.json`
   records `skipped` with the missing secrets and `passed: false`, the
   job summary says so, and `run` exits 0. Then the provider's own check
   (for GitHub, `app check` and the App's live hook against
   `LAB_GITHUB_HOOK_PARKED_URL`) and the Docker services' preflight.
2. **Start.** The journal and `vcs.json` are written first. GitLab and
   Bitbucket Data Center start their container, owner-labelled, under a
   certificate `tls issue`'s fixture signs, and wait for it to answer:
   GitLab's sign-in page, asked for HTML, which is all it serves.
3. **Webhook path.** A hosted provider's webhooks reach the run through a
   quick tunnel the platform opens in process. A session that ends
   without opening, as one does while trycloudflare.com refuses quick
   tunnels, is started again after 15 and then 30 seconds; one that has
   not opened after three sessions fails the run, naming how each
   cloudflared ended. A tunnel that opens is then proved reachable
   before any hook points at it: within 10 minutes its hostname must
   resolve through the DNS-over-HTTPS APIs of 1.1.1.1 and 8.8.8.8, and
   a probe sent to its public URL must be recorded by a listener
   `infraweave-lab` holds on the tunnel's origin, `127.0.0.1:8765`. One that does
   not fails the run, naming the hostname and each check that never
   passed. A container reaches the listener over the Docker bridge's
   gateway.
4. **Sweep.** A hosted provider's `infraweave-lab-` repositories more than
   a day old, which an interrupted run left, are deleted; Azure DevOps's
   are purged from its recycle bin too.
5. **Apply.** The provider's root,
   `test/terraform/hosted-vcs-providers/<root>`, applies from its own
   stage in `provider/terraform`, with the run's owner and repository
   suffix in its variables and the provider's credentials in the
   environment, and `infraweave-lab seed-repository` pushes each
   repository's fixed history. A failure
   that names a server error, a reset or timed-out connection or a push
   that ended `(failed)` is applied again, up to three attempts.
6. **Source contract.** `TestE2E<Provider>SourceContract` in the
   provider's adapter package, with its coverage in `source/coverage`.
7. **Features.** `sources.feature`, `provider_webhooks.feature` and
   `provider_feedback.feature`, in that order, each on a Docker services deployment
   of its own in `sources/`, `webhooks/` and `feedback/`, with the
   `@version-control-provider:<provider>` tag. Each deployment's manifest
   carries the `vcs` section, and the gherkin feature scenarios reach the
   provider through `test/lab/vcslive`. Every phase runs even after one
   fails.
8. **Down**, on every exit once anything started: each phase's
   deployment, then GitHub's App hook parked again from the
   gherkin feature scenarios' journals or the hooks a root still holds detached,
   the root destroyed, a readback through the provider's API that neither
   repository remains (asking again every 5 seconds for up to 2 minutes,
   since GitHub still answers for a repository a while after deleting it,
   then deleting and reporting any that does, and purging Azure DevOps's
   recycle bin and its service hook subscriptions to the run's URL), the
   tunnel stopped and the container removed and read back absent.

`down --directory <run directory>` resumes a cleanup from the journals, so
a run cancelled midway is cleaned up by the next `down`.

**Adding a provider.** A provider is a package under
`internal/devtools/lab/hostedvcsproviders/<provider>` that implements
`hostedvcsproviders.Provider`: its `Spec` (its tag name, which also names
its root, its adapter package, source contract test, prerequisites and
delivery), `Check`, `Start`, `Environment`, `Sweep`, `TestEnv`,
`Remaining` and `Stop`, and `hostedvcsproviders.AppHook` or
`hostedvcsproviders.Bridged` when its webhooks are an App's or it runs as
a container. Register it with one line in `vcsProviders` in
`internal/devtools/lab/run.go`. Its package's tests run
`hostedvcsproviderstest.Run` against a fake of its API, which holds it to
the contract every provider passes. Then add its root under
`test/terraform/hosted-vcs-providers` with `owner.tf`, its
`@version-control-provider:<provider>` examples to the three feature
files, and its secrets to `vcs-provider-integration.yml`'s provider job, which
`TestUnitVersionControlProviderJobSetsEveryPrerequisite` holds to its spec;
the job's matrix is `matrix version-control-providers`, which
`TestUnitVersionControlProviderMatrixIsTheRegistry` holds to the registry.

### hosted-chat-services

`run --hosting-environment local-machine --capability-profile
chat-service-integration --chat-service <service>` runs the chat service
integration against one service; `chat-service-integration.yml` runs it
once for each. The `hostedchatservices` package does the whole run:

1. **Preflight.** Every variable the service declares is set, and the
   service itself accepts them. A service the organisation has no licence for
   is skipped, and `result.json` says why. Then the Docker services'
   preflight.
2. **Up.** What an earlier run left at the service is removed, `chat.json`
   names the service, the service is opened for the run, the relay starts on
   a free loopback port, and the Docker services are applied. Opening `teams`
   leads the bot to a quick tunnel, waits until Microsoft's events arrive
   through it, and makes the run's channel.
3. **Features.** The gherkin feature scenarios with the
   `@chat-service:<service>` tag run on that one deployment, whose
   manifest carries the `chat` section. They reach the service through
   `test/lab/chatlive`, which asks the relay.
4. **Down**, on every exit: the relay and the tunnel stop, what the run left
   at the service is removed, and the Docker services are removed.

The relay lives in the process of `run`, so `up` refuses the capability
profile. The commands a run starts get none of the service's variables,
and the run replaces their values in every file it leaves and in what it
prints. `down --directory <run directory>` finishes an interrupted run's
cleanup; it reads the service from `chat.json` and needs the service's
variables.

**Adding a chat service.** A chat service is a package under
`internal/devtools/lab/hostedchatservices/<service>` that implements
`hostedchatservices.Service`: its `Spec` (its tag name and its variables),
`Check`, `Open`, which returns the relay, and `Clean`. Register it with one line in `chatServices`
in `internal/devtools/lab/run.go`, add gherkin feature scenarios tagged
`@chat-service:<service>`, and its settings to
`chat-service-integration.yml`, whose matrix is `matrix chat-services`.

### The run directory and the journal

Every `run` and `up` works in one run directory: `--directory`, new or
empty, or for `run` alone
`test/acceptance/out/lab/<hosting-environment>/<capability-profile>`, emptied first.
An existing directory with anything in it is refused, so a run never
adopts another's resources. An infrastructure that provisions writes,
before anything exists, the journal `deployment.json`, schema 2: the run's
owner, its `hostingEnvironment`, which every journal names and the reader
refuses without, its `capabilityProfile` and the Terraform executable. A
journal whose `kind` is `managed-cloud-platform` leaves `capabilityProfile`
out, since that deployment serves several, and adds its
`provisionedTestInfrastructure`, the capability profile file's digest
(`definitionSHA256`), its bounds' `parallelism` and `cleanupSeconds`, its
`expiresAt`, Dex's `issuer` and each cloud's stages, each `pending`, then `applying` from just before its apply starts and `applied` once it has passed; a stage that failed or was interrupted stays `applying`, so its teardown reads it back. A stage without a worker pool cloud, such as the hosting deployment, is journalled under the hosting environment's cloud. A managed-cloud-platform run mirrors its journal to the run-state store `--run-state` names at every write, the first before any apply, with each stage's variables and, on the local backend, its state beside it; a fresh process that rebuilds the run directory from the store alone writes the journal with `"resumed": true`, which only the local copy carries (see [provisioned test infrastructure](provisioned-test-infrastructure.md#managed-cloud-platform)). `down` and `verify`
take the directory and read the journal, and refuse a journal with a
`kind`. Every file the tool
writes there is readable by its owner alone.

| File | Written by | Holds |
|---|---|---|
| `deployment.json` | `up`, `run` on a provisioning infrastructure | the journal |
| `acceptance.json` | `up`, `run` on a provisioning infrastructure | the deployment manifest |
| `readiness.json` | `local-docker-services` and `local-k3s-cluster` Up | the owned resources and each service's readiness |
| `verify.json` | `verify` | each control and whether it passed |
| `review.json` | `preflight` | what a reviewer reads before approving a cloud run, redacted: the hosting environment, its `environment.yaml` digest and bounds, with what the run requests of them and every bound problem, the release pins, every tool problem, each cloud's roots, inputs, credentials, quota and cluster verdicts, the run state, the test DNS zone, each prerequisite's verdict, `concurrentTotal`: the runs, deployments and worker clusters of every cloud hosting environment at once, and each cloud's worker clusters, vCPUs and pool capacity, which never fails a review, and whether all passed |
| `controls.json` | `controls kubernetes` | the checkout, each failure control that passed, both owners' cleanups and whether all passed |
| `cleanup.json` | `down`, every `run` that provisioned | what Down destroyed and found remaining |
| `result.json` | `run` | the outcome: `capabilityProfile` (the capability profile's ID), revision, dirty tree, passed, Terraform version, `parallelJobPartition`, tags, features, FIPS, images, the census (`gherkinFeatureScenarios` and steps), the error and the cleanup; on `hosted-vcs-providers` also `versionControlProvider`, `skipped` and each phase's outcome, and on `hosted-chat-services` also `chatService` |
| `vcs.json`, `provider/`, `hooks/` | `run` on `hosted-vcs-providers` | the provider's journal, its private files and Terraform stage, and the gherkin feature scenarios' hook cleanup journals |
| `source/`, `sources/`, `webhooks/`, `feedback/` | `run` on `hosted-vcs-providers` | the source contract's log and coverage, and each feature file's run directory |
| `chat.json` | `run` on `hosted-chat-services` | the chat service the run reaches |
| `evidence/` | `run`, a failed `up`, a failed `managed-cloud-platform` run | `acceptance.log`, the cucumber report, and redacted diagnostics such as `terraform.log`; on `managed-cloud-platform` the journal, review, manifest and cleanup record, every started stage's log and outputs, each cluster's Kubernetes state and the runner services' log, laid out in [Evidence of a failed run](provisioned-test-infrastructure.md#evidence-of-a-failed-run) |
| `coverage/` | `run` on a provisioning infrastructure | the covered profiles; `coverage/server` the deployed server's |
| `pki/`, the Terraform stage's files, `bootstrap.log` | `local-docker-services` and `local-k3s-cluster` Up; `local-k3s-cluster` adds the cluster's CA, client identity and kubeconfig under `pki/`, and `deployed-server-journeys` Dex's and the server front's certificates | private inputs; Down deletes the keys, the saved plan and the state backup once absence is verified |
| `server/`, `keys/` | `run` of `deployed-server-journeys` | private inputs: the server's configuration and KEK and Dex's secrets, and the tenants' key files; Down deletes them, and the server image, once absence is verified |
| `hosting/`, `<cloud>/cluster/`, `<cloud>/pool-deployment/` | `run` on `managed-cloud-platform` | each Terraform stage's private files: the hosting deployment's, and each worker pool cloud's worker cluster and pool deployment; a later root role has `<role>/`, or `<cloud>/<role>/` when it belongs to a worker pool cloud |

`run` on `local-testcontainers` writes its coverage and `cucumber.json` to
`cover/accept`, and `run` of `go-acceptance-packages` to
`cover/go-acceptance-packages`, where `make accept` and
`make accept-go-packages` write them.

### Evidence

Evidence is what a run may publish: CI uploads the run directory's
`result.json`, `readiness.json`, `cleanup.json`, `evidence/` and
`coverage/`. Everything published goes through the `evidence` package's
redactor first: account identifiers become their key in brackets, every
secret the run was handed is replaced in its raw, JSON-escaped and base64
forms, and every PEM private key block is removed. Progress lines on
standard error are scrubbed the same way. Terraform state, plans, private
variables and TLS keys never leave the runner.

### The deployment manifest

The deployment manifest, `acceptance.json`, is the one file an
infrastructure hands the gherkin feature scenarios: `TestE2EFeatures`
reads the file `INFRAWEAVE_LAB_MANIFEST` names, and `run` sets that
variable. Its type, its decoder and its validation are in the public
package `test/lab/deployment`, which `infraweave-lab` writes through and
the harness reads through; `test/deps` only starts dependencies. It is
strict JSON, schema 8:

```json
{
  "schema": 8,
  "owner": "iw-lab-<32 hex>",
  "capabilityProfile": "local-machine/policy-workflows",
  "services": {
    "capabilityProfile": "local-machine/policy-workflows",
    "postgres": {"container": "<64 hex>", "dsn": "postgres://..."},
    "objectStore": {"container": "<64 hex>", "endpoint": "http://127.0.0.1:<port>"},
    "gitea": {"container": "<64 hex>", "url": "https://127.0.0.1:<port>", "caFile": "<dir>/pki/gitea-ca.pem"}
  }
}
```

The manifest of `deployed-server-journeys` adds `services.dex`
(`container`, the loopback `endpoint` and the `issuer`),
`services.gitea.networkUrl`, the origin the deployed server reaches Gitea
at on the services' network, and the `platform` section.

The envelope is `schema`, `owner`, `capabilityProfile` and, optionally,
`deployedOn`, the provisioned test infrastructure that deployed the
manifest. `platform` is a section, the deployed infraweave, so the
infrastructure that deployed it has a key of its own. The infrastructure
`deployedOn` names, or the capability profile's when it is absent, decides
exactly which sections the manifest carries, and the decoder and writer
refuse any other section and any unknown key:

| Section | Infrastructures | Holds |
|---|---|---|
| `services` | every one | the Docker services: `capabilityProfile`, the capability profile they were applied for, which their containers' labels name and which differs from the envelope's in a later capability profile of a run that borrows them; PostgreSQL's DSN, the object store's endpoint, Gitea's URL and the file of the CA that issued its certificate (`caFile`), and for `deployed-server-journeys` Dex and Gitea's `networkUrl` |
| `kubernetes` | `local-k3s-cluster` | the k3s container, API endpoint, the owned namespace and the private kubeconfig file |
| `vcs` | `hosted-vcs-providers` | the public webhook URL, the ingress's listen address, the hook journal directory, the provider's Terraform root with its stage's data directory and variables file, and, for GitHub, the App's readiness and parked URL |
| `chat` | `hosted-chat-services` | the chat `service`, the relay's `relayUrl` on loopback, the ID of the `channel` and, for `slack`, that of the acting `member` |
| `workers` | `managed-cloud-platform` | each cloud's worker installation: cluster, namespace, pools, the private kubeconfig file that reaches the cluster and, when its launchers hold one, the cloud `identity` every pool declares |
| `platform` | `local-docker-services` for `deployed-server-journeys`, and `managed-cloud-platform` | the deployed infraweave: provider, public URL, organization, account, and `keyFiles`, each tenant's private API key file; a key never appears in the manifest |
| `sources` | `managed-cloud-platform` | the run's private GitHub repository the gherkin feature scenarios push their source files to: `provider` (`github`), the test organization, the repository's name, `infraweave-lab-<owner>-sources`, and its `url`, `https://github.com/<organization>/<name>.git` |
| `relyingParties` | `managed-cloud-platform`, when the run applied a credential-federation root | each run deploys into cloud's relying parties: `cloud`, `credentialIssuingPath`, `workerPoolCloud` (absent when every pool's), `name`, `expect` (`granted` or `refused`), `grant` (`direct`, `granted-at-run-time` or `never`), `stack`, the `principal` a run presents, and `value`, the readable value's `locator` and its `sha256`, never the value; every `workers` entry then declares an `identity` |
| `federation` | `managed-cloud-platform`, only beside `relyingParties` | the identifiers a grant step needs: `azure`'s `tenantId`, `subscriptionId`, `operatorClientId`, the application owner no step signs in as, and `grantClientId`, the grant principal the grant steps sign in as, from the azure inputs' `grantPrincipal.clientId`; and `gcp`'s `project`; never a secret |

The `platform` section also holds `caFile`, the absolute path of the CA
the harness trusts beside the system roots, and `runSpace`, the run space
onboarding creates, which feature files write as `{space}`; both are
required whenever the section is present. Onboarding signs the test user
in through Dex to create the organization, the account, the run space and
the tenants' keys, as a customer would; the gherkin feature scenarios then
use only the key files.

The manifest of a `managed-cloud-platform` run, which `Attach` builds from
the run's journal and `verify` checks against it, carries `services`,
`workers`, `platform` and `sources` and no `deployedOn`, and, once the run
applied its credential-federation roots, `relyingParties` and `federation`,
which every capability profile's copy carries. `services` is the runner's
services root as its Dex-only stage reported it, with `dex.issuer` the
tunnel's URL the journal records. `workers` has one entry for each worker
pool cloud of the capability profile, in the catalogue's order, each named
by the cloud ID, `aws`, `azure` or `gcp`, never by the module outputs'
provider value, with the cluster the journal records and the namespace, its
UID and the pool names the worker pool deployment reported, and
`kubeconfig`, the absolute path of the cloud's `kubeconfig.json` in the
run directory, which every entry of `aws`, `azure` or `gcp` must name, and
`identity`, when the worker pool deployment reported a launcher identity:
the WorkerPool identity's `provider`, `issuer` and `subject` every pool
declares and `awsPrincipalArn`, the AWS role the launchers present to
AWS, all four required when the entry carries it.
`platform` names the hosting environment's cloud, the deployment's public
URL, the onboarded organization, account and run space, the key files in
the run directory's `onboarding` directory and `privateWorkers`, the
private-workers limit onboarding granted the organization, which the
decoder refuses when it is smaller than the attached pools' capacity: the
hosting environment's `poolCapacity` bound times the number of `workers`
entries. The manifest names key files, so it
is never uploaded as evidence. `Attach` refuses to return a manifest that
the journal contradicts: another owner, a worker pool cloud missing or
twice, a cluster other than the journalled one, another public URL,
another sources repository than the journalled one, or a key file that is
missing or that others can read.

`local-k3s-cluster`'s Attach sets `deployedOn` to `local-k3s-cluster`, so a
cluster deployment carries `services` and `kubernetes` even when
`--provisioned-test-infrastructure` provisioned it, and `down` and
`verify` act through the infrastructure it names; a manifest without it,
or no manifest, as after a failed `up`, is acted on through
`local-docker-services`, whose cleanup is the cluster's too.

### Ownership

Every run has one owner, `iw-lab-` and 32 hexadecimal digits, made fresh for the run and
written to the journal before anything exists. Every resource the run
creates carries it: Docker containers, volumes and networks carry the label `io.infraweave.lab.owner`, and
the Terraform state and variables name it. Cleanup acts only on what
carries the journal's owner, refuses an owner of any other shape before it
reaches a filter, and passes only when it reads back an empty Terraform
state and no resource with the owner's label. A failed cleanup keeps the
journal, so the next `down` can finish it; a second `down` verifies
absence again.

## Commands

| Command | Does | Provisions | Destroys | Network |
|---|---|---|---|---|
| [`capability-profile list`](#infraweave-lab-capability-profile-list) | prints every capability profile | no | no | no |
| [`capability-profile show`](#infraweave-lab-capability-profile-show) | prints one capability profile's file and digest | no | no | no |
| [`matrix`](#infraweave-lab-matrix) | prints a CI matrix of parallel job partitions, capability profiles, version control providers or chat services | no | no | no |
| [`test-selection`](#infraweave-lab-test selection) | prints the parallel job partitions, capability profiles, images, FIPS shards and Go jobs a change selects | no | no | `gh`, for the read map |
| [`unit`](#infraweave-lab-unit) | runs the unit tests, one package at a time on Go's test cache | no | no | no |
| [`run`](#infraweave-lab-run) | runs a capability profile of a hosting environment | on a provisioning infrastructure | what it provisioned, on every exit | what the gherkin feature scenarios reach |
| [`up`](#infraweave-lab-up) | provisions a capability profile's infrastructure | yes | what it applied, when it fails | image pulls |
| [`verify`](#infraweave-lab-verify) | checks a deployment's controls | no | no | the services' and the cluster's loopback ports |
| [`down`](#infraweave-lab-down) | removes a deployment | no | yes | the provider's API, for a `hosted-vcs-providers` run; the service's, for a `hosted-chat-services` run |
| [`reap`](#infraweave-lab-reap) | tears down the cloud runs whose workflow run has ended or whose TTL has passed | no | yes | `gh`, for the workflow runs; the clouds' APIs |
| [`controls kubernetes`](#infraweave-lab-controls-kubernetes) | proves the cluster's two-owner failure controls | two owners' deployments | both, on every exit | image pulls |
| [`progress`](#infraweave-lab-progress) | prints a running acceptance run's progress | no | no | no |
| [`tunnel install`](#infraweave-lab-tunnel-install) | installs the pinned cloudflared | no | no | GitHub, for the release |
| [`tunnel run`](#infraweave-lab-tunnel-run) | runs one quick tunnel until it is stopped | a tunnel | the tunnel, on `stop` | Cloudflare |
| [`tunnel url`](#infraweave-lab-tunnel-url) | prints a session's public URL | no | no | no |
| [`tunnel stop`](#infraweave-lab-tunnel-stop) | stops a session's tunnel | no | the tunnel | no |
| [`app secret`](#infraweave-lab-app-secret) | writes the GitHub App's derived webhook secret | no | no | no |
| [`app check`](#infraweave-lab-app-check) | checks the GitHub App's recorded readiness | no | no | no |
| [`app restore`](#infraweave-lab-app-restore) | restores the App hook a failed run left leased | no | no | GitHub |
| [`tls issue`](#infraweave-lab-tls-issue) | writes a TLS fixture | no | no | no |
| [`password hash`](#infraweave-lab-password-hash) | hashes a password | no | no | no |
| [`seed-repository`](#infraweave-lab-seed-repository) | pushes the fixed history to one empty hosted repository | no | no | the repository's host |
| [`teams-app-package`](#infraweave-lab-teams-app-package) | writes the Teams app package the live chat runs post with | no | no | no |
| [`maps reads`](#infraweave-lab-maps-reads) | merges the recorded reads into the read map, with `main`'s for what the cache replayed | no | no | no |
| [`maps fetch`](#infraweave-lab-maps-fetch) | downloads the read map of one commit's record | no | no | `gh`, for the read map |
| [`maps landed`](#infraweave-lab-maps-landed) | finds the pull-request run that tested the tree a `main` commit holds | no | no | `gh`, for the runs |
| [`maps publish`](#infraweave-lab-maps-publish) | rekeys a landed run's read map to `main`'s commit | no | no | no |
| [`maps check`](#infraweave-lab-maps-check) | fails when the read map `main` published is stale or incomplete | no | no | `gh`, for the read map |
| [`misses`](#infraweave-lab-misses) | confirms a pull request's failed features that fail on its base too as selection misses | no | no | no |
| [`misses rerun`](#infraweave-lab-misses-rerun) | lists the runs the base needs for a pull request's failed features | no | no | no |
| [`bootstrap`](#infraweave-lab-bootstrap) | applies a one-time cloud root and writes its secrets | the root, after you confirm | no | AWS, the root's cloud and GitHub |
| [`fips-gate record`](#infraweave-lab-fips-gate-record) | writes a FIPS shard's receipt | no | no | no |
| [`fips-gate check`](#infraweave-lab-fips-gate-check) | requires every selected FIPS shard to have passed | no | no | no |
| [`mtimes`](#infraweave-lab-mtimes) | sets each tracked file's modification time to a time derived from its content, and every directory's to one fixed time | no | no | no |
| [`changed`](#infraweave-lab-changed) | decides whether a scheduled job has something to run | no | no | `gh`, for the job's runs and the read map |
| [`baseline merge`](#infraweave-lab-baseline-merge) | merges a run's coverage with `main`'s coverage baseline | no | no | no |
| [`baseline check`](#infraweave-lab-baseline-check) | reads a coverage baseline back as a coverage gate reads it | no | no | no |
| [`baseline fetch`](#infraweave-lab-baseline-fetch) | downloads the coverage baseline of a commit's record and joins `main`'s own runs' coverage | no | no | `gh`, for the baselines |
| [`baseline publish`](#infraweave-lab-baseline-publish) | rekeys a landed run's coverage baseline to `main`'s commit and joins `main`'s own runs' coverage | no | no | `gh`, for the runs' coverage |
| [`gocache age`](#infraweave-lab-gocache-age) | sets every Go cache entry's time two hours back | no | no | no |
| [`gocache pack`](#infraweave-lab-gocache-pack) | archives the Go cache entries a job used or wrote | no | no | no |
| [`gocache unpack`](#infraweave-lab-gocache-unpack) | writes archived entries into a Go cache | no | no | no |
| [`gocache wait`](#infraweave-lab-gocache-wait) | waits, within a bound, for `main`'s publish run of a commit to save its go caches | no | no | the GitHub API, for the publish run |
| [`identifiers mask`](#infraweave-lab-identifiers-mask) | registers a cloud job's account identifiers as GitHub log masks | no | no | no |
| [`identifiers check`](#infraweave-lab-identifiers-check) | fails when a file about to be uploaded holds an account identifier, whole or truncated | no | no | no |
| [`issue`](#infraweave-lab-issue) | opens or comments on the issue that tracks a scheduled job's failures | no | no | `gh`, for the issue |
| [`release-check`](#infraweave-lab-release-check) | checks that every cloud capability profile passed on the base of release-please's pull request | no | no | `gh`, for the base's commit statuses |
| [`publications choose`](#infraweave-lab-publications-choose) | chooses the published worker artifacts and server image a cloud run installs, refusing an older publication whose image's inputs changed since, or with `--plan` says whether the run publishes its commit itself | no | no | the GitHub API, for the publishing runs and the run's artifacts |
| [`chat`](#infraweave-lab-chat) | leads a person through a check of the Slack or Teams integration against the real service | containers, two processes and a tunnel on this machine | what it started, on every exit | the service, Cloudflare for the tunnel, image pulls, and HashiCorp for Terraform |

Every command exits 0 when it succeeds and 1 when it fails, after printing
`infraweave-lab: <error>` to standard error; an unknown command, a missing
argument and a setting that does not load fail the same way. No command
has another exit status. Errors and progress lines go to standard
error, output to standard output.

`run`, `up`, `down`, `verify` and `controls kubernetes` find the
repository as the nearest directory at or above the working directory
whose `go.mod` declares `github.com/weaveplatform/infraweave`, and fail
outside one; `test-selection` asks `git` for it.

### `infraweave-lab`

The root prints its help. Its one flag, `--config`, is global: every
command takes it (see [Settings](#settings)). `--version` prints the
build's version and `--help` the help of any command.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--config` | none | YAML file of settings: fips at the top, and the sections select-tests, matrix, unit, run, tunnel, app, tls, password, maps, misses, bootstrap, fips-gate, changed, baseline, gocache, identifiers, issue, status and reap, whose keys are their commands' flag names; run, up, down, verify and preflight read run, and the repeated --capability-profile of preflight and run is run.capability-profiles. | the path of a YAML file. A key that names no setting fails the command. | none; the settings come from flags and INFRAWEAVE_LAB_* variables alone. | to keep settings across commands, such as run.root and run.terraform for up, verify and down; a flag or variable overrides the file. |

```sh
infraweave-lab --config lab.yaml verify
```

### `infraweave-lab capability-profile`

Prints the help of `list` and `show`. Reads the embedded capability
profile files and nothing else, writes nothing and provisions nothing.

```sh
infraweave-lab capability-profile --help
```

#### `infraweave-lab capability-profile list`

Prints one row per capability profile, ordered by hosting environment and
name: hosting environment, capability profile, target (`-` for
`go-acceptance-packages`), provisioned test infrastructure, gherkin
placement (`-` for every gherkin feature scenario outside the capability
profile tag groups), gherkin tag expression and worker pool clouds. Use it
to find the capability profile to run and the infrastructure it
provisions.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--hosting-environment` | `run.hosting-environment` | Platform hosting environment of the capability profile: the directory of test/lab/hosting-environments that holds its file. | local-machine, aws, azure, gcp. | none; every one is listed. | to list one hosting environment's capability profiles alone. |

```sh
infraweave-lab capability-profile list --hosting-environment local-machine
```

#### `infraweave-lab capability-profile show`

Prints one capability profile's file as YAML, with what the file implies:
`hostingEnvironment` and `capabilityProfile`, its directory and name;
`gherkinPlacementTags`, the tags that place a gherkin feature scenario in
its placement (every parallel job partition's for
`parallel-job-partitions`); and `digest`, the SHA-256 of the file, which a
deployment journal records. A missing or unknown hosting environment fails
listing the hosting environments, and a missing or unknown capability
profile the hosting environment's capability profiles.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--capability-profile` | `run.capability-profile` | Platform capability profile to select within the hosting environment: the base name of its file, such as policy-workflows. | a name capability-profile list prints for the hosting environment; a missing or unknown name fails, listing the hosting environment's capability profiles. | none; it is required. | always, with --hosting-environment. |
| `--hosting-environment` | `run.hosting-environment` | Platform hosting environment of the capability profile: the directory of test/lab/hosting-environments that holds its file. | local-machine, aws, azure, gcp. | none; it is required. | always, with --capability-profile. |

```sh
infraweave-lab capability-profile show --hosting-environment local-machine --capability-profile kubernetes-worker-execution
```

### `infraweave-lab matrix`

Prints a GitHub Actions matrix as one line of compact JSON,
`{"include": [...]}`, from the embedded capability profile files. Every
matrix of capability profiles, parallel job partitions, version control
providers and chat services in a workflow, and what each scheduled run
those files declare runs, comes from one of its subcommands, and no
workflow names one in a literal list;
`internal/devtools/lab/ci` holds the workflows to that. `matrix` alone
fails, naming the subcommands.

```sh
infraweave-lab matrix capability-profiles --test-selection test-selection.json
```

### `infraweave-lab matrix parallel-job-partitions`

Prints the matrix of the parallel job partitions: each
parallel job partition of `gherkin-placement.yaml` in placement order, as a shard with
its `shard` name, `capabilityProfile` (`product-feature-acceptance`) and
`parallelJobPartition`, each with a 75-minute job budget, so the Go
deadline of 60 minutes fires first and names the test still running. The
quality gate's `test-selection` job gets the same matrix from `test selection --format github-output`, as its `parallel-job-partitions` output. `--fips`
prints the FIPS jobs' matrix, which puts the `go-acceptance-packages`
shard first, whose `capabilityProfile` is `go-acceptance-packages` and
which names no `parallelJobPartition`.

`--test-selection <test-selection.json>` keeps what a test selection selects: each
parallel job partition the test selection names in `features.parallelJobPartitions`, whose shard
runs it whole, and, under `--fips`, `go-acceptance-packages`, which runs
on Go's cache. Under `--fips`, a test selection that does not select FIPS keeps no
shard. A test selection that selects everything keeps every shard; one that selects
nothing prints `{"include":[]}`, and the workflow starts no job.
`--names` prints each parallel job partition's name on a line of its own
instead, as `make accept` loops over them.
It reads the embedded files and the test selection alone, and writes nothing.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--fips` | `fips` | Print the matrix of the certified FIPS jobs, with the go-acceptance-packages shard first. | true or false. | false: the parallel job partitions alone, as the non-FIPS accept jobs run them. | where a workflow builds the FIPS jobs; it is the fips setting, so INFRAWEAVE_LAB_FIPS or fips in --config sets it too. |
| `--names` | `matrix.names` | Print one parallel job partition name per line in place of the JSON matrix. | true or false. | false: the JSON matrix. | in a shell loop over the parallel job partitions, as make accept runs them. |
| `--test-selection` | `matrix.test-selection` | Test selection file whose selection the matrix keeps. | the JSON file infraweave-lab select-tests printed. | none; every job is kept. | in a pull request's CI, to start only the jobs its change selects. |

```sh
infraweave-lab select-tests > test-selection.json && infraweave-lab matrix parallel-job-partitions --names --test-selection test-selection.json
```

### `infraweave-lab matrix capability-profiles`

Prints the matrix of the capability profiles of one run trigger cadence,
the file's `runTriggerCadence`, in catalogue order, each as
`{"capabilityProfile", "hostingEnvironment", "provisionedTestInfrastructure", "timeout"}`:
the job's budget in minutes is the file's `ttlMinutes` bound, or 30. Of
cadence `pull-request`, the default, it is the quality gate's matrix:
each capability profile of gherkin feature scenarios outside the
parallel job partitions whose target is a process, today
`kubernetes-worker-execution`, `policy-workflows` and
`scim-protocol-compliance`; the gate runs the parallel job partitions,
`go-acceptance-packages` and `deployed-server-journeys` in jobs of their
own. `--test-selection`
keeps those the test selection's capability profile section names; the gate's
`test-selection` job gets the same matrix as its `capability-profiles` output. Of
`nightly-if-changed` or `weekly-if-changed` it lists every capability
profile of that cadence, whatever it runs, and refuses `--test-selection`, which
selects pull request runs alone. `--hosting-environment` keeps one hosting
environment's, and `--names` prints one name per line instead. It reads
the embedded files and the test selection alone, and writes nothing.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--cadence` | `matrix.cadence` | Run trigger cadence whose capability profiles the matrix lists. | pull-request, nightly-if-changed, weekly-if-changed. | pull-request: the quality gate's matrix. | in a scheduled workflow, to list the capability profiles it decides between. |
| `--hosting-environment` | `run.hosting-environment` | Platform hosting environment of the capability profile: the directory of test/lab/hosting-environments that holds its file. | local-machine, aws, azure, gcp. | none; every one is listed. | to list one hosting environment's capability profiles alone. |
| `--names` | `matrix.names` | Print one capability profile name per line in place of the JSON matrix. | true or false. | false: the JSON matrix. | in a shell loop over the capability profiles, as a scheduled workflow's changed job runs them. |
| `--test-selection` | `matrix.test-selection` | Test selection file whose selection the matrix keeps. | the JSON file infraweave-lab select-tests printed. | none; every job is kept. | in a pull request's CI, to start only the jobs its change selects. |

```sh
infraweave-lab matrix capability-profiles --cadence weekly-if-changed --hosting-environment aws --names
```

### `infraweave-lab matrix version-control-providers`

Prints the matrix of a `hosted-vcs-providers` capability profile's runs:
one entry per version control provider of the registry, in its order, as
`{"versionControlProvider", "optional"}`, optional when the capability
profile file lists the provider under `optionalVersionControlProviders`.
`vcs-provider-integration.yml`'s `matrix` job prints it for the provider
job, whose `continue-on-error` reads `matrix.optional`. A capability
profile on any other infrastructure is refused. It reads the embedded
files alone, and writes nothing.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--capability-profile` | `run.capability-profile` | Platform capability profile to select within the hosting environment: the base name of its file, such as policy-workflows. | a name capability-profile list prints for the hosting environment; a missing or unknown name fails, listing the hosting environment's capability profiles. | none; it is required. | always, with --hosting-environment. |
| `--hosting-environment` | `run.hosting-environment` | Platform hosting environment of the capability profile: the directory of test/lab/hosting-environments that holds its file. | local-machine, aws, azure, gcp. | none; it is required. | always, with --capability-profile. |

```sh
infraweave-lab matrix version-control-providers --hosting-environment local-machine --capability-profile vcs-provider-integration
```

### `infraweave-lab matrix chat-services`

Prints the matrix of a `hosted-chat-services` capability profile's runs:
one entry per chat service of the registry, in its order, as
`{"chatService"}`. `chat-service-integration.yml`'s `changed` job prints it
and drops the services with nothing to run. A capability profile on any
other infrastructure is refused. It reads the embedded files alone, and
writes nothing.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--capability-profile` | `run.capability-profile` | Platform capability profile to select within the hosting environment: the base name of its file, such as policy-workflows. | a name capability-profile list prints for the hosting environment; a missing or unknown name fails, listing the hosting environment's capability profiles. | none; it is required. | always, with --hosting-environment. |
| `--hosting-environment` | `run.hosting-environment` | Platform hosting environment of the capability profile: the directory of test/lab/hosting-environments that holds its file. | local-machine, aws, azure, gcp. | none; it is required. | always, with --capability-profile. |

```sh
infraweave-lab matrix chat-services --hosting-environment local-machine --capability-profile chat-service-integration
```

### `infraweave-lab matrix postgres-next`

Prints the matrix of the nightly run on the next PostgreSQL major: in
catalogue order, each local-machine capability profile whose file
declares `postgresNext`, as `{"capabilityProfile",
"parallelJobPartition"}`, once for each parallel job partition its
`postgresNext.parallelJobPartitions` names, or once, with no
parallel job partition, for a capability profile that runs whole. `nightly.yml`'s
`changed` job prints it as its `postgres-next-matrix` output, and the
`postgres-next` job reads `matrix: ${{ fromJSON(needs.changed.outputs.postgres-next-matrix) }}`.
`--names` prints each job as its capability profile and any
` · parallel-job-partition=<name>` on a line of its own instead. It reads
the embedded files alone, and writes nothing.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--names` | `matrix.names` | Print one job per line, its capability profile and any parallel job partition, in place of the JSON matrix. | true or false. | false: the JSON matrix. | to read what the nightly next-PostgreSQL run runs. |

```sh
infraweave-lab matrix postgres-next
```

### `infraweave-lab matrix stress`

Prints the matrix of the weekly run under stress: in catalogue order,
each capability profile whose file declares `stress`, as
`{"capabilityProfile", "parallelJobPartition"}`, once for each
parallel job partition its `stress.parallelJobPartitions` names.
`nightly.yml`'s `changed` job prints it as its `stress-matrix` output,
which the `stress` job reads. It reads the embedded files alone, and
writes nothing.

```sh
infraweave-lab matrix stress
```

### `infraweave-lab matrix vendors-upstream`

Prints the matrix of the nightly run against the vendors' real release
indexes: in catalogue order, each capability profile whose file declares
`vendorsUpstream`, as `{"capabilityProfile", "package", "test"}`.
`vendors-upstream.yml`'s `changed` job prints it, and its `contract` job
runs that go test function of that package. It reads the embedded files
alone, and writes nothing.

```sh
infraweave-lab matrix vendors-upstream
```

### `infraweave-lab select-tests`

Diffs the working tree, or `--head`, against the merge-base of `HEAD` and
`origin/main`, or `--base`, and prints the parallel job partitions
(`features.parallelJobPartitions`), the runner-local capability
profiles (`capabilityProfiles`), the images (`images`: `server`, `worker`
and each `runner-<kind>`, with the runner image matrix in
`runnerImages`), whether FIPS is selected and which Go jobs run
(`tests`, `build`, `lint`) and which checks
run: the workflow lint (`checks.workflows`), the reference check
(`checks.reference`, `make verify-reference`) and the generated check
(`checks.generated`, `make verify-generate`), each with its reasons.
The Go tests carry a mode: `all`, every package on the three systems,
when a path lies in a package's directory or a run-everything rule
fired; `packages`, the packages whose recorded reads match a changed
path, on Linux, when none does; `none` otherwise; with the packages, the
systems and whether `go-acceptance-packages` runs. Which of those
packages run again is Go's test cache's decision. The test selection also labels
the change's `class` (`release-only`, `documentation-only` or empty),
says whether the pull request is release-please's
(`releasePullRequest`, from `--head-ref`), and says what the run is due
to record (`records`: `coverage` and `reads`). It reads the read map
(`reads.json`) of the record of the base, or of the newest of its first
parents that has one, through `gh`, or from `--maps`. A commit's record is
its `selection-maps-<commit>` and `coverage-baseline-<commit>` artifacts
that a run on `main` published, or, on the base and its two first
parents, before the Publish workflow finishes, those the landed pull
request's run uploaded for the merge commit its `test-selection` artifact names,
of the same tree; an artifact that run was not due to record is the
commit's first parent's. A record
older than the base moves the diff's start to its commit, which the
plan's `base` then names, and `unrecorded` and the first line of the text
plan and of `--explain` name the base: no run tested the base's tree, as
for a pull request merged behind `main` or with a red run, or a direct
push, so the test selection selects for its changes as for its own.
In the gate, [`maps wait`](#infraweave-lab-maps-wait) runs first: for a
base whose pull request was merged before its own run passed, it waits,
within `readmap.LandedBound`, for that run to pass and leave the landed
record, and for a base no landed run recorded, for the Publish run of its
push, which runs the gate on it, so the test selection diffs from the
base.

A change it cannot attribute selects everything, naming the rule: `base`,
`head`, `path` (a run-everything path changed), `go-list`, `features` or
`maps`. A parallel job partition is selected whole: the test selection names no
feature. None of these is an error: `select-tests` fails only outside a repository
or when the capability profile files do not load. It runs `git`, `go list`
and `gh`, and writes nothing. `--explain` prints the chain of reasons for
one parallel job partition, capability profile (by ID, such as
`local-machine/policy-workflows`), image, `fips`, Go job, check
(`check:workflows`, `check:reference`, `check:generated`) or path, a
feature file's included, instead of the test selection.

The test selection's JSON, schema 7, and the selection rules are in the
[README's Selection section](README.md#selection).

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--base` | `select-tests.base` | Revision to diff from. | any revision git resolves: a commit, a branch or a tag. One that does not resolve selects everything, with rule base. | the merge-base of HEAD and origin/main. | to select tests against something other than main, such as a stacked branch's parent. |
| `--explain` | none | Print the chain of reasons behind one entry instead of the test selection. | a parallel job partition, such as core; a capability profile; an image; fips, for the FIPS shards; a Go job: tests, build or lint; a check: check:workflows, check:reference or check:generated; or any other path, such as a feature file, for every entry a change to it selected. | none; the test selection prints. | to learn why a change selects something. It is no setting, so no variable or file key sets it. |
| `--format` | `select-tests.format` | Output format. | json prints the test selection, schema 8, for CI to fan out from; text prints the same entries and reasons for a reader; github-output prints one name=value line per output the gate workflow's jobs read, for a GITHUB_OUTPUT file; github-summary prints the test selection's table for a GITHUB_STEP_SUMMARY file. | json | text at a terminal, json in CI, the github formats in the workflow's test selection job. |
| `--head` | `select-tests.head` | Commit to select tests for. go list reads the checked-out packages, so it must be HEAD. | a revision that resolves to the checked-out commit; any other selects everything, with rule head. | the working tree, uncommitted changes included. | in CI, so the test selection names the commit it selected rather than worktree. |
| `--head-ref` | `select-tests.head-ref` | Head branch of the pull request selected, which marks release-please's. | a branch name; one that starts release-please-- sets the test selection's releasePullRequest and the output release-pull-request. It selects nothing. | $GITHUB_HEAD_REF, which GitHub Actions sets on a pull request. | to select tests for a release-please pull request outside its run. |
| `--maps` | `select-tests.maps` | Directory holding the read map, reads.json. | a directory. A read map that does not load selects everything, with rule maps. Any other file in the directory is not read. | none; test selection fetches the `selection-maps-<commit>` artifact with gh for the base, or the newest of its first parents that has one. | offline, in CI after downloading the artifact, or to try a read map you recorded. |
| `--read` | `select-tests.read` | Test selection file to render instead of selecting. | the JSON file infraweave-lab select-tests printed, of schema 8. It cannot be combined with --base, --head, --maps or --explain, which select tests. | none; test selection selects the change. | to render a stored test selection in another format, as CI does to write the outputs and the summary of the test selection it just made. |

`--format github-output` writes, in this order, `everything`, `maps` (the
commit the read map was recorded at, or empty), `parallel-job-partitions`
and `fips-parallel-job-partitions` (matrices, compact JSON), each matrix's `-any`
boolean, `fips`, `capability-profiles` (the matrix `matrix capability-profiles
--test-selection` prints) and its `-any`, `deployed-server-journeys`, `runner-images`
(the runner image matrix, with the keys `kind`, `tag`, `id` and `version`
that `infraweave-image runner matrix` prints) and its `-any`,
`server-image`, `worker-image`, `go-tests`, `go-build`, `go-lint`,
`go-tests-mode` (`all`, `packages` or `none`), `go-tests-packages` (the
package patterns, space-separated), `unit-systems` (the unit jobs'
runner labels, a JSON list), `go-acceptance`, `workflows`, `reference`,
`generated`, `records-coverage`, `records-reads`, `class`,
`release-pull-request` and `skippable`.

```sh
infraweave-lab select-tests --explain features/stacks/destroy.feature
infraweave-lab select-tests --explain check:workflows
infraweave-lab select-tests --head "$GITHUB_SHA" > test-selection.json
infraweave-lab select-tests --read test-selection.json --format github-output
```

### `infraweave-lab unit`

`make test` runs it. It runs
`go test -race -run '^TestUnit' -skip '^TestUnitRepository'` once per
package of `--packages`, a CPU count at a time, each with the module-wide
`-coverpkg` and `-covermode=atomic`, and merges their coverage profiles
into `--profile`. One invocation per package keeps each package's cache
entry keyed on its own test binary: one invocation over many packages with
a module-wide `-coverpkg` keys every package's entry on every package's
coverage metadata, so a change to one package would rerun them all. Go
then reruns only the packages whose test binary, opened files or read
variables changed, and replays the rest, their coverage included. The
tests run without the variables GitHub Actions sets for a run,
`GITHUB_*`, `RUNNER_*` and `ACTIONS_*`, which name the run's ref, branch
and files: Go keys a test on every variable it reads, so with them a
pull request's ref alone would rerun a package. A
package no test links runs on its own and adds its blocks at zero, so the
profile counts every module package. Each package's output prints whole as
it finishes, then one line: `unit: <n> packages, <c> replayed from the
cache, <f> failed`. Every package runs whatever fails; `unit` then fails
naming the failed ones. The repository-wide tests, `TestUnitRepository…`
of `internal/devtools/docscheck`, read the whole tree, so they run once,
in `make docs-check`, and record no reads.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--all` | `unit.all` | Turn Go's test cache off and shuffle the tests: -count=1 -shuffle=on. | true or false. | false: the cache replays every unchanged package. | in a local full run, as make test ALL=1 and make gate do; never in CI. |
| `--fips` | `fips` | Build and run under the certified FIPS 140-3 module: GOFIPS140=certified and GODEBUG=fips140=only, as the Makefile's FIPS=1 sets, on a cache of its own. | true or false. | false. | in the fips-unit job and make test FIPS=1. |
| `--packages` | `unit.packages` | Packages to run, as go list patterns. | space-separated patterns relative to the repository root. | ./..., every package. | to run part of the module, as make test PACKAGES= does. |
| `--parallel` | `unit.parallel` | Packages run at once. | a count; 0 is the number of CPUs. | 0. | to spare a busy machine. |
| `--profile` | `unit.profile` | File the merged coverage profile is written to. | a path, relative to the repository root unless absolute. | cover/unit/coverage.out, where make cover finds it. | to keep a profile apart from make cover's. |

```sh
infraweave-lab unit --packages './internal/devtools/... ./pkg/sdk'
```

### `infraweave-lab run`

`run --hosting-environment <hosting-environment> --capability-profile
<capability-profile>` runs one capability profile and fails unless it
passes. Without `--hosting-environment` it fails listing the hosting
environments, and without `--capability-profile` on `local-machine` the
hosting environment's capability profiles. On a cloud hosting environment
(`aws`, `azure`, `gcp`) without `--capability-profile`, `run` runs the
whole hosting environment on one deployment, as
[below](#a-whole-cloud-hosting-environment) describes.

- A capability profile of gherkin feature scenarios on
  `local-testcontainers` runs `TestAccFeatures`. `--parallel-job-partition`
  narrows one placed in `parallel-job-partitions` to one
  parallel job partition, which is how `make accept PARALLEL_JOB_PARTITION=<name>` runs
  one; without it `local-machine/product-feature-acceptance` runs every
  parallel job partition's gherkin feature scenarios in one `go test`, and
  any other capability profile refuses the flag.
- One on any other infrastructure runs `TestE2EFeatures`: the
  infrastructure's Preflight, Up and Attach, then the
  gherkin feature scenarios against the manifest, then Down on every exit once Up
  provisioned anything, then Diagnostics after a failure.
- `go-acceptance-packages` runs every `TestAcc` go test function but
  `TestAccFeatures` on Go's test cache, one `go test` per package as
  [`unit`](#infraweave-lab-unit) runs them, with only the flags the cache
  accepts, and merges the packages' profiles into
  `cover/go-acceptance-packages/coverage.out`, so Go runs only the
  packages whose inputs changed. A test that builds a program and runs it,
  as the harness builds `infraweave`, stats every main-module file the
  build compiles or embeds through `test/buildinputs`, so the cache keys
  it on the program too. Under `--fips` it then runs
  `TestAccRuntimeCryptoMode` once more with the cache off, writing
  `cover/go-acceptance-packages/runtime-crypto-mode.txt`: a result the
  cache replays writes no file, and `fips-gate record` needs this run's
  application.

With `--test-selection`, a capability profile always runs whole. One placed in
`parallel-job-partitions` runs when the test selection names `--parallel-job-partition`
in `features.parallelJobPartitions`, or, without the flag, when the test selection
names any parallel job partition. Any other runs when the test selection's
`capabilityProfiles` section lists it. One with nothing selected prints
`<capability-profile>: nothing selected: <reason>` and exits 0. A test selection
that selects everything runs every capability profile,
`go-acceptance-packages` always runs whole on Go's cache, and `--test-selection`
with `--features` is refused.

A run of gherkin feature scenarios passes only when at least one ran and
every step passed, so a skipped or undefined step fails it, and with
`--features` only when every one came from the list. `run` prints
`result.json` on standard output.

On `hosted-vcs-providers`, `run` runs the whole of
[the `hosted-vcs-providers` run](#hosted-vcs-providers) for
`--version-control-provider`: the source contract and each feature file
on a deployment of its own. `--tags` narrows every phase beside its
`@version-control-provider:<provider>` tag, and `--features` is refused,
since it runs its three feature files and its coverage is the capability profile's entry of `main`'s baseline.

On `hosted-chat-services`, `run` runs
[the `hosted-chat-services` run](#hosted-chat-services) for
`--chat-service`. `--tags` and `--features` narrow the
gherkin feature scenarios beside its `@chat-service:<service>` tag.

On `bootstrapped-cloud-resources`, `run --hosting-environment <cloud>
--capability-profile object-storage-drivers` provisions nothing. Its
preflight names, in one error, every variable the file's `inputs` and
`identities` read that is unset or empty, and fails outside a GitHub
Actions job with `permissions: id-token: write`; it never skips. Then,
for each identity in the file's order, it signs in through the job's
token endpoint, writing the token and any credentials file into
`sign-in/<identity>` of the run directory, and runs `go test -count=1 -v
-run <run> <path>` for each package, with every ambient cloud credential
removed from the environment, `GOWORK=off`, each input, the sign-in's
variables and `INFRAWEAVE_TEST_CLOUD_IDENTITY=<identity>`. Each identity
is one phase; every package of an identity runs, and a failed identity
ends the run. `profiles/<capability-profile>/` holds each identity's log,
the values of every variable the file reads replaced by `[<variable>]`,
`result.json` and `identities.json`, which names each identity's cloud
and variables and never their values. `--features` and `--tags` are
refused.

`run --hosting-environment local-machine --capability-profile
deployed-server-journeys` builds the pull request's server image with
`-cover`, deploys it beside the Docker services behind an HTTPS front it
serves on loopback, onboards through Dex, and once the
gherkin feature scenarios pass offboards, stops the server and copies its coverage to
`coverage/server`; [deployed-server-journeys](deployed-server-journeys.md) has the
details.

#### A whole cloud hosting environment

`run --hosting-environment <cloud>` without `--capability-profile` runs
every capability profile the hosting environment's `environment.yaml`
lists under `managedCloudPlatform.capabilityProfiles`, in that order, on
one `managed-cloud-platform` deployment: Preflight with only those
capability profiles' prerequisites, Up and Attach once, each capability
profile's `TestE2EFeatures` against the deployment, and Down once. The
shared `acceptance.json` names the first capability profile; each other
one reads a copy in `profiles/<name>/acceptance.json` that names it, so
the acceptance harness runs it on its own target. `--capability-profile <name>` runs that one alone on a
deployment of its own. Several names, repeated or comma separated, run
together on one deployment, in the order `environment.yaml` lists them,
as the whole run does with every capability profile; each must be one
the hosting environment's managed cloud platform lists. A name the
hosting environment does not list is refused before anything is
provisioned, and so are several names on `local-machine`, which runs one
capability profile per run.
[One deployment, every capability profile](provisioned-test-infrastructure.md#one-deployment-every-capability-profile)
has the sequence, the gates between capability profiles and what each
failure costs.

Each capability profile runs in `profiles/<name>/` of the run directory,
with its own `coverage/`, `evidence/acceptance.log`,
`evidence/cucumber.json` and `result.json`, and, when it failed, the
deployment's diagnostics in its `evidence/` and `refusals.json`, what the
clouds and providers refused, without identifiers. After a capability profile
on the deployed target, the run lists the spaces below the run space, and
every kind that keeps a space from being deleted in or below it, with
the `accountAdmin` key and records them, whatever their names, as what a
gherkin feature scenario's cleanup left, each as its kind and name, in
`evidence/<name>/leftovers.json` of the run directory, an empty list when
there are none; any such leftover, or a list that cannot be read, fails
that capability profile. The kinds are stacks, modules, Terraform
providers, contexts, policies, Azure, AWS and version control
integrations, and worker pools, of which only one whose name starts
`acc-` counts, since the run's own are attached there; a test holds the
list to the guards the product refuses a space's deletion with. The
teardown's offboarding records the same in the run space, and those whose
names start `acc-` or `fed-` anywhere else, in every account of every run
organization, in `evidence/leftovers.json` of the run directory before it
deletes them; any it names fails the run once they are deleted, as
[`infraweave-lab down`](#infraweave-lab-down) describes. Beside them:

- `profiles.json` lists each capability profile:
  `[{capabilityProfile, passed, skipped, error, result}]`, `result` its
  `result.json` relative to the run directory;
- `result.json` is the whole run's: one phase for each capability
  profile, with its census, error or skip reason, the cleanup record or
  its error, and `passed` only when every capability profile and the
  teardown passed.

`--coverage` runs the deployment on the `-cover` server and worker
images the `--cover-images` files name, the `images.json` the
`server-image` and `worker-artifacts` publications upload, in place of
`--server-image` and the worker artifacts' `controller_image`; the
bootstrap image stays the release's. Preflight refuses it when either
`-cover` key is missing, naming the publications to dispatch on main for
the commit, and on a hosting environment whose provider does not collect
coverage. Up passes `coverage = true` to every root that declares the
variable. After each capability profile's tests, whatever their outcome,
the hosting cloud's provider restarts the server instances and fetches
what they wrote into `profiles/<name>/coverage/server/<host>/`; each
worker controller Pod the manifest's `workers` reach is archived with
`kubectl exec … infraweave-coverflush archive` in its `coverage`
sidecar into `profiles/<name>/coverage/workers-<worker pool cloud>/<pod>/`; and every
directory below `coverage/` is merged with `go tool covdata merge` into
`cover-<hosting environment>-<name>/` of the run directory, the artifact
`infraweave-lab baseline merge` records as entry
`capability-profile/<hosting environment>/<name>`. Coverage that cannot
be collected fails that capability profile.

`--summary` gets one line for each capability profile,
`<hosting environment> · <capability profile>: passed`, `failed: <first
line>` or `skipped: <reason>`, and one for the cleanup.
`--worker-pool-cloud`, `--credential-issuing-path` and
`--run-deploys-into-cloud` each narrow one capability profile's run and
are refused, before anything is provisioned, without `--capability-profile`
or beside more than one; `--version-control-provider` is refused the same way: each adds
`and @<dimension>:<value>`, its values joined by `or`, to the tag
expression, is recorded in `result.json`'s `narrowed`, and is refused
before provisioning for a value the capability profile's `dimensions`
do not declare, or for `--worker-pool-cloud` on one that declares no
dimensions, a cloud the hosting environment attaches no pools on. `--features` is refused on a cloud hosting
environment: a cloud run's coverage is collected from the deployment.

The variables `run` sets for the acceptance harness
(`INFRAWEAVE_ACCEPT_GHERKIN_PLACEMENT`, `_TAGS`, `_FEATURES`, `_CUCUMBER`,
`_OUT`, `_BINARY`, `INFRAWEAVE_LAB_MANIFEST` and `GOWORK`) replace the
inherited ones; the rest of the environment passes through.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--all` | `run.all` | Turn Go's test cache off and shuffle go-acceptance-packages' tests: -count=1 -shuffle=on. A capability profile of gherkin feature scenarios always runs uncached, so it refuses --all. | true or false. | false: the cache replays every unchanged package. | in a local full run, as make accept ALL=1 and make gate do; never in CI. |
| `--capability-profile` | `run.capability-profiles` | Platform capability profile to select within the hosting environment: the base name of its file, such as policy-workflows. | a name capability-profile list prints for the hosting environment; a missing or unknown name fails, listing the hosting environment's capability profiles. On a cloud hosting environment, names its managed cloud platform lists, repeated or comma separated, run together on one deployment, and a dimension flag is refused beside more than one. | none; on a cloud hosting environment every capability profile its managed cloud platform lists runs on one deployment; elsewhere it is required. | always on local-machine, naming one; on a cloud hosting environment, to run one capability profile alone on a deployment of its own, or several together. |
| `--cloud-inputs` | `run.cloud-inputs` | Private inputs file of each cloud a run on managed-cloud-platform uses: its identifiers and the variables of its worker cluster, worker pool deployment and, on the hosting cloud, hosting deployment roots. | <cloud>=<absolute path>, repeated or comma separated, once for each of the hosting environment's worker pool clouds; each file readable by its owner alone, as docs/testing/provisioned-test-infrastructure.md describes. | none; any other provisioned test infrastructure refuses it. | in the managed-cloud-platform workflow, naming the files it writes from the WORKERS_<CLOUD>_INPUTS secrets. |
| `--cover-images` | `run.cover-images` | images.json files naming the -cover images a --coverage run deploys. | paths, repeated or comma separated: the images.json of the server-image artifact, holding server-cover, and that of the worker-artifacts artifact, holding worker-cover, each pinned by its index digest. | none; preflight refuses a --coverage run that lacks either key. | with --coverage, naming the files the two publications of this commit on main uploaded. |
| `--coverage` | `run.coverage` | Deploy the -cover server and worker images --cover-images names and collect the deployment's coverage after each capability profile: the server instances are restarted and what they wrote fetched from the deployment's bucket, each worker controller Pod is archived through kubectl exec, and the capability profile's coverage is merged into cover-<hosting-environment>-<capability-profile> in the run directory, the artifact baseline merge records as its entry. | true or false. | false: the run deploys the released images and collects no coverage. | in a managed-cloud-platform run from main that records coverage; preflight refuses it on a hosting environment whose provider cannot collect it. |
| `--directory` | `run.directory` | Run directory: the platform's records, the deployment manifest, the evidence and result.json, and the coverage of a run on any infrastructure but local-testcontainers. | a new or empty directory. One with anything in it is refused, so an earlier run is never adopted. | `test/acceptance/out/lab/<hosting-environment>/<capability-profile>` in the repository, emptied first. | in CI, to place the run under the runner's temporary directory; locally, to keep two runs' records side by side. |
| `--dry-run` | `run.dry-run` | Print the run that would start, and exit 0 before anything is provisioned. The resolved run is the hosting environment, the capability profiles, the gherkin tag expression narrowed by every dimension, the parallel job partitions and the Go packages. Every refusal a run applies to its settings applies, so a value the capability profile does not declare is refused; the inputs a cloud run provisions from, such as --cloud-inputs, are not required. It starts no Docker, cluster or cloud stage and writes no run directory. | true or false. | false. | to check what a flag combination, or a test selection, would run. |
| `--docker` | `run.docker` | Docker CLI the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires it to reach a daemon. | a path, or a name looked up on the PATH. | docker on the PATH. | when the Docker CLI is not on your PATH. |
| `--output` | `run.output` | Format of the dry run. | text, or json for the same fields as one JSON object. | text. | with --dry-run, json to read the run in a script. Without --dry-run it is refused. |
| `--features` | `run.features` | Feature files to run instead of the capability profile's features; the run fails unless every gherkin feature scenario came from these files. | paths relative to test/acceptance below the capability profile's feature path, comma separated or repeated, such as features/stacks/destroy.feature. A path outside the capability profile's feature path is refused. | the capability profile's features. | to run the feature files a test selection selects, or the one you are writing. |
| `--fips` | `fips` | Build and run under the certified FIPS 140-3 module: GOFIPS140=certified and GODEBUG=fips140=only, as the Makefile's FIPS=1 sets. On managed-cloud-platform it also deploys every server and worker controller with fips140=only, and fails unless each reports that mode on the test binary's module, which evidence/fips.json records. | true or false. | false. | to reproduce a FIPS shard; it is the fips setting, so INFRAWEAVE_LAB_FIPS or fips in --config sets it too. |
| `--hosting-environment` | `run.hosting-environment` | Platform hosting environment of the capability profile: the directory of test/lab/hosting-environments that holds its file. | local-machine, aws, azure, gcp. | none; it is required. | always, with --capability-profile. |
| `--job-timeout-minutes` | `run.job-timeout-minutes` | Timeout of the CI job that runs the cloud run, in minutes; preflight refuses one shorter than the hosting environment's ttlMinutes bound. | a whole number of minutes. | 0, the run is not in a workflow job; preflight refuses 0 where GITHUB_ACTIONS is true. | in the managed-cloud-platform workflow, naming the job's timeout-minutes. |
| `--parallel-job-partition` | `run.parallel-job-partition` | Pull request parallel job partition whose gherkin feature scenarios the run takes, for a capability profile placed in the parallel job partitions, such as product-feature-acceptance; any other capability profile refuses it. | a parallel job partition of gherkin-placement.yaml, such as core or terraform. | none; the run takes every parallel job partition's gherkin feature scenarios in one go test. | in each pull request job, which runs one parallel job partition; locally, to run the parallel job partition a failing job ran. |
| `--test-selection` | `run.test-selection` | Test selection file whose selection the run keeps. | the JSON file infraweave-lab select-tests printed. A capability profile placed in the parallel job partitions runs whole when the test selection names its parallel job partition, or any with no --parallel-job-partition; any other runs whole when the test selection lists it. One with nothing selected prints "nothing selected" and exits 0. A test selection that selects everything runs every capability profile, and go-acceptance-packages always runs: Go's test cache decides its packages. --features with --test-selection is refused. | none; the capability profile runs whole. | to run only what a change selects. |
| `--provisioned-test-infrastructure` | `run.provisioned-test-infrastructure` | Provisioned test infrastructure to run the capability profile on, in place of the one its file names. | local-testcontainers provisions nothing, and testcontainers starts what each gherkin feature scenario needs; local-docker-services applies Terraform-owned PostgreSQL, RustFS and TLS Gitea on the runner's Docker; local-k3s-cluster applies those services and a k3s cluster beside them; hosted-vcs-providers, which run alone provisions, starts the provider --version-control-provider names and runs each feature file on services of its own; hosted-chat-services, which run alone provisions, applies the Docker services and starts a relay to the service --chat-service names beside them; managed-cloud-platform hosts the platform on the cloud of the hosting environment, with a worker cluster and pools on each of its worker pool clouds, from --cloud-inputs, --worker-artifacts, --server-image and --run-state, which it requires; bootstrapped-cloud-resources, which run alone provisions, provisions nothing and runs the capability profile's go test functions against the bootstrap roots' resources as each of its identities. | the capability profile's provisioned test infrastructure. | to run a local-testcontainers capability profile's gherkin feature scenarios against Terraform-owned services, such as product-feature-acceptance on local-docker-services. |
| `--root` | `run.root` | Terraform root the local-docker-services and local-k3s-cluster infrastructures apply; other infrastructures ignore it. | a directory, relative to the repository or absolute. | test/terraform/local-docker-services. | to try a changed copy of the services root. up, verify and down of one deployment must name the same root. |
| `--run-state` | `run.run-state` | Run-state store a managed-cloud-platform run keeps its journal, each stage's variables and the state of a stage on the local backend in, below `runs/<owner>/`, so a fresh process can clean the run up; other infrastructures ignore it. | `s3://<bucket>`, the state bucket, whose S3 backend then keeps each stage's state; or `file:///<absolute directory>`, a directory store whose stages stay on the local backend. | none; a managed-cloud-platform run fails without it. No bucket is built in. | on every managed-cloud-platform run, naming bootstrap.yaml's state.bucket. |
| `--run-state-region` | `run.run-state-region` | AWS region of the S3 run-state store's bucket; a file:// store ignores it. | an AWS region name. | eu-north-1. | when the state bucket lives in another region. |
| `--run-state-role` | `run.run-state-role` | IAM role the S3 run-state store and each stage's S3 backend assume from the run's credentials; a file:// store ignores it. | an IAM role ARN, such as WORKERS_AWS_RUN_STATE_ROLE's. | none; the run's own credentials reach the bucket. | in CI, where only the run-state role reaches the bucket's runs/ prefix. |
| `--server-image` | `run.server-image` | Server image the hosting deployment runs. | an image reference pinned by @sha256. | none; any other provisioned test infrastructure refuses it. | with --cloud-inputs, naming the image the run tests. |
| `--stress` | `run.stress` | Host stress the acceptance run applies, as INFRAWEAVE_ACCEPT_STRESS. | `--stress=<list>` of `refuse=<share of signed uploads the object store refuses, 0 to 1>`, `latency=<delay on each object store request>` and `cpus=<CPUs for each run container>`, each optional; --stress alone is refuse=0.2,latency=500ms,cpus=0.5, make accept-stress's default. | none; INFRAWEAVE_ACCEPT_STRESS from the environment, if set, applies. | to reproduce the weekly stress run, or a timing failure on a busy host. |
| `--summary` | `run.summary` | File to append the run's outcome to, as one Markdown line: passed, failed with what failed, or skipped with why; a whole cloud run writes one such line for each capability profile and one for its cleanup. | a path; the file is created when it does not exist. | none; no summary is written. | in CI, naming $GITHUB_STEP_SUMMARY. |
| `--tags` | `run.tags` | Cucumber tag expression that narrows the capability profile's gherkin feature scenarios: the run takes those that match both the capability profile's tag expression and this one. | a tag expression, such as '@case:success and not @vcs'. | INFRAWEAVE_ACCEPT_TAGS from the environment, or no narrowing. | to run a few gherkin feature scenarios of a capability profile while you work on them. |
| `--terraform` | `run.terraform` | Terraform executable the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires the release test/deps pins, and fails naming both versions when it differs. | a path, or a name looked up on the PATH. | terraform on the PATH. | when the terraform on your PATH is not the pinned release. |
| `--chat-service` | `run.chat-service` | Chat service a run on hosted-chat-services reaches; other infrastructures ignore it. | slack, teams, as each service's @chat-service: tag names it. | none; a run on hosted-chat-services fails without it. | with --capability-profile chat-service-integration, once for each service, as chat-service-integration.yml's matrix does. |
| `--version-control-provider` | `run.version-control-provider` | Version control provider a run on hosted-vcs-providers reaches, or the one a cloud run of vcs-provider-integration narrows its version-control-provider dimension to; other infrastructures ignore it. | github, gitlab, bitbucket-cloud, azure-devops, bitbucket-data-center, as each provider's @version-control-provider: tag names it. | none; a run on hosted-vcs-providers fails without it. | with --capability-profile vcs-provider-integration, once for each provider, as vcs-provider-integration.yml's matrix does. |
| `--worker-pool-cloud` | `run.worker-pool-cloud` | Worker pool cloud dimension a cloud capability profile's run narrows to: the gherkin feature scenarios tagged `@worker-pool-cloud:<value>` for any value. | the hosting environment's `workerPoolClouds` (aws, azure, gcp), repeated or comma separated; any other value is refused before provisioning. | none; the capability profile's run takes every worker pool cloud. | with --capability-profile on a cloud hosting environment; without it the flag is refused. |
| `--credential-issuing-path` | `run.credential-issuing-path` | Credential issuing path dimension a cloud capability profile's run narrows to: the gherkin feature scenarios tagged `@credential-issuing-path:<value>` for any value. | the capability profile's declared credential issuing paths (infraweave-issued-oidc-token, server-assumed-cloud-role, worker-assumed-cloud-role), repeated or comma separated; any other value, or a capability profile that declares no such dimension, is refused before provisioning. | none; the capability profile's run takes every credential issuing path. | with --capability-profile cloud-credential-federation on a cloud hosting environment; without --capability-profile the flag is refused. |
| `--run-deploys-into-cloud` | `run.run-deploys-into-cloud` | Run deploys into cloud dimension a cloud capability profile's run narrows to: the gherkin feature scenarios tagged `@run-deploys-into-cloud:<value>` for any value, the clouds whose relying parties the runs reach. | the capability profile's declared clouds (aws, azure, gcp), repeated or comma separated; any other value, or a capability profile that declares no such dimension, is refused before provisioning. | none; the capability profile's run takes every cloud it declares. | with --capability-profile cloud-credential-federation on a cloud hosting environment; without --capability-profile the flag is refused. |
| `--worker-artifacts` | `run.worker-artifacts` | Published worker-artifacts.json whose images and chart the worker pool deployments install. | a path to worker-artifacts.json of schema 1, every image pinned by @sha256 and its chart an oci:// reference. | none; any other provisioned test infrastructure refuses it. | with --cloud-inputs, naming the file worker-artifacts.yml published. |

```sh
infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance \
  --parallel-job-partition core --features features/stacks/destroy.feature --tags @case:success
```

A dry run resolves the run exactly as a real one does and prints it, text or
`--output json`, before anything is provisioned; it refuses the same invalid
values and writes no run directory:

```sh
infraweave-lab run --hosting-environment aws --capability-profile cloud-credential-federation \
  --credential-issuing-path infraweave-issued-oidc-token --worker-pool-cloud gcp \
  --run-deploys-into-cloud azure --dry-run
```

### `infraweave-lab up`

`up --hosting-environment <hosting-environment> --capability-profile
<capability-profile> --directory <directory>` provisions the capability
profile's infrastructure, or `--provisioned-test-infrastructure`'s, into
`--directory` and runs no gherkin feature scenario. Preflight applies
nothing when a prerequisite is missing: for `local-docker-services`, a
Docker CLI that reaches no daemon, a Terraform other than the pinned
release (naming both versions), a missing services root, or a capability
profile that declares an optional provider. `local-k3s-cluster`'s
Preflight is the same; it checks nothing more, since k3s runs from the
services root. Up writes the journal, applies the owned resources and
waits for each service, and on `local-k3s-cluster` then for the cluster:
its container's owner labels, then the kubeconfig it exports reaching
`/readyz` with one Ready node and the namespace annotated with the owner.
A cluster that does not become ready fails `up`, and `run`, naming the
check that last failed. Attach writes `acceptance.json`, which `up` also
prints. A failed `up` keeps its diagnostics in `evidence/` and destroys
what it applied. `local-testcontainers`, which provisions nothing, is
refused, and so is a capability profile of target `deployed`, whose
server's public URL is a front that lives only as long as the `run` that
serves it, and `hosted-vcs-providers`, which deploys the Docker services
once for each feature file as `run` runs it, and `hosted-chat-services`,
whose relay lives in the process of `run`. On `managed-cloud-platform`
Up mirrors the journal to `--run-state` before it applies anything, hosts
the platform, attaches every worker pool cloud's pools and checks the
running vCPUs against the hosting environment's bounds; a failed Up still
returns the journal, so its teardown reads back everything it started.
Use `up` to keep a deployment
between runs while you work against it, and `down` when you are done.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--capability-profile` | `run.capability-profile` | Platform capability profile to select within the hosting environment: the base name of its file, such as policy-workflows. | a name capability-profile list prints for the hosting environment; a missing or unknown name fails, listing the hosting environment's capability profiles. | none; it is required. | always, with --hosting-environment. |
| `--cloud-inputs` | `run.cloud-inputs` | Private inputs file of each cloud a run on managed-cloud-platform uses: its identifiers and the variables of its worker cluster, worker pool deployment and, on the hosting cloud, hosting deployment roots. | <cloud>=<absolute path>, repeated or comma separated, once for each of the hosting environment's worker pool clouds; each file readable by its owner alone, as docs/testing/provisioned-test-infrastructure.md describes. | none; any other provisioned test infrastructure refuses it. | in the managed-cloud-platform workflow, naming the files it writes from the WORKERS_<CLOUD>_INPUTS secrets. |
| `--cover-images` | `run.cover-images` | images.json files naming the -cover images a --coverage run deploys. | paths, repeated or comma separated: the images.json of the server-image artifact, holding server-cover, and that of the worker-artifacts artifact, holding worker-cover, each pinned by its index digest. | none; preflight refuses a --coverage run that lacks either key. | with --coverage, naming the files the two publications of this commit on main uploaded. |
| `--coverage` | `run.coverage` | Deploy the -cover server and worker images --cover-images names and collect the deployment's coverage after each capability profile: the server instances are restarted and what they wrote fetched from the deployment's bucket, each worker controller Pod is archived through kubectl exec, and the capability profile's coverage is merged into cover-<hosting-environment>-<capability-profile> in the run directory, the artifact baseline merge records as its entry. | true or false. | false: the run deploys the released images and collects no coverage. | in a managed-cloud-platform run from main that records coverage; preflight refuses it on a hosting environment whose provider cannot collect it. |
| `--directory` | `run.directory` | Directory to provision into: the journal, the platform's records and the deployment manifest. | a new or empty directory. One with anything in it is refused, so an earlier deployment is never adopted. | none; it is required. | always; pass the same directory to verify and down. |
| `--docker` | `run.docker` | Docker CLI the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires it to reach a daemon. | a path, or a name looked up on the PATH. | docker on the PATH. | when the Docker CLI is not on your PATH. |
| `--hosting-environment` | `run.hosting-environment` | Platform hosting environment of the capability profile: the directory of test/lab/hosting-environments that holds its file. | local-machine, aws, azure, gcp. | none; it is required. | always, with --capability-profile. |
| `--job-timeout-minutes` | `run.job-timeout-minutes` | Timeout of the CI job that runs the cloud run, in minutes; preflight refuses one shorter than the hosting environment's ttlMinutes bound. | a whole number of minutes. | 0, the run is not in a workflow job; preflight refuses 0 where GITHUB_ACTIONS is true. | in the managed-cloud-platform workflow, naming the job's timeout-minutes. |
| `--provisioned-test-infrastructure` | `run.provisioned-test-infrastructure` | Provisioned test infrastructure to stand up, in place of the one the capability profile's file names. | local-testcontainers provisions nothing, and testcontainers starts what each gherkin feature scenario needs; local-docker-services applies Terraform-owned PostgreSQL, RustFS and TLS Gitea on the runner's Docker; local-k3s-cluster applies those services and a k3s cluster beside them; hosted-vcs-providers, which run alone provisions, starts the provider --version-control-provider names and runs each feature file on services of its own; hosted-chat-services, which run alone provisions, applies the Docker services and starts a relay to the service --chat-service names beside them; managed-cloud-platform hosts the platform on the cloud of the hosting environment, with a worker cluster and pools on each of its worker pool clouds, from --cloud-inputs, --worker-artifacts, --server-image and --run-state, which it requires; bootstrapped-cloud-resources, which run alone provisions, provisions nothing and runs the capability profile's go test functions against the bootstrap roots' resources as each of its identities. | the capability profile's provisioned test infrastructure. | to provision Terraform-owned services for a capability profile whose own infrastructure is local-testcontainers. |
| `--root` | `run.root` | Terraform root the local-docker-services and local-k3s-cluster infrastructures apply; other infrastructures ignore it. | a directory, relative to the repository or absolute. | test/terraform/local-docker-services. | to try a changed copy of the services root. up, verify and down of one deployment must name the same root. |
| `--run-state` | `run.run-state` | Run-state store a managed-cloud-platform run keeps its journal, each stage's variables and the state of a stage on the local backend in, below `runs/<owner>/`, so a fresh process can clean the run up; other infrastructures ignore it. | `s3://<bucket>`, the state bucket, whose S3 backend then keeps each stage's state; or `file:///<absolute directory>`, a directory store whose stages stay on the local backend. | none; a managed-cloud-platform run fails without it. No bucket is built in. | on every managed-cloud-platform run, naming bootstrap.yaml's state.bucket. |
| `--run-state-region` | `run.run-state-region` | AWS region of the S3 run-state store's bucket; a file:// store ignores it. | an AWS region name. | eu-north-1. | when the state bucket lives in another region. |
| `--run-state-role` | `run.run-state-role` | IAM role the S3 run-state store and each stage's S3 backend assume from the run's credentials; a file:// store ignores it. | an IAM role ARN, such as WORKERS_AWS_RUN_STATE_ROLE's. | none; the run's own credentials reach the bucket. | in CI, where only the run-state role reaches the bucket's runs/ prefix. |
| `--server-image` | `run.server-image` | Server image the hosting deployment runs. | an image reference pinned by @sha256. | none; any other provisioned test infrastructure refuses it. | with --cloud-inputs, naming the image the run tests. |
| `--terraform` | `run.terraform` | Terraform executable the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires the release test/deps pins, and fails naming both versions when it differs. | a path, or a name looked up on the PATH. | terraform on the PATH. | when the terraform on your PATH is not the pinned release. |
| `--worker-artifacts` | `run.worker-artifacts` | Published worker-artifacts.json whose images and chart the worker pool deployments install. | a path to worker-artifacts.json of schema 1, every image pinned by @sha256 and its chart an oci:// reference. | none; any other provisioned test infrastructure refuses it. | with --cloud-inputs, naming the file worker-artifacts.yml published. |

```sh
infraweave-lab up --hosting-environment local-machine --capability-profile policy-workflows --directory /tmp/policy-workflows
```

### `infraweave-lab verify`

Reads the journal and manifest in `--directory` and checks the
deployment's controls, in order, provisioning and destroying nothing: the
manifest is the journal's, every service passes readiness, the Terraform
state holds resources the journal's owner owns, and Docker lists the
owner-labelled containers, volumes and networks. A deployment with a
cluster adds the cluster control: its containers are running, labelled
with the owner, capability profile and service and publish their ports on
loopback, the kubeconfig reaches `/readyz` with one Ready node, and the
namespace carries the owner annotation. It writes and prints `verify.json`
and fails naming the first control that fails. It reads the journal of a
`local-docker-services`, `local-k3s-cluster` or `hosted-vcs-providers`
deployment, acts through the infrastructure the manifest's `deployedOn`
names, and refuses any other journal but a managed cloud platform's. For
that journal it checks, in order, that `acceptance.json` is the journal's
(owner, one worker entry for each cloud with the journalled cluster, the
journalled public URL, key files that exist and only their owner can
read), that each cloud reports its worker cluster ready, and that the
deployment and Dex answer their discovery documents within 60 seconds. The two-owner controls are
`controls kubernetes`'s.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--cloud-inputs` | `run.cloud-inputs` | Private inputs file of each cloud a run on managed-cloud-platform uses: its identifiers and the variables of its worker cluster, worker pool deployment and, on the hosting cloud, hosting deployment roots. | <cloud>=<absolute path>, repeated or comma separated, once for each of the hosting environment's worker pool clouds; each file readable by its owner alone, as docs/testing/provisioned-test-infrastructure.md describes. | none; any other provisioned test infrastructure refuses it. | in the managed-cloud-platform workflow, naming the files it writes from the WORKERS_<CLOUD>_INPUTS secrets. |
| `--cover-images` | `run.cover-images` | images.json files naming the -cover images a --coverage run deploys. | paths, repeated or comma separated: the images.json of the server-image artifact, holding server-cover, and that of the worker-artifacts artifact, holding worker-cover, each pinned by its index digest. | none; preflight refuses a --coverage run that lacks either key. | with --coverage, naming the files the two publications of this commit on main uploaded. |
| `--coverage` | `run.coverage` | Deploy the -cover server and worker images --cover-images names and collect the deployment's coverage after each capability profile: the server instances are restarted and what they wrote fetched from the deployment's bucket, each worker controller Pod is archived through kubectl exec, and the capability profile's coverage is merged into cover-<hosting-environment>-<capability-profile> in the run directory, the artifact baseline merge records as its entry. | true or false. | false: the run deploys the released images and collects no coverage. | in a managed-cloud-platform run from main that records coverage; preflight refuses it on a hosting environment whose provider cannot collect it. |
| `--directory` | `run.directory` | Directory of the deployment that up provisioned, or of a run on hosted-vcs-providers, hosted-chat-services or managed-cloud-platform. | a directory holding the journal of a local-docker-services, local-k3s-cluster or hosted-vcs-providers deployment, deployment.json, and its manifest, acceptance.json, whose deployedOn names the infrastructure to act through; a hosted-vcs-providers run's journal names it, and down removes its phases, its provider's repositories, hooks, tunnel and container; a hosted-chat-services run's journal names it too, and down removes what it left at the service, which needs the service's settings; a managed-cloud-platform run's journal names it as well, and down tears its clouds down through --run-state. Any other journal is refused. With --owner, a new or empty directory that down rebuilds the run into. | none; it is required. | always: name the directory you passed to up or run, or a fresh one with --owner. |
| `--docker` | `run.docker` | Docker CLI the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires it to reach a daemon. | a path, or a name looked up on the PATH. | docker on the PATH. | when the Docker CLI is not on your PATH. |
| `--job-timeout-minutes` | `run.job-timeout-minutes` | Timeout of the CI job that runs the cloud run, in minutes; preflight refuses one shorter than the hosting environment's ttlMinutes bound. | a whole number of minutes. | 0, the run is not in a workflow job; preflight refuses 0 where GITHUB_ACTIONS is true. | in the managed-cloud-platform workflow, naming the job's timeout-minutes. |
| `--owner` | `run.owner` | Owner of a managed-cloud-platform run to tear down from the run-state store alone. | the run's owner, as its deployment.json and its owner label name it. | none; down then reads the journal in --directory. | when the run's directory is gone, such as after its runner died; it needs --run-state. |
| `--root` | `run.root` | Terraform root the local-docker-services and local-k3s-cluster infrastructures apply; other infrastructures ignore it. | a directory, relative to the repository or absolute. | test/terraform/local-docker-services. | to try a changed copy of the services root. up, verify and down of one deployment must name the same root. |
| `--run-state` | `run.run-state` | Run-state store a managed-cloud-platform run keeps its journal, each stage's variables and the state of a stage on the local backend in, below `runs/<owner>/`, so a fresh process can clean the run up; other infrastructures ignore it. | `s3://<bucket>`, the state bucket, whose S3 backend then keeps each stage's state; or `file:///<absolute directory>`, a directory store whose stages stay on the local backend. | none; a managed-cloud-platform run fails without it. No bucket is built in. | on every managed-cloud-platform run, naming bootstrap.yaml's state.bucket. |
| `--run-state-region` | `run.run-state-region` | AWS region of the S3 run-state store's bucket; a file:// store ignores it. | an AWS region name. | eu-north-1. | when the state bucket lives in another region. |
| `--run-state-role` | `run.run-state-role` | IAM role the S3 run-state store and each stage's S3 backend assume from the run's credentials; a file:// store ignores it. | an IAM role ARN, such as WORKERS_AWS_RUN_STATE_ROLE's. | none; the run's own credentials reach the bucket. | in CI, where only the run-state role reaches the bucket's runs/ prefix. |
| `--server-image` | `run.server-image` | Server image the hosting deployment runs. | an image reference pinned by @sha256. | none; any other provisioned test infrastructure refuses it. | with --cloud-inputs, naming the image the run tests. |
| `--terraform` | `run.terraform` | Terraform executable the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires the release test/deps pins, and fails naming both versions when it differs. | a path, or a name looked up on the PATH. | terraform on the PATH. | when the terraform on your PATH is not the pinned release. |
| `--worker-artifacts` | `run.worker-artifacts` | Published worker-artifacts.json whose images and chart the worker pool deployments install. | a path to worker-artifacts.json of schema 1, every image pinned by @sha256 and its chart an oci:// reference. | none; any other provisioned test infrastructure refuses it. | with --cloud-inputs, naming the file worker-artifacts.yml published. |

```sh
infraweave-lab verify --directory /tmp/policy-workflows
```

### `infraweave-lab down`

Destroys what the journal in `--directory` owns once the Terraform state
and variables name the journal's owner, then reads back an empty state and
no container, volume or network with the owner's label, and only then
deletes the private inputs. A `deployed` run's Down first offboards and
copies the server's coverage out when the run's own process still holds
the server, and afterwards removes the image labelled with the owner and
reads its absence back. It writes and prints `cleanup.json`, and fails
when anything the run owned remains, keeping the journal. Run again, it
verifies absence again. On a `hosted-vcs-providers` run directory, whose
journal names it, it resumes the run's own cleanup from `vcs.json`: each
phase's deployment, the hooks, the root, the readback, the tunnel and the
container, recording each in `cleanup.json`'s `phases` and `vcs`. On a
`hosted-chat-services` run directory it removes what the run left at the
service, recorded in `cleanup.json`'s `chat`, and removes the Docker
services. On a
`managed-cloud-platform` run directory it tears the run's clouds down
through the `--run-state` store it was applied with, as
[provisioned test infrastructure](provisioned-test-infrastructure.md#teardown)
describes. With `--owner`, it first rebuilds such a run's directory from
the run-state store alone into a new or empty `--directory`, for a run
whose directory is gone, and skips offboarding. It refuses any other
journal.

Offboarding takes each run organization apart through the platform's API
as the test user, never its database, in this order. In each account of
each organization the onboarding record names, it lists every kind
that keeps a space from being deleted, taking what is in the run space or
below it, whatever its name, and what is elsewhere with a name that starts
`acc-` or `fed-`, a relying party's own; of the run space's worker pools
it takes only those named `acc-`, since the others are the run's own. It
records everything found so far in `evidence/leftovers.json`; then it
deletes the stacks, whose deletion takes each stack's Google Cloud
integration and service account with it, then the modules and Terraform
providers, then what those used, which the platform keeps while a stack or
a module is attached: the contexts, the policies, the integrations, each
Azure deletion taking its Entra application with it, and the worker pools.
Then it deletes the spaces below the run space, the run space and the keys. Last, the operator deletes each organization. Each deletion is
read back as 404; whatever is already absent counts as done, so a
repeated teardown passes, and offboarding never waits on an
organization's purge. A stack that refuses its deletion, such as one with
an active run, fails the cleanup naming the stack and the answer, with
the platform's reason for refusing, and keeps the journal for a retry or the reaper. The hosting deployment is destroyed all the same, and its
organizations with it, so a retry signs in to nothing and records
`platform.offboarding` as `platform-destroyed`. A leftover is a leak: when
`evidence/leftovers.json` names anything, offboarding still deletes it
and finishes, `platform.offboarding` is `offboarded`, and the cleanup and
the run fail, the `error` naming each leftover.

A managed-cloud-platform `cleanup.json` records:

| Field | What |
|---|---|
| `clouds.<cloud>.stages.<role>` | each stage's outcome: `state` (`never-applied`, `empty`, `destroyed`, or `kept` for a stage a failure before it left with resources) and `emptyState`; every stage the journal names has one |
| `clouds.<cloud>.setup` | the setup's removal: `state` (`removed`, `abandoned-with-cluster` or `none`), `namespace`, `namespaceOwned`, `secrets` and any `error` |
| `clouds.<cloud>.readback` | `checks` (`owner-search`, `cluster`, `unlabelled`, or `readback` for an answer the cloud could not give), each `absent`, `present` or `unknown` with what `remaining`; `inventory`, each journalled entry `absent`, `present` or `borrowed`; `passed` and the `reason` it did not |
| `clouds.<cloud>.passed`, `.error` | whether the cloud's teardown passed, and why not |
| `platform.offboarding` | `offboarded`, `never-onboarded`, `unreachable`, `skipped-resumed`, `platform-destroyed` or `failed` |
| `externals` | `[{kind, id, outcome}]` of what the run owned outside the clouds, the run's source repository included, with any `error` |
| `runner` | the runner's services' cleanup |
| `privateInputsRemoved` | whether the private files and the run state went, which only a passed cleanup does |

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--cloud-inputs` | `run.cloud-inputs` | Private inputs file of each cloud a run on managed-cloud-platform uses: its identifiers and the variables of its worker cluster, worker pool deployment and, on the hosting cloud, hosting deployment roots. | <cloud>=<absolute path>, repeated or comma separated, once for each of the hosting environment's worker pool clouds; each file readable by its owner alone, as docs/testing/provisioned-test-infrastructure.md describes. | none; any other provisioned test infrastructure refuses it. | in the managed-cloud-platform workflow, naming the files it writes from the WORKERS_<CLOUD>_INPUTS secrets. |
| `--cover-images` | `run.cover-images` | images.json files naming the -cover images a --coverage run deploys. | paths, repeated or comma separated: the images.json of the server-image artifact, holding server-cover, and that of the worker-artifacts artifact, holding worker-cover, each pinned by its index digest. | none; preflight refuses a --coverage run that lacks either key. | with --coverage, naming the files the two publications of this commit on main uploaded. |
| `--coverage` | `run.coverage` | Deploy the -cover server and worker images --cover-images names and collect the deployment's coverage after each capability profile: the server instances are restarted and what they wrote fetched from the deployment's bucket, each worker controller Pod is archived through kubectl exec, and the capability profile's coverage is merged into cover-<hosting-environment>-<capability-profile> in the run directory, the artifact baseline merge records as its entry. | true or false. | false: the run deploys the released images and collects no coverage. | in a managed-cloud-platform run from main that records coverage; preflight refuses it on a hosting environment whose provider cannot collect it. |
| `--directory` | `run.directory` | Directory of the deployment that up provisioned, or of a run on hosted-vcs-providers. | a directory holding the journal of a local-docker-services, local-k3s-cluster or hosted-vcs-providers deployment, deployment.json, and its manifest, acceptance.json, whose deployedOn names the infrastructure to act through; a hosted-vcs-providers run's journal names it, and down removes its phases, its provider's repositories, hooks, tunnel and container. Any other journal is refused. | none; it is required. | always: name the directory you passed to up or run. |
| `--docker` | `run.docker` | Docker CLI the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires it to reach a daemon. | a path, or a name looked up on the PATH. | docker on the PATH. | when the Docker CLI is not on your PATH. |
| `--job-timeout-minutes` | `run.job-timeout-minutes` | Timeout of the CI job that runs the cloud run, in minutes; preflight refuses one shorter than the hosting environment's ttlMinutes bound. | a whole number of minutes. | 0, the run is not in a workflow job; preflight refuses 0 where GITHUB_ACTIONS is true. | in the managed-cloud-platform workflow, naming the job's timeout-minutes. |
| `--root` | `run.root` | Terraform root the local-docker-services and local-k3s-cluster infrastructures apply; other infrastructures ignore it. | a directory, relative to the repository or absolute. | test/terraform/local-docker-services. | to try a changed copy of the services root. up, verify and down of one deployment must name the same root. |
| `--run-state` | `run.run-state` | Run-state store a managed-cloud-platform run keeps its journal, each stage's variables and the state of a stage on the local backend in, below `runs/<owner>/`, so a fresh process can clean the run up; other infrastructures ignore it. | `s3://<bucket>`, the state bucket, whose S3 backend then keeps each stage's state; or `file:///<absolute directory>`, a directory store whose stages stay on the local backend. | none; a managed-cloud-platform run fails without it. No bucket is built in. | on every managed-cloud-platform run, naming bootstrap.yaml's state.bucket. |
| `--run-state-region` | `run.run-state-region` | AWS region of the S3 run-state store's bucket; a file:// store ignores it. | an AWS region name. | eu-north-1. | when the state bucket lives in another region. |
| `--run-state-role` | `run.run-state-role` | IAM role the S3 run-state store and each stage's S3 backend assume from the run's credentials; a file:// store ignores it. | an IAM role ARN, such as WORKERS_AWS_RUN_STATE_ROLE's. | none; the run's own credentials reach the bucket. | in CI, where only the run-state role reaches the bucket's runs/ prefix. |
| `--server-image` | `run.server-image` | Server image the hosting deployment runs. | an image reference pinned by @sha256. | none; any other provisioned test infrastructure refuses it. | with --cloud-inputs, naming the image the run tests. |
| `--terraform` | `run.terraform` | Terraform executable the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires the release test/deps pins, and fails naming both versions when it differs. | a path, or a name looked up on the PATH. | terraform on the PATH. | when the terraform on your PATH is not the pinned release. |
| `--worker-artifacts` | `run.worker-artifacts` | Published worker-artifacts.json whose images and chart the worker pool deployments install. | a path to worker-artifacts.json of schema 1, every image pinned by @sha256 and its chart an oci:// reference. | none; any other provisioned test infrastructure refuses it. | with --cloud-inputs, naming the file worker-artifacts.yml published. |

```sh
infraweave-lab down --directory /tmp/policy-workflows
infraweave-lab down --owner iw-lab-0123456789abcdef0123456789abcdef \
  --run-state s3://infraweave-lab-tfstate --directory /tmp/cloud-cleanup
```

### `infraweave-lab reap`

Finds every owner the `--run-state` store holds a run of, or whose owner
label a cloud's provider lists among its resources, and decides on each.
It runs `gh`, which reads `GH_TOKEN` and `GH_REPO`, for the status of the
workflow run the owner's journal or resources name. The decisions, first
match wins:

| The run | Decision |
|---|---|
| a workflow run whose status `gh` cannot read | `failed`; nothing of the owner is touched |
| a workflow run that is active (`queued`, `in_progress`, `waiting` or any other status but `completed`) | `skipped-run-active`, whatever its expiry |
| a workflow run that is `completed` | taken, even inside its TTL: nothing else will tear the run down |
| a workflow run GitHub cannot find (HTTP 404), inside its TTL | `failed`; nothing touched: GitHub keeps a workflow run far longer than any TTL, so the repository or the token's `actions: read` is wrong |
| a workflow run GitHub cannot find, past its TTL | taken |
| started outside a workflow (`local`, or no workflow-run label), inside its TTL | `skipped-inside-ttl` |
| started outside a workflow, past its TTL | taken |

The expiry is the journal's `expiresAt`, else the latest expiry label of
the owner's resources, in RFC 3339 or in gcp's stored form
(`2026-12-07t18_00_00z`). An owner with no readable expiry is expired,
since every run sets one. An owner whose journal names another owner,
whose journal does not decode, or whose resources name two workflow runs
is `failed` and untouched.

Taking an owner shares one deadline, `--bound`: the teardown of
[`down --owner`](#infraweave-lab-down) from the run state into
`--directory/<owner>/`, when the store holds a journal, without
offboarding and abandoning a setup kubectl cannot verify; then a direct
delete, in each provider's `DeletionOrder`, of every resource whose
owner label is the owner exactly; then a readback every 15 seconds
until no provider lists anything of the owner. A readback a cloud cannot
answer is `unknown`, never absent. Only when the teardown passed and
nothing remains is the owner's run state deleted and the decision
`reaped`; otherwise it is `failed` and the run state stays for the next
reap. A cloud whose provider cannot delete reports what it holds as
remaining.

Outside the clouds, reap also lists the per-run source repositories of the
test GitHub organization, `infraweave-lab-<owner>-sources`, whose name is
their owner marker. It reads the organization from `LAB_GITHUB_ORGANIZATION`
and the administrator's token from `LAB_GITHUB_ADMIN_TOKEN`, and fails
before it reads any cloud when either is unset: a reaper that cannot see
the organization must fail, so no flag switches the sweeper off. The same
timing rule applies to a repository as to the owner's cloud resources. An
owner known only from repositories has no workflow run to ask about: it
expires at its newest repository's creation plus 720 minutes, the largest
`ttlMinutes` a hosting environment may request. The repository is deleted
after the teardown and the direct deletes, read back until it answers 404,
and a repository that cannot be read is `unknown`, never absent; the run
state stays while it remains. A listing that fails is recorded under
`sweepers` and fails the reap while the clouds are still reaped. Only a
name that is exactly the source repository of its owner is ever deleted.

Before it takes any owner, reap sweeps the principals the runs' servers
create for integrations, which name no owner: the Entra applications of
azure's tenant and the service accounts of gcp's test project, as
[the integration sweep](provisioned-test-infrastructure.md#the-integration-principals-the-reaper-deletes)
describes. It deletes, within `--bound`, each one its cloud's filter
admits that was created more than 720 minutes before the reap started,
reads it back as absent, and keeps every other. azure's sweep needs the
identifier `operator_principal_id` and fails without it, and its delete
is Graph's soft delete: an application stays in the tenant's deleted
items for 30 days.

Reap also runs each hosted VCS provider's sweep, the one a
`vcs-provider-integration` run makes when it starts, so what a run left is
deleted even when no later run of that provider starts: github, gitlab
(on gitlab.com), bitbucket-cloud and azure-devops; bitbucket-data-center
lives in a container on the runner and leaves nothing to sweep. Each
deletes, within `--bound`, the run repositories (gitlab's run groups below
the test group, deleted for good) whose name, `infraweave-lab-<Unix
time>-<run>`, is more than a day old, only in the test organization,
group, workspace or project, and reads each back as absent, deleting
again and reporting one that still answers. A provider whose variables
are unset is skipped and fails nothing: github reads
`LAB_GITHUB_ORGANIZATION` and `LAB_GITHUB_ADMIN_TOKEN`; gitlab
`LAB_GITLAB_GROUP` and `LAB_GITLAB_TOKEN`; bitbucket-cloud
`LAB_BITBUCKET_CLOUD_WORKSPACE`, `LAB_BITBUCKET_CLOUD_EMAIL` and
`LAB_BITBUCKET_CLOUD_API_TOKEN`; azure-devops
`LAB_AZURE_DEVOPS_ORGANIZATION_URL`, `LAB_AZURE_DEVOPS_PROJECT` and
`LAB_AZURE_DEVOPS_PAT`. The reaper workflow sets each from the
reaper's own repository secret, the variable's name with `LAB_REAPER_`
in place of `LAB_`, and `LAB_GITHUB_ADMIN_TOKEN` from
`LAB_REAPER_GITHUB_TOKEN`: a dedicated credential that can list, read
and delete, never one of the cloud runs'.
A dry run lists what each would delete. A sweep
sees only what its credential's listing shows: a repository the listing
does not name is never deleted.

It writes `reap.json` and `result.json` in `--directory`, with every
cloud's identifiers and every VCS provider's secrets redacted, prints
`<owner> <decision> <n> destroyed <m> remaining` for each owner,
`<cloud> integration principals <n> deleted <k> kept <m> remaining` for
each principal sweep, `<cloud> custom roles <n> left` with each role's
name, and `<provider> stale run repositories <n> deleted <m> remaining`, `... failed <n> deleted <m> remaining` or `... skipped:
<reason>` for each VCS provider, and fails when the report did not pass.
`reap.json` records:

| Field | What |
|---|---|
| `schema`, `startedAt`, `finishedAt`, `dryRun` | the record's version, when the reap ran and whether it only decided |
| `owners[].owner`, `.hostingEnvironment`, `.expiresAt`, `.workflowRun` | what the reap read of the owner |
| `owners[].decision` | `reaped`, `failed`, `skipped-run-active`, `skipped-inside-ttl`, or `reap` for one a dry run would take |
| `owners[].stateDestroyed` | the run-state keys of the stages destroyed through their state |
| `owners[].deleted`, `.remaining` | `[{cloud, kind, id, scope, outcome}]` deleted directly, and what may remain, `present` or `unknown` |
| `sweepers[]` | `{name, leftovers, error}` for each sweeper outside the clouds: how many leftovers it listed, or why it could not; a leftover appears in `owners[].deleted` and `.remaining` as `{cloud: <sweeper>, kind, id}` |
| `clouds[]` | `{cloud, read, resources, error}` for each registered cloud, in registry order: whether its listing was read, how many resources it listed, and why it could not; a cloud whose provider cannot list is recorded with `read` false, and any cloud with `read` false fails the reap |
| `clouds[].principals` | `{cutoff, deleted, kept, remaining, error}` for a cloud whose provider sweeps integration principals: the latest creation time a deleted principal may have, and `[{kind, id, name, createdAt, reason, deletion}]` deleted, with what the delete leaves when the cloud keeps something, kept with the filter's reason, and admitted but not deleted, by a dry run or with its delete's error; an error, or a principal remaining outside a dry run, fails the reap |
| `clouds[].customRoles` | `{cutoff, left, error}` for a cloud whose provider reports custom roles: `[{id, name, owner, createdAt}]` that a run which isn't active left before the cutoff; the reap deletes none, and one left, or an error, fails it |
| `vcsProviders[]` | `{provider, skipped, deleted, remaining, error}` for each hosted VCS provider's sweep, in registry order: why it was skipped, the names deleted and read back as absent, the names a dry run would delete or that still answered after their delete, and why its listing, a delete or the readback failed; an error, or a name remaining outside a dry run, fails the reap |
| `owners[].error` | why the owner failed |
| `passed`, `error` | whether no owner failed, every listing was read, every registered cloud included, no run left a custom role, and every principal and VCS provider sweep that ran deleted what its rule admits; and the listing that was not |

`result.json` is the `journal.Result` that
[`issue`](#infraweave-lab-issue) files: capability profile
`cloud-resource-reaper`, the checked-out revision, one phase per owner
the reap did not skip, failed with its error or its first remaining
resource, one phase `custom roles <cloud>` for a cloud that reports
them, failed with the names of those left, and one phase
`vcs-provider/<provider>` per VCS provider:
skipped with its reason, or passed or failed with a note naming what it
deleted or a dry run would delete.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--bound` | `reap.bound` | Time one owner's teardown, direct deletes and readback may take. | a positive Go duration, such as 55m. | 55m: the longest teardown the stages' destroy bounds allow, 45 minutes, and 10 for the direct deletes and readback. | to give a slow cloud's deletes more time; past it, what remains is reported. |
| `--cloud-identifiers` | `reap.cloud-identifiers` | Private identifiers file of each cloud reap reads and deletes in. | `<cloud>=<absolute path>`, repeated or comma separated, once for every cloud whose provider this build registers and for no other; each file a JSON object of the cloud's identifiers, readable by its owner alone. | none; a registered cloud without a file fails the command. | always, naming the files the reaper's workflow writes from its secrets. |
| `--directory` | `reap.directory` | Directory reap writes reap.json, result.json and each resumed run's directory in. | a new or empty directory; one with anything in it is refused. | none; it is required. | always. |
| `--dry-run` | `reap.dry-run` | Decide on every owner and report what reap would take, and list what each VCS provider's sweep would delete, changing nothing. | true or false. | false. | to see what the next scheduled reap would take. |
| `--run-state` | `reap.run-state` | Run-state store whose `runs/<owner>/` prefixes name the runs to reap and hold their journals, variables and state. | `s3://<bucket>`, the state bucket; or `file:///<absolute directory>`, a directory store. | none; it is required. | always, naming the store the runs were applied with. |
| `--run-state-region` | `reap.run-state-region` | Region of the S3 run-state store's bucket; a file:// store ignores it. | a region name. | eu-north-1. | when the state bucket lives in another region. |
| `--run-state-role` | `reap.run-state-role` | IAM role the S3 run-state store assumes from the reaper's credentials; a file:// store ignores it. | an IAM role ARN. | none; the reaper's own credentials reach the bucket. | in CI, where only the run-state role reaches the bucket's `runs/` prefix. |
| `--terraform` | `reap.terraform` | Terraform executable each resumed teardown runs. | a path, or a name looked up on the PATH. | terraform on the PATH. | when the terraform on your PATH is not the pinned release. |

```sh
infraweave-lab reap --run-state s3://infraweave-lab-tfstate \
  --cloud-identifiers "$cloud=$RUNNER_TEMP/$cloud.json" --directory "$RUNNER_TEMP/reap"
infraweave-lab reap --dry-run --run-state file:///tmp/run-state \
  --cloud-identifiers "$cloud=/tmp/$cloud.json" --directory /tmp/reap
```

### `infraweave-lab preflight`

`preflight --hosting-environment <cloud> --directory <directory>` checks
everything a run of `managed-cloud-platform` needs before a reviewer
approves it and before anything billable is applied, and reports every
problem at once: it never stops at the first, and never skips a cloud.
It checks that the hosting environment's `environment.yaml` has a
managed cloud platform and its cloud a registered provider; every root's
committed `versions.tf` and `.terraform.lock.hcl`; the Terraform release
`test/deps` pins; each provider's tools on the `PATH`; `--cloud-inputs`,
one private file for each worker pool cloud and none for another, with
`hosting` required on the hosting cloud's and held to the same rules,
then left unused, on another cloud's, so one file per cloud serves every
hosting environment; the release pins of
`--worker-artifacts`, `--server-image` and the checkout's `HEAD`; on
each worker pool cloud its credentials, its vCPU quota against the
bounds, on azure the quota of each node size's VM family against the
vCPUs its node pools declare, and its cluster, absent in create mode and ready in existing
mode, where a cloud that cannot answer is a problem, never a pass; the
hosting environment's bounds against the pools' capacity, the vCPUs each
cluster's inputs declare and `--job-timeout-minutes`, which a workflow job
must set; the
run state store; that the test DNS zone the hosting cloud's inputs name
resolves; and the prerequisites outside the clouds that the run's
`--capability-profile` selection requires: `github-app`, the test GitHub
App of the hosting environment, set up, installed on the test
organization for every repository, and with its webhook parked; and
`gitlab-token`, the gitlab.com group's token, where a selected
capability profile uses it; and `server-cloud-trust`, where a selected
capability profile lists it: every `serverIdentity` and `serverTrust`
value the hosting environment's server needs from the three clouds'
inputs files, each missing key named with the `server_inputs` output of
the `workers-identity` root that supplies it; and `launcher-cloud-identity`,
where a selected capability profile lists it: every `launcherIdentity`
value, and the `serverTrust` values the launchers read, that each worker
pool cloud's launchers need from the three clouds' inputs files, each
missing key named with the `launcher_inputs` output that supplies it. A name in
`environment.yaml` with no check is a problem.

It writes `review.json`, redacted of account identifiers, the test
organization's login, the GitLab group's path and the parked hook URL,
to the new or empty `--directory`, prints it, prints one line per
problem on standard error, and exits non-zero on any problem. It mints
an owner for the derived names, the create-mode cluster's among them,
and prints it; a later `run` mints its own. `preflight` applies nothing
and never parks a webhook: a leased one is parked by a person with
`infraweave-lab app restore`, as the problem says. The registry of cloud
providers is empty until the adapters are registered, so every cloud
reports that it has no provider.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--capability-profile` | `run.capability-profiles` | Capability profile of the hosting environment's managed cloud platform the run selects, which decides the prerequisites outside the clouds it needs. | a name the hosting environment's environment.yaml lists under capabilityProfiles, repeated or comma separated. | none; the run selects every listed capability profile and needs every prerequisite. | to review a run of some of the capability profiles alone. |
| `--cloud-inputs` | `run.cloud-inputs` | Private inputs file of each cloud a run on managed-cloud-platform uses: its identifiers and the variables of its worker cluster, worker pool deployment and, on the hosting cloud, hosting deployment roots. | <cloud>=<absolute path>, repeated or comma separated, once for each of the hosting environment's worker pool clouds; each file readable by its owner alone, as docs/testing/provisioned-test-infrastructure.md describes. | none; any other provisioned test infrastructure refuses it. | in the managed-cloud-platform workflow, naming the files it writes from the WORKERS_<CLOUD>_INPUTS secrets. |
| `--cover-images` | `run.cover-images` | images.json files naming the -cover images a --coverage run deploys. | paths, repeated or comma separated: the images.json of the server-image artifact, holding server-cover, and that of the worker-artifacts artifact, holding worker-cover, each pinned by its index digest. | none; preflight refuses a --coverage run that lacks either key. | with --coverage, naming the files the two publications of this commit on main uploaded. |
| `--coverage` | `run.coverage` | Deploy the -cover server and worker images --cover-images names and collect the deployment's coverage after each capability profile: the server instances are restarted and what they wrote fetched from the deployment's bucket, each worker controller Pod is archived through kubectl exec, and the capability profile's coverage is merged into cover-<hosting-environment>-<capability-profile> in the run directory, the artifact baseline merge records as its entry. | true or false. | false: the run deploys the released images and collects no coverage. | in a managed-cloud-platform run from main that records coverage; preflight refuses it on a hosting environment whose provider cannot collect it. |
| `--directory` | `run.directory` | Directory preflight writes review.json to. | a new or empty directory. | none; it is required. | always; the workflow uploads review.json for the reviewer. |
| `--hosting-environment` | `run.hosting-environment` | Platform hosting environment of the capability profile: the directory of test/lab/hosting-environments that holds its file. | local-machine, aws, azure, gcp. | none; it is required. | always; a hosting environment whose environment.yaml has a managed cloud platform. |
| `--job-timeout-minutes` | `run.job-timeout-minutes` | Timeout of the CI job that runs the cloud run, in minutes; preflight refuses one shorter than the hosting environment's ttlMinutes bound. | a whole number of minutes. | 0, the run is not in a workflow job; preflight refuses 0 where GITHUB_ACTIONS is true. | in the managed-cloud-platform workflow, naming the job's timeout-minutes. |
| `--server-image` | `run.server-image` | Server image the hosting deployment runs. | an image reference pinned by @sha256. | none; any other provisioned test infrastructure refuses it. | with --cloud-inputs, naming the image the run tests. |
| `--worker-artifacts` | `run.worker-artifacts` | Published worker-artifacts.json whose images and chart the worker pool deployments install. | a path to worker-artifacts.json of schema 1, every image pinned by @sha256 and its chart an oci:// reference. | none; any other provisioned test infrastructure refuses it. | with --cloud-inputs, naming the file worker-artifacts.yml published. |

```sh
infraweave-lab preflight --hosting-environment aws --directory /tmp/infraweave-lab-review \
  --cloud-inputs aws=/secure/aws.json,azure=/secure/azure.json,gcp=/secure/gcp.json \
  --worker-artifacts /tmp/worker-artifacts.json \
  --server-image ghcr.io/weaveplatform/infraweave@sha256:<digest>
```

### `infraweave-lab controls`

Prints the help of `kubernetes` and `managed-cloud-platform`. `controls`
proves an infrastructure's failure controls that `verify` cannot, since
they provision and destroy: several owners' deployments, each owner's
records refused against the other's resources, and cleanup that removes
one owner and leaves the other.

```sh
infraweave-lab controls --help
```

#### `infraweave-lab controls kubernetes`

Provisions two owners' deployments of
`local-machine/kubernetes-worker-execution` on `local-k3s-cluster` into
`--directory`, one in `a` and one in `b`, and requires, in order:

1. both deployments verify;
2. `a`'s manifest rewritten to name `b`'s owner fails attachment, and `a`
   still verifies;
3. `a`'s cleanup journal rewritten to name `b`'s owner is refused before
   anything is destroyed, and both still verify;
4. `a`'s cluster, paused, fails verify, naming the check, and resumed,
   the same container verifies again;
5. destroying `a`, then cleaning it again, each verify absence while `b`
   still verifies.

Whatever happens, it then destroys each owner whose journal is still its
own, writes `controls.json` and prints it, and fails naming the first
control that fails; a failed cleanup keeps that owner's journal for
`down`. CI runs it before `kubernetes-worker-execution`.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--directory` | `run.directory` | Directory to provision both owners' deployments into, one subdirectory each, with controls.json beside them. | a new or empty directory. One with anything in it is refused, so an earlier deployment is never adopted. | none; it is required. | always. |
| `--docker` | `run.docker` | Docker CLI the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires it to reach a daemon. | a path, or a name looked up on the PATH. | docker on the PATH. | when the Docker CLI is not on your PATH. |
| `--root` | `run.root` | Terraform root the local-docker-services and local-k3s-cluster infrastructures apply; other infrastructures ignore it. | a directory, relative to the repository or absolute. | test/terraform/local-docker-services. | to try a changed copy of the services root. up, verify and down of one deployment must name the same root. |
| `--terraform` | `run.terraform` | Terraform executable the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires the release test/deps pins, and fails naming both versions when it differs. | a path, or a name looked up on the PATH. | terraform on the PATH. | when the terraform on your PATH is not the pinned release. |

```sh
infraweave-lab controls kubernetes --directory /tmp/kubernetes-controls
```

#### `infraweave-lab controls managed-cloud-platform`

Proves `managed-cloud-platform` for each committed cloud hosting
environment (`aws`, `azure`, `gcp`) on the fake provider, reaching no
cloud and needing no secret. `fake.Environment` swaps the hosting
deployment, worker cluster and worker pool deployment roots for the
fixture roots, which real Terraform applies into a fake cloud directory
for each worker pool cloud, read back by a `fake.Provider` for that cloud.
The run-state store is a directory, the runner services root starts
its services on Docker, and onboarding, `kubectl`, each
cluster's API and the GitHub API are stand-ins on loopback. Into
`--directory`, one subdirectory for each hosting environment, it
requires, in order:

1. Preflight passes, and `review.json` names every worker
   pool cloud and the `github-app` prerequisite `ok`; with the App's
   webhook leased, Preflight fails naming the App and provisions nothing;
2. Up then Attach: the manifest verifies and the journal is in
   the run-state store;
3. a journal naming another owner is refused by Down
   before anything is destroyed;
4. a second deployment whose last worker pool cloud's
   cluster root is told to fail (`fail = true`) fails Up, and its Down
   still leaves nothing on any cloud;
5. a new `Platform`, given only the first deployment's owner
   and the store, resumes into an empty directory and tears down:
   offboarding `skipped-resumed`, every cloud's readback empty, and
   `runs/<owner>/` gone;
6. a resource put back into the fake cloud under the
   owner's label makes a further Down fail, its readback inventory naming
   it `present`;
7. a whole `--coverage` run of the hosting environment's capability
   profiles on a third deployment, on stand-in `-cover` images, with a
   stand-in `go test` that fails the first, records the first failed and
   the others passed, `cloud-credential-federation` among them, which
   applies the fixture credential-federation root of every run deploys
   into cloud and records all 27 combinations `proven` from the
   admissions the stand-in records for its feature's verdicts, each with its own `result.json` and the coverage
   the fake cloud's server and each worker pool cloud's controller Pod
   yield merged into its `cover-<hosting environment>-<capability
   profile>/`, records an empty `leftovers.json` for each on the deployed
   target, `deployed-server-journeys`, and tears down once, leaving
   nothing on any cloud or in the store.

Each hosting environment's cleanup bound is lowered to two minutes, and
the last control's to fifteen seconds, since a readback waits out its
bound for a resource that stays. Whatever happens, it then tears down
every deployment whose journal is still its own, writes `controls.json`
(`{schema, environments: {<name>: {controls: [{name, passed, error}]}},
passed}`, each control named by the sentence it proves), prints it, and fails naming the first control that fails. CI
runs it as the Quality gate's `cloud-controls` job, which the test selection's
`cloud-controls` check selects.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--directory` | `run.directory` | Directory to provision every hosting environment's deployments into, one subdirectory each, with controls.json beside them. | a new or empty directory. One with anything in it is refused, so an earlier deployment is never adopted. | none; it is required. | always. |
| `--docker` | `run.docker` | Docker CLI the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires it to reach a daemon. | a path, or a name looked up on the PATH. | docker on the PATH. | when the Docker CLI is not on your PATH. |
| `--root` | `run.root` | Terraform root the local-docker-services and local-k3s-cluster infrastructures apply; other infrastructures ignore it. | a directory, relative to the repository or absolute. | test/terraform/local-docker-services. | to try a changed copy of the services root. up, verify and down of one deployment must name the same root. |
| `--terraform` | `run.terraform` | Terraform executable the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires the release test/deps pins, and fails naming both versions when it differs. | a path, or a name looked up on the PATH. | terraform on the PATH. | when the terraform on your PATH is not the pinned release. |

```sh
infraweave-lab controls managed-cloud-platform --directory /tmp/cloud-controls
```

#### `infraweave-lab controls managed-cloud-platform down`

Takes down what a cancelled `controls managed-cloud-platform` run left
below `--directory`. It finds every journal, `deployment.json`, at any
depth, and takes down each one that is not of kind
`managed-cloud-platform` as `down --directory` does: the runner's
services, such as PostgreSQL on Docker. It leaves each `managed-cloud-platform`
journal and names it, since that journal's teardown reaches its clouds'
real providers, while the fake clouds are files below the directory. It
prints each directory it takes down or leaves and each `cleanup.json`,
goes on to the next journal after a teardown fails, and fails naming
each teardown that failed. A `--directory` that does not exist holds no
deployment, and the command passes. The Quality gate's `cloud-controls`
job runs it under `always()` after the controls.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--directory` | `run.directory` | Directory a controls managed-cloud-platform run provisioned into. | a directory, searched at every depth for deployment.json. | none; it is required. | always, after the controls, even when they were cancelled. |
| `--docker` | `run.docker` | Docker CLI the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires it to reach a daemon. | a path, or a name looked up on the PATH. | docker on the PATH. | when the Docker CLI is not on your PATH. |
| `--root` | `run.root` | Terraform root the local-docker-services and local-k3s-cluster infrastructures apply; other infrastructures ignore it. | a directory, relative to the repository or absolute. | test/terraform/local-docker-services. | to try a changed copy of the services root. up, verify and down of one deployment must name the same root. |
| `--terraform` | `run.terraform` | Terraform executable the local-docker-services and local-k3s-cluster infrastructures run. Preflight requires the release test/deps pins, and fails naming both versions when it differs. | a path, or a name looked up on the PATH. | terraform on the PATH. | when the terraform on your PATH is not the pinned release. |

```sh
infraweave-lab controls managed-cloud-platform down --directory /tmp/cloud-controls
```

### `infraweave-lab progress`

`progress <directory>` prints the newest record of the first eight
`progress.jsonl` files under the directory as one line, `acceptance
progress` and JSON, at once and every 30 seconds until interrupted, which
ends it with exit 0. `go test` buffers a test's output until the test
ends; the acceptance harness appends to `progress.jsonl` as each
gherkin feature scenario and step runs, so this shows where a running acceptance
run is. Records keep bounded scalar fields only, never a request body or
an error. It reads the trace files alone and writes nothing.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--once` | none | Print one snapshot and exit. | true or false. | false: print a snapshot every 30 seconds until interrupted. | in a script that wants the progress as it stands; it is no setting, so no variable or file key sets it. |

```sh
infraweave-lab progress /tmp/policy-workflows --once
```

### `infraweave-lab tunnel`

Runs a cloudflared quick tunnel, which needs no account, from a public
`trycloudflare.com` URL to a local origin on the runner. The
`hosted-vcs-providers` infrastructure opens its own tunnel in process,
through the same package, as its webhook path, so GitHub, Bitbucket Cloud
and Azure DevOps can reach a run's ingress. A session directory, readable by its owner alone, holds one
session's `session.json`, `ready.json`, `stop.json` and `result.json`, and
cloudflared's own output never reaches an error or the log.

```sh
infraweave-lab tunnel --help
```

#### `infraweave-lab tunnel install`

Downloads the cloudflared release `test/deps` pins, verifies its checksum
and writes it to `--destination`, a new file executable by its owner.
Linux only; an existing file is refused.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--destination` | `tunnel.destination` | New file to write the verified cloudflared to. | a path that does not exist yet; an existing file is refused. | none; it is required. | once per CI job, before tunnel run. |

```sh
infraweave-lab tunnel install --destination "$RUNNER_TEMP/cloudflared"
```

#### `infraweave-lab tunnel run`

Starts `--binary` with an empty private configuration and none of this
process's credentials, tunnelling to `--origin`, in `--session-directory`.
It publishes the URL once cloudflared prints one, stops a tunnel that has
not opened within 45 seconds, runs until `tunnel stop` or an interrupt,
and records how the session ended in `result.json`.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--binary` | `tunnel.binary` | cloudflared executable to run. | the file tunnel install wrote. | none; it is required. | always. |
| `--origin` | `tunnel.origin` | Local origin the tunnel forwards to: the hosted-vcs-providers webhook ingress. | `http://127.0.0.1:<port>` or `http://localhost:<port>`, with no path; any other origin is refused. | none; it is required. | always. |
| `--session-directory` | `tunnel.session-directory` | Private directory of one tunnel session: run writes session.json, ready.json and result.json there, stop writes stop.json, and url reads ready.json. | a directory readable by its owner alone; run needs one that holds no earlier session. | none; it is required. | always; pass the same directory to run, url and stop. |

```sh
infraweave-lab tunnel run --binary "$RUNNER_TEMP/cloudflared" --origin http://127.0.0.1:8099 \
  --session-directory "$RUNNER_TEMP/tunnel" &
```

#### `infraweave-lab tunnel url`

Waits up to `--wait` for the tunnel in `--session-directory` to open and
prints its URL. It fails naming how cloudflared ended when it ended before
printing its URL, the 45-second bound when it printed none within it, or
the wait. It reads the session directory alone and writes nothing.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--session-directory` | `tunnel.session-directory` | Private directory of one tunnel session: run writes session.json, ready.json and result.json there, stop writes stop.json, and url reads ready.json. | a directory readable by its owner alone; run needs one that holds no earlier session. | none; it is required. | always; pass the same directory to run, url and stop. |
| `--wait` | `tunnel.wait` | How long url waits for the tunnel to open. | a duration, such as 30s or 2m; 0 checks once. | 1m0s | to wait longer on a slow runner, or 0 to poll from a script. |

```sh
public=$(infraweave-lab tunnel url --session-directory "$RUNNER_TEMP/tunnel" --wait 2m)
```

#### `infraweave-lab tunnel stop`

Writes `stop.json` to ask the tunnel in `--session-directory` to stop,
waits up to 15 seconds for its recorded end, and fails when a tunnel that
opened exited on its own rather than on request.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--session-directory` | `tunnel.session-directory` | Private directory of one tunnel session: run writes session.json, ready.json and result.json there, stop writes stop.json, and url reads ready.json. | a directory readable by its owner alone; run needs one that holds no earlier session. | none; it is required. | always; pass the same directory to run, url and stop. |

```sh
infraweave-lab tunnel stop --session-directory "$RUNNER_TEMP/tunnel"
```

### `infraweave-lab app`

Manages the GitHub App the `hosted-vcs-providers` infrastructure's github
provider receives webhooks through. Between runs its hook is parked at a
fixed URL; a run leases the hook to its own tunnel after journaling how to
restore it. The App's credentials come from the environment alone, never
a flag or a file, and every error is scrubbed of them.

```sh
infraweave-lab app --help
```

#### `infraweave-lab app secret`

Derives the App's webhook secret from the App ID in
`INFRAWEAVE_TEST_VCS_USER` and the private key in
`INFRAWEAVE_TEST_VCS_TOKEN`, writes it to `--secret-file`, a new private
file, and prints the key's fingerprint and the readiness value to record
as `LAB_GITHUB_HOOK_READY`. It makes no API call. An operator runs it
once, at setup.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--secret-file` | `app.secret-file` | New private file to write the derived webhook secret to. | a path that does not exist yet; an existing file is refused. | none; it is required. | once, when an operator sets up the App's webhook secret. |

```sh
INFRAWEAVE_TEST_VCS_USER=<app id> INFRAWEAVE_TEST_VCS_TOKEN="$(cat app.pem)" \
  infraweave-lab app secret --secret-file ./webhook-secret
```

#### `infraweave-lab app check`

Fails, naming the variable at fault, unless `LAB_GITHUB_APP_ID` and
`LAB_GITHUB_APP_PRIVATE_KEY` hold a valid App key,
`LAB_GITHUB_HOOK_READY` is that key's readiness and
`LAB_GITHUB_HOOK_PARKED_URL` is a valid parked URL. No API call, no file,
no flag. The `hosted-vcs-providers` infrastructure's github provider runs
the same check in its preflight and then compares the App's live hook
with the parked one; `app check` stays the local check an operator runs
after setup.

```sh
infraweave-lab app check
```

#### `infraweave-lab app restore`

Restores the App hook of every cleanup journal in `--journal-directory`
(the manifest's `vcs.hookJournals`) through the GitHub API, verifying
every changed property, and fails naming each hook it cannot restore. It
reads the App ID and key from `INFRAWEAVE_TEST_VCS_USER` and
`INFRAWEAVE_TEST_VCS_TOKEN`; a directory without journals needs no
credential. The `hosted-vcs-providers` Down restores the hooks of its
run's journals itself; run it by hand for a run whose directory is gone.

`--parked` parks the hook when no journal survives, as when a cloud run's
machine died and took its run directory with it: it points the hook of
the App in `LAB_GITHUB_APP_ID` and `LAB_GITHUB_APP_PRIVATE_KEY` at
`LAB_GITHUB_HOOK_PARKED_URL` and reads it back, failing unless the live
hook is parked. Set the three variables to the values of the App whose
hook is leased; for a cloud run those are the `…_<CLOUD>` secrets of its
hosting environment. Park only when no run of the same hosting
environment is in flight: parking under a live run sends its deliveries
to the parked URL. Each hosting environment has its own App, so runs of
the others do not matter. Exactly one of `--journal-directory` and
`--parked` is given. Nothing parks a webhook without a person: neither
preflight, nor down, nor the reaper.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--journal-directory` | `app.journal-directory` | Private directory of the hook cleanup journals a hosted-vcs-providers run writes. | the run's hook journal directory, which the manifest's vcs.hookJournals names. | none; restore needs it or --parked. | after a github run on hosted-vcs-providers that failed, so the hook returns to its parked URL. |
| `--parked` | `app.parked` | Park the App's hook at its parked URL without a journal, reading it back. | true or false. The App is the one LAB_GITHUB_APP_ID, LAB_GITHUB_APP_PRIVATE_KEY and LAB_GITHUB_HOOK_PARKED_URL describe; for a cloud run, its hosting environment's. | false: restore from --journal-directory. | a run's machine died, its journals are gone, and no run of the same hosting environment is in flight: parking the hook under a live run sends that run's deliveries to the parked URL. Each hosting environment has its own App, so runs of the others do not matter. |

```sh
infraweave-lab app restore --journal-directory "$RUNNER_TEMP/vcs/hooks"
LAB_GITHUB_APP_ID=<app id> LAB_GITHUB_APP_PRIVATE_KEY="$(cat app.pem)" \
  LAB_GITHUB_HOOK_PARKED_URL=<parked url> infraweave-lab app restore --parked
```

### `infraweave-lab tls`

Prints the help of `issue`.

```sh
infraweave-lab tls --help
```

#### `infraweave-lab tls issue`

Creates `--directory`, new and readable by its owner alone, and writes
`gitea-ca.pem`, `gitea-cert.pem` and `gitea-key.pem`: a CA and a server
certificate it signs for `localhost`, `127.0.0.1` and `::1`, with
FIPS-compatible keys. The `local-docker-services` infrastructure issues
its own during `up`; this is for a deployment made another way.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--directory` | `tls.directory` | New directory to write the fixture to, readable by its owner alone. | a path that does not exist yet; an existing directory is refused. | none; it is required. | always. |

```sh
infraweave-lab tls issue --directory /tmp/gitea-pki
```

### `infraweave-lab password`

Prints the help of `hash`. The password is never a flag or a setting, so
it never appears in a process list or a file.

```sh
infraweave-lab password --help
```

#### `infraweave-lab password hash`

Reads the password as the first line of standard input and prints its
hash in `--scheme`: `pbkdf2`, the break-glass hash
`infraweave auth hash-password` prints, or `bcrypt` at cost 12, a Dex
static password. Spaces are part of the password; only the line's end is
trimmed, and an empty one fails.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--scheme` | `password.scheme` | Hash scheme. | pbkdf2 is the break-glass hash infraweave auth hash-password prints; bcrypt, at cost 12, is the hash of a Dex static password. | none; it is required. | pbkdf2 for an organization's break-glass credential, bcrypt for the static user of a deployment's Dex. |

```sh
printf '%s\n' "$password" | infraweave-lab password hash --scheme bcrypt
```

### `infraweave-lab seed-repository`

Pushes the fixed history every `hosted-vcs-providers` repository starts
with to the empty repository at its one argument, a clone URL: commits
`base`, `tagged` (with the annotated tag `v1`), `head` on `main`, and
`dev` on `head`. Every date and the identity are fixed and no git
configuration is read, so each push writes the commits
`internal/vcs/adapters/labrepo` names. `main` is pushed first and alone, so a host
that takes an empty repository's first branch as its default takes it.
The `hosted-vcs-providers` roots run it from each repository's
`local-exec` provisioner, with the executable the run passes as their
`lab_executable` variable. It takes no flags and no settings: with
`SEED_TOKEN` set, git authenticates as `SEED_USER` (`git` when unset)
through a credential helper that reads both from the environment, so the
token is in no argument and no file. git's standard error is passed
through, so the apply's retry sees a push that failed transiently.

```sh
SEED_USER=seeder SEED_TOKEN="$token" infraweave-lab seed-repository https://git.example/acme/infra.git
```

### `infraweave-lab teams-app-package`

Writes the app package of the test's Microsoft Teams bot, whose application
ID in Entra is the first argument, to the ZIP file of the second, readable by
its owner alone, and prints the file's name. The package is infraweave's own
with permissions besides that count only in the team the app is in: to read
its messages, and to read, make and delete its channels. An administrator
publishes it to the organisation's app list once, as
[chat-service-integration](chat-service-integration.md#microsoft-teams) says.
It takes no flags and no settings, and replaces an existing file.

```sh
infraweave-lab teams-app-package 22222222-2222-4222-8222-222222222222 infraweave-teams-lab.zip
```

### `infraweave-lab maps`

`maps` builds the read map `test-selection` reads; it prints its help. `test-selection` uses
the read map at a pull request's merge-base, or the newest older one, and
runs everything when none exists. Every pull request's run records the
reads its tests made and joins them with the read map its test selection read for
what Go's cache replayed, into `selection-maps-<merge commit>`, which holds
`reads.json` alone; on a push to `main`, the Publish workflow
(`selection-maps.yml`) finds the landed run with `maps landed` and rekeys
its read map to the pushed commit with `maps publish`. A push no passing
pull-request run tested runs the gate on the pushed commit in the Publish
run, which records `selection-maps-<pushed commit>` itself.

```sh
infraweave-lab maps --help
```

#### `infraweave-lab maps reads`

`maps reads -o reads.json --commit <commit> [--base <directory>]
<recording directory>` merges the JSON lines each test binary appended to
the directory `INFRAWEAVE_TEST_READS` named into the read map
`reads.json`, through `internal/platform/testkit/repofiles`' merge: each package directory with
the files its tests read outside it and the directories they walked, by
source, the recording job that read them, and as their union. The
recording directory holds one subdirectory per recording job's `reads-`
artifact, as the `maps` job downloads them: `reads-unit-<runner label>`
is `unit-linux`, `unit-darwin` or `unit-windows`,
`reads-local-machine-go-acceptance-packages` is `go-acceptance-packages`,
and `reads-<ID with - for />` is that capability profile or
parallel job partition ID of the catalogue. Any other entry, a recording file merged
into the directory itself included, is refused, naming it. Every package
with `TestUnit` or `go-acceptance-packages` `TestAcc` go test functions
that `go list` finds gets an entry: for each source, what its tests
recorded under it; with `--base`, `main`'s entry for a source that
recorded nothing, because Go's test cache replayed the package or the job
did not run; otherwise none, and an entry with no source is empty, so
`maps check` can tell a package the map never saw from one that reads
nothing. A recording of any other package, such as a nested fixture
module's test, and a deleted package drop out. A line that does not
decode, or a path that is not clean and relative, is refused, and so is a
commit that is not a full hash.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--base` | `maps.base` | Directory of main's read map that the run's test selection read, whose reads.json fills in what the run did not record. | a directory holding reads.json, as maps fetch writes it. | none; the map holds what the run recorded alone. | in CI, whenever the test selection read a read map. |
| `--commit` | `maps.commit` | Commit the recorded runs tested, which the map records. | a full 40-hex commit hash; anything else is refused. | none; the command refuses to run without it. | always; in CI, the commit the pull request's run tested, $GITHUB_SHA. |
| `--output`, `-o` | `maps.output` | File to write the read map reads.json to. | a path; its directory must exist, and an existing file is replaced. | none; the command refuses to run without it. | always, naming the file the selection-maps artifact uploads. |

```sh
infraweave-lab maps reads -o reads.json --commit "$GITHUB_SHA" --base main-maps reads/
```

#### `infraweave-lab maps fetch`

`maps fetch -o <directory> <commit>` downloads, with `gh`, the read map
of the record of the commit or of the newest of its 50 first parents that
has one, as `test-selection` finds the read map of a merge-base, and writes its
`reads.json` into the directory, which it creates; an artifact that holds
any other file is refused. The record is the `selection-maps-<commit>`
artifact `main` published or, before the Publish workflow finishes, the
landed pull request's run's of the same tree, rekeyed to the commit. The
`maps` job fetches the read map the test selection read this way, or that of the
pull request's base when a run-everything path kept the test selection from reading
one, so a package Go's cache replayed keeps `main`'s reads. Finding none,
or a read map of another schema or commit, fails it.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--output`, `-o` | `maps.output` | Directory to write reads.json into. | a path; it is created, and an existing read map in it is replaced. | none; the command refuses to run without it. | always. |

```sh
infraweave-lab maps fetch -o main-maps "$(jq -r .base test-selection.json)"
```

#### `infraweave-lab maps landed`

`maps landed --commit <commit> --output <file>` finds, with `gh`, the
pull request that landed as the `main` commit and its newest successful
quality-gate run whose `test-selection` artifact names a merge commit with the
commit's tree, and appends `run=<run id>`, `merge=<merge commit>` and
`packs=<true or false>` to the file. The run's unexpired
`selection-maps-<merge commit>` and `coverage-baseline-<merge commit>`
artifacts are the record; one the run's test selection was not due to record, as
for a documentation change, it did not upload, and the commit's tree
then holds its first parent's, at most 3 parents deep, which `landed`
appends as `maps-from=<parent>` or `baseline-from=<parent>`. `packs` is
false for a run in mode `packages`, which packed no Go cache. The
Publish workflow's `find` job runs it with `$GITHUB_OUTPUT`, and its
other jobs publish what that run recorded, or fetch and republish the
parent's, under the pushed commit; `test-selection`, `maps fetch` and
`baseline fetch` make the same lookup while the Publish workflow has not
finished. A commit no pull request landed, or whose pull request no
successful run tested on that tree, as one merged behind `main` or with a
red run, or whose run lacks an artifact it was due to upload, appends
nothing, says so and exits 0; the Publish workflow then runs the gate on
the pushed commit, which records it.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--commit` | `maps.commit` | Main commit to find the landed run of. | a full 40-hex commit hash. | none; the command refuses to run without it. | always; in CI, the pushed commit, $GITHUB_SHA. |
| `--output`, `-o` | `maps.output` | File to append run=, merge=, packs= and any maps-from= and baseline-from= to. | a path; it is created when missing, and its lines are kept. | none; the command refuses to run without it. | always; in CI, $GITHUB_OUTPUT. |

```sh
infraweave-lab maps landed --commit "$GITHUB_SHA" --output "$GITHUB_OUTPUT"
```

#### `infraweave-lab maps wait`

`maps wait --commit <merge base>` waits for the record of the `main`
commit, so a test selection made afterwards diffs from the commit rather
than from an older record. First it waits for the record the pull request
which landed the commit leaves when its quality-gate run on its final
head passes: a pull request merged before its run passed leaves its
commit without a record until then. When that leaves no record, because
the landed run tested another tree, as for a pull request merged behind
`main`, or ended without passing, or no merged pull request or no run
landed the commit, it waits for the Publish run of the commit's push
(`selection-maps.yml`), which runs the gate on the pushed commit and
publishes `selection-maps-<commit>` and `coverage-baseline-<commit>`
when the gate's `selection maps` and coverage jobs end. It reads each run
every minute through the Actions API, and the published record each
minute while it waits for the Publish run, and stops 45 minutes after
that run started (`readmap.LandedBound`): the pull-request runs of
2026-12-18 to 2026-12-20 that ran the whole selection took 26 to 39
minutes. The Publish run starts at the merge, before the test selection
job of any pull request that merges into the commit, so both waits end
within the bound of that job's start. It does not wait when the commit has
a published or landed record, when a run has ended, when a bound has
passed, or when the push has no Publish run, queued or otherwise. It
prints one Markdown line naming the outcome (not needed, the landed run
passed, the wait ran out, the landed run failed, or why no landed run
records the commit and what the Publish run did), the runs and how long
it waited, and a line to standard error each time a run's status
changes. A Publish run that ends without the record, as when the gate
failed on the pushed commit, a bound that passes and a read of GitHub that
fails, which also prints a warning, leave the test selection as without
the wait: it diffs from the newest recorded ancestor and names the commit
it could not use. It exits 0 whichever way it ends. It reads records and
pull requests with `gh`, and the runs with `GH_TOKEN`, a token with
`actions: read`, `GH_REPO` and `GITHUB_API_URL`. The gate's
`test-selection` job runs it before it selects.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--commit` | `maps.commit` | Main commit whose landed run or publish run to wait for. | a full 40-hex commit hash. | none; the command refuses to run without it. | always; in CI, the merge base the gate's test selection diffs from. |

```sh
infraweave-lab maps wait --commit "$MERGE_BASE"
```

#### `infraweave-lab maps publish`

`maps publish -o <directory> --commit <commit> <maps directory>`
publishes the read map a landed pull request's run recorded for the
`main` commit whose tree that run tested: its commit becomes `--commit`.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--commit` | `maps.commit` | Main's commit the read map is published for. | a full 40-hex commit hash. | none; the command refuses to run without it. | always; in CI, the pushed commit, $GITHUB_SHA. |
| `--output`, `-o` | `maps.output` | Directory to write the published reads.json into. | a path; it is created, and an existing read map in it is replaced. | none; the command refuses to run without it. | always. |

```sh
infraweave-lab maps publish -o published --commit "$GITHUB_SHA" landed
```

#### `infraweave-lab maps check`

`maps check` checks the read map `main` published; the Publish workflow runs
it on every push to `main`, after publishing. It fetches the newest
`selection-maps-<commit>` artifact of `HEAD` or its 50 first parents with
`gh`, or reads `--directory`, and fails when:

- the read map's commit is more than `--max-age` older than `HEAD`,
  which means publishing stopped;
- a package of `HEAD` with `TestUnit` or `go-acceptance-packages`
  `TestAcc` go test functions has no entry in `reads.json`.

It prints the commits it compared and each problem as Markdown, for the
job summary. With no read map at all it fails too, as a test selection without one
runs everything. It runs `git`, `go list` and `gh`, and writes nothing.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--directory` | `maps.directory` | Directory holding the read map, reads.json. | a directory. | none; check fetches the newest `selection-maps-<commit>` artifact of HEAD or its first parents with gh. | to check a read map you recorded or downloaded. |
| `--max-age` | `maps.max-age` | How much older than HEAD the read map's commit may be. | a Go duration, such as 24h or 36h. | 24h0m0s | to tolerate a longer gap, such as after a quiet weekend. |

```sh
infraweave-lab maps check --directory selection-maps
```

### `infraweave-lab misses`

`misses --results <directory> --base-results <directory> --base <commit>`
confirms selection misses. A pull request runs only the
parallel job partitions and capability profiles its test selection selects, so a feature an earlier change broke without selecting it passes
unseen until a later test selection selects it. When a job of a pull request fails,
the `misses` job runs each failed feature again on the pull request's
base, through `infraweave-lab run --hosting-environment
<hosting-environment> --capability-profile <capability-profile>
--features` as the failing run ran it, with `--parallel-job-partition`
when it ran in one, and `misses` reads both sets of results: a directory
per job, whose `cucumber.json` files give the features with a failed or
undefined step and whose `result.json` the `capabilityProfile`,
`parallelJobPartition` and FIPS mode. Every test selection selects every package,
since Go's test cache, not the test selection, decides which packages run, so only a
feature can be a miss. A feature that fails on the base too is a confirmed
miss of an earlier change: `main` is red, and the selector is to be fixed
so that the change that broke it selects it, unless a pull request in
`--merged-results` failed it the same way in its own run and merged all
the same, which the report names instead. Each confirmed miss names the
feature and the capability profile, parallel job partition and FIPS mode
that ran it; `--output` writes them as JSON, from which the `misses` job
opens or updates a `selector-miss` issue per miss. Nothing joins a miss
into a map.

It prints the report as Markdown, exits 0 whatever failed, and 1 only
when it cannot read the results or the base; the pull request's
own jobs decide whether it can merge.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--base` | `misses.base` | Commit the reruns tested: the pull request's base. | a full 40-hex commit hash. | none; the command refuses to run without it. | always; in CI, the pull request's base commit. |
| `--base-results` | `misses.base-results` | Directory of the reruns on the base. | a directory laid out as --results, one subdirectory per rerun. | none; the command refuses to run without it. | always. |
| `--merged-results` | `misses.merged-results` | Directory of the merged pull requests' results. | a directory with a subdirectory per pull request number, each laid out as --results. | none; every feature that fails on the base too is a confirmed miss. | in CI, with the newest pull requests merged up to the base. |
| `--output` | `misses.output` | File to write the confirmed misses to as JSON. | a path; its directory must exist, and an existing file is replaced. | none; only the Markdown report prints. | in CI, for the selector-miss issue. |
| `--results` | `misses.results` | Directory of the pull request's results. | a directory with a subdirectory per job, holding its cucumber.json files and the result.json infraweave-lab's run wrote; the subdirectory names where each failure failed. | none; the command refuses to run without it. | always. |

```sh
infraweave-lab misses --results results --base-results base --base "$BASE" --output misses.json
```

#### `infraweave-lab misses rerun`

`misses rerun --results <directory>` reads the pull request's results as
`misses` does and prints, as JSON, one run per capability profile,
parallel job partition and FIPS mode with its failed features,
`[{"capabilityProfile": "local-machine/product-feature-acceptance",
"parallelJobPartition": "core", "fips": false, "features":
["features/x.feature"]}]`, which the `misses` job runs on the base.
`parallelJobPartition` is left out for a capability profile that ran none,
and a failure whose job left no `result.json` names no capability profile
and is left out.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--results` | `misses.results` | Directory of the pull request's results. | as misses --results. | none; the command refuses to run without it. | always. |

```sh
infraweave-lab misses rerun --results results
```

### `infraweave-lab bootstrap`

`bootstrap <root>/<cloud>` applies one of the one-time roots under
`test/terraform/cloud`, such as `landing-zone/aws`, whose state lives in
the state bucket, and writes the GitHub environment or repository
secrets that `test/terraform/cloud/bootstrap.yaml` maps from its outputs. The mapping
is strict YAML: the default bucket, its region, the backend profile and
the operator user, then `repository.manual`, the repository-level secrets
a maintainer writes by hand that no root owns, which every job reads
whatever environment it waits on, then each root's state key, the roots
it requires, its `environment` or `repository: true` for the repository
itself, `secrets` (secret name to output, then a key path into the
output's object) and `manual`, the secrets there a maintainer writes by
hand. A repository secret's name is listed once, and no environment root
may list one, since an environment secret of the same name wins in that
environment's jobs.
The roots' backend blocks name no bucket: `init` names it with
`-backend-config=bucket=<bucket>`, the `--state-bucket` setting, by
default the mapping's, which preflight and `--check` read too.

It refuses to run when `CI` or `GITHUB_ACTIONS` is set. Preflight then
fails naming the check: `inputs` (the root's `terraform.tfvars` sets every
variable without a default), `operator identity` (the `infraweave-lab`
AWS profile signs in as `user/infraweave-lab-operator`), `state bucket`,
`prerequisite <root>` (that root's state is in the bucket) and
`GitHub environment <name>`, or `GitHub sign-in` for a repository root. It prints the plan's summary, redacted, and
applies that saved plan only after you type the root's name at
`Type <root>/<cloud> to apply this plan:`; anything else, or the end of
the input, applies nothing. There is no `--yes`. An empty plan skips the
prompt. Each mapped output is then sealed to the environment's or the
repository's public key and written through the GitHub API as your `gh auth token`; no value is
printed, logged or passed as an argument. The runbook is in
[bootstrap.md](bootstrap.md).

`--check [<root>/<cloud>]` applies nothing: it prints the repository
secrets the repository lacks, `repository.manual`'s and the repository
roots' (`repository: missing ...`; for a named environment root
skipped, for a named repository root that root's alone), then, per environment, the mapped and manual secrets the
environment lacks and the secrets it holds under a repository secret's
name (`<environment>: shadows the repository secrets ...`), then per root
`applied` or `not applied` by whether its state is in the state bucket,
which it reads as the state profile, and fails when any secret or state
is missing or any repository secret is shadowed. It reads secret names
only, through the repository and environment secrets APIs.

The directory keeps the log, scrubbed of every output value, and
`bootstrap.json`: the redacted plan summary, whether it applied, and the
names of the secrets written. The saved plan, which holds the plan's
values, is deleted when the command ends.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--check` | none | List the mapped secrets each environment lacks and each root whose state is missing, and apply nothing. | with no argument, every environment the mapping names; with `<root>/<cloud>`, that root's environment, secrets and state alone. | off; bootstrap plans and applies the root. | after bootstrapping a root, and before the weekly cloud runs, to prove every secret they read is set. It fails when any is missing. |
| `--directory` | `bootstrap.directory` | Private directory for the stage's provider data, log, saved plan and bootstrap.json. | a directory, created readable by its owner alone; the saved plan is deleted once applied or refused. | a new private temporary directory, whose path bootstrap prints. | to keep the log and bootstrap.json in a known place as the evidence of an apply. |
| `--repo` | `bootstrap.repo` | GitHub repository whose environments get the secrets. | owner/name. | weaveplatform/infraweave. | to bootstrap a fork's environments. |
| `--state-bucket` | `bootstrap.state-bucket` | S3 bucket that holds every one-time root's state: init names it with `-backend-config=bucket=`, and preflight and `--check` read it. | an S3 bucket name, the bucket `state/aws` created. | `state.bucket` in `test/terraform/cloud/bootstrap.yaml`. | for a second set of provisioned test infrastructure, whose `state/aws` created a bucket of its own name, as S3 bucket names are global. |
| `--terraform` | `bootstrap.terraform` | Terraform executable that applies the root. | a path, or a name on the PATH. | terraform on the PATH. | to use a Terraform other than the one on the PATH, such as the release test/deps pins. |

```sh
infraweave-lab bootstrap --check landing-zone/aws
```

### `infraweave-lab fips-gate`

The `fips-only` check: every certified FIPS shard the test selection selects must
have passed on the exact source the run tested. Each FIPS job records its
shard's receipt; `fips-only` checks every receipt the run's attempts
uploaded. A shard is `unit`, `go-acceptance-packages` or a
parallel job partition of the FIPS matrix `matrix parallel-job-partitions --fips` prints.

```sh
infraweave-lab fips-gate --help
```

#### `infraweave-lab fips-gate record`

Writes the shard's receipt, `result.json`, and the source it tested,
`revision.json`, into `--directory`, which it creates. The source is
`PR_HEAD`, `PR_BASE`, `GITHUB_RUN_ID`, `GITHUB_RUN_ATTEMPT` and git's
commit and tree of the checkout. The receipt holds `--shard`, `--status`
(the acceptance run step's outcome) and the seconds since the Unix time in
`--started`. A shard whose step succeeded must prove it, or `record`
fails: a parallel job partition by `cover/accept/cucumber.json` with at
least one gherkin feature scenario and step and every step passed,
`go-acceptance-packages` by
`cover/go-acceptance-packages/runtime-crypto-mode.txt` naming the
certified module. The receipt holds counts, never a
gherkin feature scenario's name or text.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--directory` | `fips-gate.directory` | Directory to write result.json and revision.json into. | a directory; record creates it. | none; it is required. | always; upload result.json for check. |
| `--shard` | `fips-gate.shard` | Shard the job ran. | unit, go-acceptance-packages, or a parallel job partition of the FIPS matrix. | none; it is required. | always. |
| `--started` | `fips-gate.started` | File holding the Unix time the shard began, in seconds. | a file date +%s wrote. | none; it is required. | always. |
| `--status` | `fips-gate.status` | Outcome of the job's acceptance run step. | success, failure, cancelled or skipped, as `steps.<id>.outcome` gives it. | none; it is required. | always; record runs even after the acceptance run failed. |

```sh
infraweave-lab fips-gate record --shard go-acceptance-packages --status "$STEP_STATUS" \
  --started "$RUNNER_TEMP/fips-started" --directory "$RUNNER_TEMP/validation"
```

#### `infraweave-lab fips-gate check`

Reads every `result.json` below `--directory` and the FIPS jobs' results
from `FIPS_CHILDREN`, the `needs` context as JSON, and fails unless:

- `fips-unit` succeeded when `--unit` and was skipped otherwise, and
  `fips-tests` succeeded when `--matrix` lists a shard and was skipped
  otherwise;
- the matrix lists each shard once, never `unit`, with its own
  parallel job partition (none for `go-acceptance-packages`) and a budget above 60
  and at most 90 minutes, and holds `go-acceptance-packages` and the unit
  shard when `--everything`;
- every receipt names a selected shard and an attempt of this run up to
  the current one, describes the tested source and run, and is the only
  one for its shard and attempt;
- each selected shard's latest attempt succeeded, with the crypto mode for
  `go-acceptance-packages` and a nonempty census for a
  parallel job partition. A partial rerun keeps an earlier attempt's success.

It writes `summary.json` into the directory and prints each shard's
seconds and attempt. Give the booleans as `--unit=<value>`.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--directory` | `fips-gate.directory` | Directory holding the receipts of every attempt, at any depth. | a directory; check writes summary.json into it. | none; it is required. | always: where the fips-result-* artifacts were downloaded. |
| `--everything` | `fips-gate.everything` | Whether the test selection selected everything, which needs unit and go-acceptance-packages. | true or false; give it as `--everything=<value>`. | true. | on a pull request whose test selection selects less than everything. |
| `--matrix` | `fips-gate.matrix` | FIPS matrix the test selection selected. | the JSON infraweave-lab matrix parallel-job-partitions --fips prints. | none; it is required. | always. |
| `--unit` | `fips-gate.unit` | Whether the test selection selected unit packages, so fips-unit ran. | true or false; give it as `--unit=<value>`. | true. | on a pull request whose test selection selects no unit package. |

```sh
infraweave-lab fips-gate check --directory "$RUNNER_TEMP/fips-results" \
  --matrix "$FIPS_MATRIX" --unit=true --everything=false
```

### `infraweave-lab revision`

Records the source and run a job tested, for its `validation-` artifact.
Package `internal/devtools/lab/revision` owns `revision.json` and its one
writer, which `revision record` and `fips-gate record` both call, so
every job's record has the same fields. The `ci` rule `evidence` accepts
a `validation-` artifact only from a Bash step that runs one of the two,
with `PR_HEAD` and `PR_BASE` set.

```sh
infraweave-lab revision --help
```

#### `infraweave-lab revision record`

Writes `revision.json` into `--directory`, which it creates:
`{head, base, checkout, tree, run, attempt}`, from `PR_HEAD`, `PR_BASE`,
git's commit and tree of the checkout, `GITHUB_RUN_ID` and
`GITHUB_RUN_ATTEMPT`. A scheduled or dispatched run gives its own commit
as `PR_HEAD` and an empty `PR_BASE`. It fails when `PR_HEAD`,
`GITHUB_RUN_ID` or a positive `GITHUB_RUN_ATTEMPT` is missing, or git
cannot name the checkout. A job that builds no `infraweave-lab` runs it
with `go run ./tools/infraweave-lab`.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--directory` | `revision.directory` | Directory to write revision.json into. | a directory; record creates it. | none; it is required. | always; upload revision.json as the job's validation- artifact. |

```sh
PR_HEAD="$HEAD" PR_BASE="$BASE" infraweave-lab revision record --directory "$RUNNER_TEMP/validation"
```

### `infraweave-lab mtimes`

Sets every file of `HEAD`'s tree in the repository holding the working
directory to a time derived from its content, then every directory
holding one, the root and every directory directly in it to one fixed
time, 2000-01-01. Go's test cache keys a file a test opens by its size and
modification time, and a directory a test lists by its own stat and its
entries' names and stats; a checkout stamps every file with the time it
wrote it, so without this a test that opens a file runs again in every
checkout. A time taken from content is the same in every checkout that
holds the content, a pull request's run and its squash merge on `main`
alike, where a commit's time would differ and rerun, on every pull request
after a merge, each test that opens a file the merge changed. The fixed
directory time keys a listing on what the directory holds, so a change
below it reaches only the tests that read the changed file. The root's
directories are entries of every listing of the root, and their times move
without a tracked file changing: git moves `.git`'s whenever it takes its
index lock, as the `git status` of `go build`'s version stamping does, and
a run's outputs move `cover`'s and `bin`'s. `unit` restamps them before
its tests, and its tests' and `go-acceptance-packages`' git commands run
with `GIT_OPTIONAL_LOCKS=0`, which takes no lock for an optional index
refresh. CI runs `mtimes` after the checkout, which needs no history, and
before `make test`.

It runs `git ls-tree -r -z --full-tree HEAD` and `git diff --no-renames
--name-only -z HEAD`. A file's time is 1980-01-01 plus the first 60 bits
of its object ID, as 100-nanosecond ticks, modulo the ticks before
2000-01-01: in the past, as Go refuses to cache a test that opened a file
modified in its last two seconds, and on a tick NTFS stores exactly. Two
contents of one file that share both a size and a time replay each
other's results; with about 6.3e15 ticks that is a chance of about one in
6e15. A path missing from the working tree, a symbolic link, a file that
differs from `HEAD` and one `HEAD` does not hold keep their times: stamped
with `HEAD`'s content's time, an edit of the same size would replay a
stale cached result. It changes times alone, never content, takes no flag
and prints `mtimes: set <n> files to their content's time and <m>
directories to 2000-01-01`.

```sh
infraweave-lab mtimes
```

### `infraweave-lab changed`

`changed --workflow <file> --job <name>` decides whether a scheduled job
has something to run: nothing reruns unchanged code on a schedule, so the
job runs only when something it covers changed since its last pass. The
last pass is the newest of the workflow's newest 100 completed runs on
`main`, other than the deciding run (`GITHUB_RUN_ID`), in which every job
of that name, or matrix leg of it (the name, a space and more), concluded
success; a run that skipped the job is no pass, and so is a run of another
head branch. `changed` diffs that run's commit to `HEAD`.

`changed --status-context <context>` takes the last pass from a commit
status instead of a workflow run: the newest of `main`'s newest 300
commits whose combined status holds the context in state `success`, read
with one `gh api graphql` query for each 100 commits. It serves a
capability profile of a cloud hosting environment, whose job runs every
profile, so no job name tells one profile's pass from another's. It is
refused beside `--workflow`, `--job` and `--inputs`, since a status belongs
to a commit and no run's artifacts exist to compare. A context no commit
holds counts as a change; everything else about the decision is the same,
and the Markdown line names the context in place of the job.

A scheduled run of a catalogue capability profile names it with
`--hosting-environment` and `--capability-profile`, and `changed` derives
its inputs, refusing `--packages`, `--paths` and
`--parallel-job-partitions` beside them. A changed path counts when it is:

1. one of its capability profile files: its YAML, its hosting
   environment's `environment.yaml` when there is one, and
   `gherkin-placement.yaml` for a profile of gherkin feature scenarios;
2. under one of its Terraform roots, or under a local module (a literal
   `source` starting `./` or `../`) a root names, followed transitively; a
   source that is not a literal or that leaves the repository fails the
   derivation;
3. a feature file it runs, as its placement group or tag expression
   selects them;
4. an input of a package that (a) its test binary links, `test/acceptance`
   or each package with a `TestAcc` test; (b) its provisioned test
   infrastructure's package or any package below it links; (c) a shipped
   binary under `cmd/` links, for a profile that runs the process; or
   (d) `cmd/infraweave` links, the binary the server and worker images
   copy, for a profile that runs against a deployment; and `go.mod` and
   `go.sum` whenever it has packages;
5. a path main recorded its test binaries reading, in the recorded reads
   of the newest first-parent commit of `HEAD` that has them.

Each reason names the changed path and the rule that matched it.

A scheduled run that runs part of a capability profile names itself with
`--scheduled-run`: `postgres-next`, `stress` or `vendors-upstream`.
`changed` takes its packages, paths and parallel job partitions from the
capability profile files that declare `postgresNext`, `stress` or
`vendorsUpstream`, and a change to one of those files counts too. It
refuses `--packages`, `--paths`, `--parallel-job-partitions`, a
capability profile and `--status-context` beside it. No workflow lists
its inputs by hand. A change to declared or listed inputs counts when:

- a changed path matches the paths, `--paths`;
- a changed path is an input of the main-module packages, `--packages`, and
  their tests depend on, as `go list -deps -test` lists them: a source,
  test or embedded file, a Go file added to or deleted from their
  directories, their `testdata`, or `go.mod` and `go.sum`, which pin every
  dependency's version;
- the test selection from the last pass's commit selects one of
  `--parallel-job-partitions`, or everything;
- the `--inputs` file differs from the one file of the `inputs-<job>`
  artifact the last pass uploaded, or that pass kept none.

Whatever it cannot establish counts as a change, so the job runs: no pass,
a commit the checkout lacks, a `gh`, `git`, `go list` or test selection failure, or
inputs it cannot derive.
It prints its decision as one Markdown line for the job summary,
`**<job>** has nothing to run: nothing it covers changed since its last
pass, ...` or `**<job>** runs: <reasons>. ...`, and appends
`<key>=<true|false>` (`run` unless `--key` names another) and
`last-pass=<commit>` to `--output`. It exits 0 whatever it decides, and 1
only when the settings name no workflow, no job or nothing the job covers,
name a capability profile or a scheduled run beside a hand list, one
selector without the other or an unknown scheduled run, or `--output` cannot be written.

A workflow runs it in a `changed` job that the scheduled jobs need, so a
job with nothing to run is skipped and is no pass; a dispatched run skips
the decision and always runs. The decision needs the full history
(`fetch-depth: 0`) and `actions: read`.

| Workflow | Job | What it covers |
|---|---|---|
| `vcs-provider-integration.yml` | `local-machine · vcs-provider-integration` | `--hosting-environment local-machine --capability-profile vcs-provider-integration`, its derived inputs |
| `chat-service-integration.yml` | `local-machine · chat-service-integration`, once for each chat service | `--hosting-environment local-machine --capability-profile chat-service-integration`, its derived inputs, with `--status-context local-machine/chat-service-integration/<service>` |
| `nightly.yml` | `postgres=next` | `--scheduled-run postgres-next`: the store packages and the next major's image |
| `nightly.yml` | `stress=true`, the weekly run | `--scheduled-run stress`: the parallel job partitions it runs |
| `vendors-upstream.yml` | `vendors=upstream` | `--scheduled-run vendors-upstream`: the readers' package; and `--inputs`: the release indexes as `tools/vendorsfixtures` trims them, without their fetch dates |

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--capability-profile` | `changed.capability-profile` | Capability profile whose inputs the job covers, derived from its files, its roots, its features, what its test binary, its provisioned test infrastructure and the shipped binaries link, and what its test binary read on main. | a capability profile of --hosting-environment. | none. | with --hosting-environment; --packages, --paths and --parallel-job-partitions are refused beside it. |
| `--hosting-environment` | `changed.hosting-environment` | Hosting environment of the capability profile whose inputs the job covers. | local-machine, aws, azure or gcp. | none. | with --capability-profile, for a scheduled run of a catalogue capability profile. |
| `--inputs` | `changed.inputs` | File of the job's inputs from outside the repository. | a path; it counts as changed when it differs from the one file of the last pass's `inputs-<job>` artifact, or when that pass kept none. | none. | for a job that reads the network, such as the release indexes vendors=upstream reads; its run uploads the file as `inputs-<job>`. |
| `--job` | `changed.job` | The job's name in the workflow's runs. | a job's name; a matrix job's legs, named it, a space and more, count as it, as does a job whose name holds it as one of its " · "-separated parts, such as postgres=next. | none; required. | always. |
| `--key` | `changed.key` | Output name the decision is appended to --output under. | a GitHub Actions output name. | run. | when one step writes several decisions. |
| `--output` | `changed.output` | File the decision is appended to as `<key>=<true\|false>` and `last-pass=<commit>`. | a path. | none; only the Markdown line prints. | in Actions, as "$GITHUB_OUTPUT". |
| `--packages` | `changed.packages` | go list patterns whose main-module dependencies, tests included, the job covers. | patterns, comma-separated or repeated, such as ./internal/.../postgres; a change to a source, test or embedded file, a Go file of their directories, their testdata, go.mod or go.sum counts. | none. | for a job that tests packages and that no capability profile file declares. |
| `--parallel-job-partitions` | `changed.parallel-job-partitions` | Parallel job partitions the job runs. | parallel job partition names; a change counts when the test selection from the last pass selects one of them, or everything. | none. | for a job that runs acceptance features and that no capability profile file declares. |
| `--paths` | `changed.paths` | Paths the job covers beyond its packages. | slash-separated patterns relative to the repository: one ending in / matches every path below it, any other is matched as path.Match matches. | none. | for a file no package lists, such as an image reference. |
| `--scheduled-run` | `changed.scheduled-run` | Scheduled run whose packages, paths and parallel job partitions the capability profile files declare; a change to a declaring file counts too. | postgres-next, stress, vendors-upstream. | none. | for a run declared by postgresNext, stress or vendorsUpstream; beside it --packages, --paths, --parallel-job-partitions, --hosting-environment, --capability-profile and --status-context are refused. |
| `--status-context` | `changed.status-context` | Commit status context whose newest success on main is the last pass. | a context, such as cloud/aws/object-storage-drivers; the last pass is the newest of main's newest 300 commits whose combined status has it in state success. No such commit counts as a change. | none. | for a capability profile of a cloud hosting environment, which one job runs beside others, so no workflow job names its pass; it is refused beside --workflow, --job and --inputs. |
| `--workflow` | `changed.workflow` | Workflow file whose runs hold the job's passes. | a file name under .github/workflows, such as nightly.yml. | none; required. | always. |

```sh
infraweave-lab changed --workflow nightly.yml --job stress=true \
  --scheduled-run stress --output "$GITHUB_OUTPUT"
```

### `infraweave-lab baseline`

`main`'s coverage baseline lets a pull request enforce the coverage gate
over the whole tree while running only what its change selects. It holds
one entry per unit system, `unit/<system>`, one for the Go acceptance
packages, `go-acceptance-packages`, one per capability profile,
`capability-profile/<hosting-environment>/<name>`, and one per
parallel job partition,
`capability-profile/local-machine/product-feature-acceptance/<parallel-job-partition>`.
Unit and `go-acceptance-packages` entries are the text profiles `go test
-coverprofile` writes, which Go's test cache replays, so every run
produces them. The other entries are the counters of the `GOCOVERDIR`s a
parallel job partition's and a capability profile's run write: every
`GOCOVERDIR` below its cover directory, the test binary's and every
subprocess's. A meta file describes a whole instrumented binary, about
1.3 MB for `infraweave`, and every entry whose run ran the binary would
hold a copy, so a baseline keeps one copy of each in `meta/`, and each covdata
entry only its counters, compacted to one file per binary with `go tool
covdata merge`.

A capability profile's or parallel job partition's entry holds what its
run covered, which a run of some of its features covers only in part. A run that produces such an
entry keeps `main`'s earlier ones beside it as parts, `<entry>@<commit>`,
until the others cover every block a part alone covers; a block of a file
changed since the part's commit no longer counts.

An entry recorded at an older commit holds the blocks of every file
changed since at the file's old line ranges. A parallel job partition
the test selection skipped covers nothing in a changed package, so those blocks are uncovered
statements the tree no longer has; counted, they would lower their
package's coverage. The gate leaves out each entry's blocks of the files
changed between its commit and the checked-out tree.

A baseline directory holds `baseline.json`, schema 3, which names the
commit whose run wrote it and each entry's kind (`profile` or `covdata`)
and commit, `entries/<entry>/` and `meta/`. The coverage job uploads it as
the `coverage-baseline-<commit>` artifact; `main` republishes the landed
run's under its own commit beside the read map, and the test selection reads a
read map only from a commit that has both.

```sh
infraweave-lab baseline --help
```

#### `infraweave-lab baseline merge`

`baseline merge -o <directory> --commit <commit> [--base <directory>]
[--cover <directory>] <run directory>` reads the `cover-*` artifacts a run
uploaded, downloaded each into a directory of its name below the run
directory. A name is matched exactly against the working tree's capability
profiles and parallel job partitions, with each `/` of an ID written `-`:

| Artifact | Entry |
|---|---|
| `cover-unit-<system>/coverage.out` | `unit/<system>` |
| `cover-local-machine-go-acceptance-packages/coverage.out` | `go-acceptance-packages` |
| every `GOCOVERDIR` below `cover-local-machine-product-feature-acceptance-<parallel-job-partition>` | `capability-profile/local-machine/product-feature-acceptance/<parallel-job-partition>` |
| every `GOCOVERDIR` below `cover-<hosting-environment>-<capability-profile>` | `capability-profile/<hosting-environment>/<capability-profile>` |

Each entry the run produced replaces `--base`'s, a capability profile's or
parallel job partition's keeping the base's as parts while they cover what
the run's does not, and the base's other entries stay while the working
tree still has their feature file, capability profile or
parallel job partition, so a deleted one drops out. A baseline of another schema fails
the merge. Without `--base` the baseline holds what the run produced
alone, which is what the coverage jobs of `main`'s own runs upload
([main-only coverage](README.md#main-only-coverage)). Any other artifact, a
parallel job partition run without per-feature coverage and a profile artifact
without `coverage.out` fail the merge. `--cover` writes the result as one
text profile, `<cover>/baseline/coverage.out`, which `make cover` merges:
each block once, with the highest count any entry recorded, without each
entry's blocks of the files `git diff` lists between its commit and
`HEAD`. The history back to the oldest entry's commit must be there, or
the merge fails. It prints the counts it ran, kept, dropped and
superseded, and each dropped entry, as Markdown for the job summary.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--base` | `baseline.base` | Directory of main's baseline that the run's test selection named, whose entries fill in what the run did not produce. | a directory holding baseline.json, as baseline fetch writes it. | none; the baseline holds what the run produced alone. | in the coverage job; a run on main of a capability profile no pull request runs uploads its coverage alone. |
| `--commit` | `baseline.commit` | Commit the run tested, which the baseline names. | a full 40-character commit hash. | none; the command refuses to run without it. | always; CI passes $GITHUB_SHA. |
| `--cover` | `baseline.cover` | Directory to write the merged coverage to for make cover, as the one text profile baseline/coverage.out, which holds the blocks of the checked-out tree: each entry's blocks of a file changed since its commit are left out. | a path that does not exist or is an empty directory. | none; no profile is written. | in the coverage job, with cover, before make cover; it needs the history back to the oldest entry's commit. |
| `--output`, `-o` | `baseline.output` | Directory to write the baseline to. | a path that does not exist or is an empty directory. | none; the command refuses to run without it. | always, naming the directory the coverage-baseline artifact uploads. |

```sh
infraweave-lab baseline merge -o baseline --commit "$GITHUB_SHA" --base base --cover cover run/
```

#### `infraweave-lab baseline check`

`baseline check --commit <commit> <directory>` reads the baseline in the
directory back as a pull request's coverage gate reads it: `baseline.json`
loads and names `--commit`, each `profile` entry holds its `coverage.out`,
and each `covdata` entry's counter files have their meta files in `meta/`.
A merge that fails partway leaves `entries/` and `meta/` without
`baseline.json`; the coverage jobs of `vcs-provider-integration.yml`,
`chat-service-integration.yml` and `cloud-hosting-environments.yml` run `baseline check` before they upload an
artifact every reader of `main`'s baseline downloads, so such a directory
fails the job instead of being published.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--commit` | `baseline.commit` | Commit the baseline must name. | a full 40-character commit hash. | none; the command refuses to run without it. | always; CI passes $GITHUB_SHA. |

```sh
infraweave-lab baseline check --commit "$GITHUB_SHA" baseline/
```

#### `infraweave-lab baseline fetch`

`baseline fetch -o <directory> [--main-only] <commit>` downloads, with `gh`, the
coverage baseline of the commit's record and checks that its
`baseline.json` names that commit. The record is the newest unexpired
`coverage-baseline-<commit>` artifact a run on `main` uploaded or, before
the Publish workflow finishes, the landed pull request's run's
`coverage-baseline-<merge commit>` of the same tree, which it rekeys to
the commit as `baseline publish` does. The coverage job passes the test selection's
`maps` commit, whose record the test selection read. An archive name outside the
directory, a name the archive repeats and an archive over 2 GiB are
refused. A commit without a record fails with `no record of <commit>:
no pull-request run tested its tree`. It gets an ancestor's baseline
only where the landed record takes one, when the landed run recorded no
coverage and the commit holds its first parent's; any other ancestor's
`baseline merge --commit` would publish as the commit's.

It then joins the coverage of the capability profiles no pull request runs,
from the `coverage-baseline-<tested commit>` artifacts, with any suffix, of
their workflows' newest 10 runs on `main` that tested a commit `HEAD` descends
from; [main-only coverage](README.md#main-only-coverage) has the rules. That
needs the whole history: a shallow clone fails. An upload of another schema is
named and skipped, and one that does not download or load fails the command.
It prints each such entry with the commit it was recorded at as Markdown.
`--main-only` takes the main-only entries alone, of the newest record among
the commit and its 50 first parents, and joins the same uploads; a missing
record, or one of another schema, leaves those uploads alone.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--main-only` | `baseline.main-only` | Take only the entries of the capability profiles no pull request runs, from the newest record of the commit or of its first parents, and none without a record. | true or false. | false: the whole baseline of the commit's own record, or a failure without one. | in the coverage job of a run that read no maps and so selected everything: it produces every other entry itself. |
| `--output`, `-o` | `baseline.output` | Directory to write the baseline to. | a path that does not exist or is an empty directory. | none; the command refuses to run without it. | always, naming the directory the coverage-baseline artifact uploads. |

```sh
infraweave-lab baseline fetch -o base "$(jq -r .maps test-selection.json)"
# What main holds of the cloud's coverage now
infraweave-lab baseline fetch -o base "$(git rev-parse origin/main)"
```

#### `infraweave-lab baseline publish`

`baseline publish -o <directory> --commit <commit> <directory>` copies the
baseline a landed pull request's run left as the baseline of `--commit`,
the commit on `main` the pull request became with the same tree: the
baseline and every entry the run produced name it, and the entries kept
from older runs keep their commits, as does a main-only entry, whose run
tested the commit it names. It joins the coverage of `main`'s own runs as
`baseline fetch` does and prints the same list. The Publish workflow runs it
on a push to `main` whose own run uploaded no baseline.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--commit` | `baseline.commit` | Main commit the landed pull request became. | a full 40-character commit hash. | none; the command refuses to run without it. | always; CI passes $GITHUB_SHA. |
| `--output`, `-o` | `baseline.output` | Directory to write the baseline to. | a path that does not exist or is an empty directory. | none; the command refuses to run without it. | always, naming the directory the coverage-baseline artifact uploads. |

```sh
infraweave-lab baseline publish -o published --commit "$GITHUB_SHA" landed/
```

### `infraweave-lab gocache`

A pull request's Actions cache is scoped to its branch, so `main` cannot
restore it, and `main` runs no test to build a cache of its own. So the
jobs that build and test on the cache restored from `main` (`unit` on each
system, `go-acceptance-packages`, `fips-unit` and the FIPS shards) carry
what they used to `main`: the `go-cache-age` action ages every entry after
the restore, the `go-cache-pack` action packs the entries the job used or
wrote into the `go-cache-<kind>-<system>-<arch>-<job>` artifact at its
end, and the Publish workflow unpacks the landed run's artifacts on each
system and saves the result as
`go-cache-v1-<kind>-<system>-<arch>-<commit>`, which the next pull
requests restore. Go sets an entry's time to the time of use only when the
time is more than an hour old, and trims an entry unused for five days; an
entry restored minutes after `main` saved it would keep its time through
its use and be left out of the pack, so `age` sets every entry two hours
back. A pull request's jobs restore the cache of the commit their
checkout merges into, which the Publish workflow saves minutes after that
commit lands; `wait` waits for it in the `test-selection` job.

```sh
infraweave-lab gocache --help
```

#### `infraweave-lab gocache age`

`gocache age --directory <cache>` sets the time of every entry of the
cache, every file in its two-hex-digit directories, to two hours ago, and
prints that time in RFC 3339. The `go-cache-age` action writes it to
`$GITHUB_ENV` as `INFRAWEAVE_LAB_GOCACHE_SINCE`.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--directory` | `gocache.directory` | Go's build and test cache. | a directory, as go env GOCACHE prints it. | none; the command refuses to run without it. | always. |

```sh
infraweave-lab gocache age --directory "$(go env GOCACHE)"
```

#### `infraweave-lab gocache pack`

`gocache pack --directory <cache> --since <time> -o <archive>` writes the
entries whose time is after `--since`, those the job used or wrote since
`age`, with the output each such index entry names, to a zstd-compressed
tar, and prints `Go cache: packed <n> of <m> entries, used or written
since <time>, into <size> MB.` for the job summary. Go does not rewrite an
output it puts again with the same content, so its time stays where `age`
set it: a test that reruns and reads the same variables, or writes the
same coverage profile, as an earlier run writes a new index entry naming
such an output. Packed alone, that entry would send the next job to an
output `main`'s cache lacks, and the test would rerun.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--directory` | `gocache.directory` | Go's build and test cache. | a directory, as go env GOCACHE prints it. | none; the command refuses to run without it. | always. |
| `--output`, `-o` | `gocache.output` | Archive to write. | a file path; an existing file is replaced. | none; the command refuses to run without it. | always. |
| `--since` | `gocache.since` | Time gocache age printed; entries whose time is after it are packed. | an RFC 3339 time. | none; the command refuses to run without it. | always; the go-cache action sets INFRAWEAVE_LAB_GOCACHE_SINCE. |

```sh
infraweave-lab gocache pack --directory "$(go env GOCACHE)" -o "$RUNNER_TEMP/go-cache.tar.zst"
```

#### `infraweave-lab gocache unpack`

`gocache unpack --directory <cache> <archive>...` writes each archive's
entries into the cache with the current time and prints how many it
wrote. It refuses an entry that is not a regular file directly in a
two-hex-digit directory. An entry two archives hold is the same file, as
Go names an entry by its content's hash.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--directory` | `gocache.directory` | Go's build and test cache. | a directory, as go env GOCACHE prints it. | none; the command refuses to run without it. | always. |

```sh
infraweave-lab gocache unpack --directory "$(go env GOCACHE)" packs/*/go-cache.tar.zst
```

#### `infraweave-lab gocache wait`

`gocache wait --commit <merge base> --systems <JSON list>` waits for the
Publish workflow's run on the push of `--commit` to `main`
(`selection-maps.yml`) to end its `Publish Go's go cache (<os>)` job of
each of `--systems`, so the jobs that restore afterwards restore that
commit's own cache. It reads the run and its jobs every minute through
the Actions API and stops 25 minutes after the run started
(`gocache.PublishBound`): the go cache jobs of six publish runs ended 11
to 20 minutes after their start. It does not wait when no publish run of
the commit exists or is queued, when the run's cache jobs were skipped
because the landed run packed no cache, when the run ended without them,
or when the bound has passed. The FIPS cache's job is not waited for. It
prints one Markdown line saying which and how long it waited, and a line
to standard error each time what the run shows changes. A read of GitHub
that fails prints a warning and exits 0: the jobs then restore the newest
older cache, as with no publish run. It reads `GH_TOKEN`, a token with
`actions: read`, `GH_REPO` and `GITHUB_API_URL`.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--commit` | `gocache.commit` | Main commit whose publish run to wait for. | a full 40-character commit hash. | none; the command refuses to run without it. | always; the gate's test selection job passes the commit its checkout merges into. |
| `--systems` | `gocache.systems` | Runner systems whose go cache to wait for. | a JSON list of runner labels, as the test selection's unit-systems output prints it. | none; the command refuses to run without it. | always; the systems the unit jobs run on. |

```sh
infraweave-lab gocache wait --commit "$MERGE_BASE" --systems '["ubuntu-latest","windows-latest"]'
```

### `infraweave-lab identifiers`

Keeps the account, tenant, subscription and project identifiers of a
job's clouds out of what a public repository serves to anyone: the job's
log and its artifacts. The run's own redaction covers what `infraweave-lab`
prints and publishes; `mask` covers what other tools and the runner print, such
as the host names of harden-runner's network report, and `check` searches
the artifacts whoever wrote them. The `ci` rule `cloud-identifiers` holds
every job that reads a secret naming a cloud account to running `mask` on
each such secret before any other step reads one, and to uploading nothing
`check` has not searched and passed.

```sh
infraweave-lab identifiers --help
```

#### `infraweave-lab identifiers mask`

Reads `CLOUD_IDENTIFIERS`, the job's cloud configuration one value after
another: role and key ARNs, resource paths, service accounts, tenant and
subscription IDs and the inputs files' JSON. It prints one `::add-mask::`
workflow command for each account, tenant, subscription and project they
name, which the runner consumes instead of printing, and writes them to
`--file` for `check`. A mask is an exact text, so the four beginnings a
tool cuts a GUID to are masked too. A project ID that is part of
`GITHUB_REPOSITORY` is masked only as `projects/<id>` and
`<id>.iam.gserviceaccount.com`: as a word it is the repository's public
name, and masking it would blank that name throughout the log. It fails
when `CLOUD_IDENTIFIERS` names no account.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--file` | `identifiers.file` | File to keep the identifiers in, readable by its owner alone. | a path; mask creates its directory. | none; it is required. | always; give check the same file. |

```sh
CLOUD_IDENTIFIERS="$SECRETS" infraweave-lab identifiers mask --file "$RUNNER_TEMP/identifiers/cloud.json"
```

#### `infraweave-lab identifiers check`

`identifiers check --file <file> <path>...` searches every file the paths
name, and the files' names, for each identifier of `--file`, whole or
truncated: a beginning before `...` or `…`, and at least a GUID's first
group or ten digits of a number anywhere. A path is a file, a directory or
a pattern with `*`, as an upload's is, and one that matches nothing is
skipped, as the upload skips it. It fails naming each file, line and kind
of identifier, never the value. A job runs it before its first upload,
which depends on it passing, so a missed redaction costs the evidence and
not the identifier.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--file` | `identifiers.file` | File that holds the identifiers to search for. | the path mask wrote. | none; it is required. | always. |

```sh
infraweave-lab identifiers check --file "$RUNNER_TEMP/identifiers/cloud.json" "$RUNNER_TEMP/run/evidence"
```

### `infraweave-lab issue`

Files a failed scheduled run: it comments on the open issue whose title
is `--title` exactly, or opens one with that title. The text names the
run's capability profile and provider, its commit, the Actions run and
each phase that failed with the first line of its error or why it was
skipped, or the run's own skip reason, from the run's `--result`; a result it cannot read still files the issue, naming why. It
runs `gh`, which reads `GH_TOKEN` and `GH_REPO`. `vcs-provider-integration.yml` runs it for a provider whose run failed,
with the title `local-machine · vcs-provider-integration failed on
<provider>`, and `chat-service-integration.yml` for a chat service, whose title
ends `chat-service-integration failed on <service>`. With `--directory` in place of `--title` and `--result` it files
a whole cloud run: one issue for each capability profile whose
`profiles/<capability-profile>/result.json` did not pass, titled
`<--title-prefix><capability-profile> failed`, each also quoting the first line of
the run directory's own `result.json` error when it holds one, or, when the run failed
before any capability profile wrote a result, one titled
`<--title-prefix>managed-cloud-platform failed` from the run's own
`result.json`.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--directory` | `issue.directory` | A whole cloud run's directory, whose capability profiles that did not pass each get an issue titled <--title-prefix><capability-profile> failed. | a path holding result.json and profiles/<capability-profile>/result.json; a run that failed before any capability profile wrote a result files one issue, <--title-prefix>managed-cloud-platform failed, from its own result.json. | none: --title and --result name the one issue. | after a failed managed-cloud-platform run, in place of --title and --result. |
| `--result` | `issue.result` | The failed run's result.json. | a path; one that cannot be read still files the issue. | none; required without --directory. | for one run's result. |
| `--title` | `issue.title` | The issue's exact title. | a title, such as "local-machine · vcs-provider-integration failed on github"; one open issue of it is commented on, and with none one is opened. | none; required without --directory. | for one run's result. |
| `--title-prefix` | `issue.title-prefix` | The start of each title --directory files. | text, such as "aws · ". | none; required with --directory. | with --directory. |

```sh
infraweave-lab issue --title "local-machine · vcs-provider-integration failed on github" --result "$RUNNER_TEMP/vcs/result.json"
```

### `infraweave-lab status`

Posts one commit status for each result: the context
`cloud/<hosting-environment>/<capability-profile>` on `--commit`, linking to
the Actions run (`GITHUB_SERVER_URL`, `GITHUB_REPOSITORY`, `GITHUB_RUN_ID`).
`--result` with `--context` posts one, which `chat-service-integration.yml`
does for each passed chat service, as
`local-machine/chat-service-integration/<service>`; `--directory` with
`--hosting-environment` posts one for each
`<directory>/profiles/<capability-profile>/result.json`. The call is
`gh api --method POST repos/<repository>/statuses/<commit>` with `state`,
`context`, `description` and `target_url`; `gh` reads `GH_TOKEN`, and the job
needs `permissions: statuses: write`.

A status is a claim about a commit, so `state` is `success` only when the
result's `passed` is true and the cleanup of the deployment it ran on is
recorded clean: the result's own `cleanup` and `cleanupError`, or, for a
profile of a whole cloud run, those of the run directory's `result.json`,
since one teardown ends the deployment every profile shared. A capability
profile of the bootstrapped cloud resources, such as `object-storage-drivers`
or `key-encryption-keys`, provisions nothing and records no cleanup, so its
result alone decides its status. Otherwise it is `failure`; the description, at most 140 characters, is `passed` or the first
line of the error, the cleanup error or the skip reason. A result whose
`narrowed` lists anything, from `--tags`, `--features`, a
parallel job partition or a dimension such as `--worker-pool-cloud`,
proves less than a status says: nothing is posted and the command exits non-zero naming the
entries. So does a directory without its own `result.json`, without a
profile, or with an unreadable one, and a missing `--commit` or run
variable. A `gh` call that fails does not stop the others; the command
reports each and exits non-zero.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--commit` | `status.commit` | The commit the statuses describe. | a commit SHA. | none; required. | always. |
| `--context` | `status.context` | The status's context. | cloud/&lt;hosting-environment&gt;/&lt;capability-profile&gt;, or, for a chat service, local-machine/chat-service-integration/&lt;service&gt;. | none. | with --result. |
| `--directory` | `status.directory` | A whole cloud run's directory, whose profiles/&lt;capability-profile&gt;/result.json each get a status. | a path; its own result.json must exist, for it holds the deployment's cleanup. | none. | with --hosting-environment. |
| `--hosting-environment` | `status.hosting-environment` | Hosting environment the directory's run ran on. | local-machine, aws, azure or gcp; only a cloud's whole run writes the directory this reads. | none. | with --directory. |
| `--result` | `status.result` | A result.json to post one status for. | a path. | none. | with --context. |

```sh
infraweave-lab status --directory "$RUNNER_TEMP/aws" --hosting-environment aws --commit "$GITHUB_SHA"
```

### `infraweave-lab release-check`

Decides whether release-please's pull request may be merged. It passes when
the pull request changes only release-please's files (`CHANGELOG.md` and
`.release-please-manifest.json`) and `--base` carries the commit status
`cloud/<hosting-environment>/<capability-profile>` in state `success` for
every capability profile file of the cloud hosting environments, and it
prints each status with the run that posted it. Otherwise it exits non-zero,
naming each file or status and the command that runs the capability
profiles. On any other pull request it prints `not a release pull request`
and exits 0. It runs `git diff` and
`gh api repos/<repository>/commits/<base>/status`: `gh` reads `GH_TOKEN`,
`GITHUB_REPOSITORY` names the repository, and the job needs
`permissions: statuses: read`. The steps around it are in
[Before a release](README.md#before-a-release).

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--base` | `release-check.base` | The pull request's base commit, whose statuses are read. | a commit SHA. | none; required. | always. |
| `--head` | `release-check.head` | The pull request's head commit, whose changes since the base are read. | a commit SHA. | none; required. | always. |
| `--head-ref` | `release-check.head-ref` | The pull request's head branch, which tells whether it is release-please's. | a branch name; release-please's start with release-please--. | none; required. | always. |
| `--summary` | `release-check.summary` | File the verdict is appended to when the check passes. | a path. | none; the verdict only prints. | in Actions, as "$GITHUB_STEP_SUMMARY". |

```sh
infraweave-lab release-check --base "$BASE" --head "$HEAD" --head-ref "$HEAD_REF" --summary "$GITHUB_STEP_SUMMARY"
```

### `infraweave-lab publications`

Chooses the worker artifacts and the server image a cloud run installs,
its release pins, from the runs of `worker-artifacts.yml` and
`server-image.yml`. In `cloud-hosting-environments.yml`, the `changed`
job runs [`publications choose --plan`](#infraweave-lab-publications-choose)
to decide whether the run publishes its own commit first. The
`publish-server-image` and `publish-worker-artifacts` jobs then call the
two workflows with no version, which publishes a preview of the run's
branch with its `-cover` twin. The preview's version names the commit and
the run, so two runs of one commit never publish over each other. The jobs
also run on `main` when the run collects coverage. The platform job runs `publications choose` before it
provisions anything, and it fails there when no publication can be
installed.

#### `infraweave-lab publications choose`

`publications choose --commit <commit under test> --output <file>` takes,
for each publishing workflow, the first of:

1. the artifact that `--run`, the cloud run's own workflow run, uploaded
   of `--commit`: the run's own publication jobs made it;
2. the successful run of `--commit` on `--branch`, then on `main`;
3. the workflow's newest successful run on `--branch`, then on `main`,
   when none of its image's inputs changed from that run's head commit to
   `--commit`.

The inputs follow the rule the test selection uses to select the gate's
`worker-artifacts` and `server-image` jobs
(`testselection.Selector.Rebuilt`): the image's Dockerfile,
`cmd/infraweave` and every package it links, the bake file and
`infraweave-image`, and for the worker artifacts the worker chart and the
runner image lock. A worker chart from an older commit can refuse the
values that a newer worker pool deployment sets, so its values schema
counts as an input.

A publication none of these gives is refused. The refusal names the run,
its commit, the first ten changed paths, `--commit` and the dispatch that
publishes it on the run's branch, such as
`gh workflow run worker-artifacts.yml --ref cloud-run/<name>`. Each
publication is checked even when another one is refused. Without
`--plan`, a refusal fails the command. On success it appends
`worker-artifacts=<run>` and `server-image=<run>` to `--output` and
prints a line for each publication: its run, its commit and why it is
used. A run equal to `--run` is the cloud run's own, whose artifacts the
platform job has already downloaded.

With `--plan`, a refusal does not fail the command. It prints each
refusal, then appends `publish=true` when one publication is refused, or
`publish=false` when every one is chosen. The cloud run therefore
publishes its own commit exactly when it has to.

In either mode, a read of GitHub that fails, a diff that fails and a
checkout that lacks the run's commit (`fetch-depth: 0` prevents this)
fail the command. It reads the runs and artifacts with `GH_TOKEN` (a
token with `actions: read`), `GH_REPO` and `GITHUB_API_URL`.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--commit` | `publications.commit` | Commit under test, whose publications to choose. | a full 40-hex commit hash. | none; the command refuses to run without it. | always; in CI, the commit the cloud run checked out. |
| `--output` | `publications.output` | File to append the outputs to: each artifact's run, or with --plan publish. | a file path; choose creates it when missing. | none; the command refuses to run without it. | always; in CI, `$GITHUB_OUTPUT`, which the later steps and jobs read. |
| `--branch` | `publications.branch` | Branch the cloud run runs on, whose publications come before main's. | main or a cloud-run/* branch, as GITHUB_REF_NAME names it. | main. | always in CI; the dispatch a refusal names publishes on it. |
| `--run` | `publications.run` | Workflow run of the cloud run, whose own publication of --commit comes first. | a workflow run ID, GITHUB_RUN_ID. | 0, which reads no run's artifacts. | after the run's publication jobs, so their artifacts are chosen. |
| `--plan` | `publications.plan` | Write publish=true or publish=false instead of the runs, failing on no refusal. | true or false. | false. | before the cloud run's publication jobs, which run on publish=true. |

```sh
# Before the publication jobs: does this run publish its commit?
infraweave-lab publications choose --plan --commit "$GITHUB_SHA" --branch "$GITHUB_REF_NAME" --output "$GITHUB_OUTPUT"

# Before provisioning: the runs to download
infraweave-lab publications choose --commit "$GITHUB_SHA" --branch "$GITHUB_REF_NAME" \
  --run "$GITHUB_RUN_ID" --output "$GITHUB_OUTPUT"
```

### `infraweave-lab chat`

Checks the Slack or Microsoft Teams integration against the real service.
A maintainer starts it by hand on their own machine: it needs somebody who
signs in to the service and sees what a channel shows, so it fails without
a terminal and no workflow runs it. The fakes `test/slackapi` and
`test/teamsapi` prove the same steps on every pull request that touches
them; this command proves that the services behave as the fakes do.

It needs Docker, Go and internet access on the machine, and at the service
what [Slack](../implementation/slack.md#connect-a-workspace) or
[Teams](../implementation/teams.md#connect-a-team) needs. The public
address and infraweave are the command's own.

It builds infraweave from the checkout and runs it with PostgreSQL, object
storage and a Git server in containers, and a worker. The stack it creates
holds one `terraform_data` resource that changes with every run, so every
run waits for confirmation and none touches a cloud. The services come from
`test/deps` rather than from `local-docker-services`, because nothing of
the run needs a Terraform root, a journal or a deployment manifest, and
because testcontainers removes them even when the command is killed.

A quick tunnel gives infraweave its public address, which is another one
each time; [`--public-url`](#infraweave-lab-chat) takes one of your own in
its place. Only the addresses the service calls are public: the API and
the console are not.

The command then gives one instruction at a time and checks the result
through infraweave's API and the requests that came in. It asks only about
what a person alone can see, such as a message that only you see or its
colour. When it waited five minutes for something, it asks whether to go on
waiting. A step without which no later one can pass ends the check when it
fails.

| Step | Slack | Teams |
|---|---|---|
| Set up the app, enter its credentials, connect | yes | yes, with the upload of the app package |
| A channel without access is refused, with read access it follows the stack | yes | yes |
| One message follows a run, changes in place, shows and hides the planned changes | yes | yes |
| Confirm is refused with read access, and applies the run with write access | yes | yes |
| The channel stops following the stack | yes | yes |
| An answer inside a thread is private, or a reply where Teams refuses that | – | yes |
| A reply in a thread changes in place | – | yes |
| A button that is answered after 15 seconds counts once | – | yes |
| Removing the app disconnects infraweave | yes | yes |

Microsoft documents nothing that makes Teams refuse a private answer to a
member of the channel, so that step is `not seen` when Teams takes them all.

The credentials are no setting. They come from the terminal, which does not
show the secrets, or from these variables, and go to infraweave's API alone:
`LAB_SLACK_CLIENT_ID`, `LAB_SLACK_CLIENT_SECRET`,
`LAB_SLACK_SIGNING_SECRET`, `LAB_TEAMS_TENANT_ID`, `LAB_TEAMS_APP_ID` and
`LAB_TEAMS_CLIENT_SECRET`.

The result file is a Markdown table with each step as `passed`, `failed`,
`not seen` or `not run`. Apart from the commit and the date, every word in
it is written in the command, so it names no workspace, tenant, team,
channel or person and can be pasted into a public issue. The command exits
1 when a step failed or did not run.

Everything the command started is removed when it ends, also after a failure
or Ctrl-C: its containers, its processes, the tunnel and its files, but not
the result. What you made at the service stays. Only a command that is killed outright, as with
`kill -9`, leaves its `infraweave all` and `infraweave launcher` processes and
`infraweave-chat-*` in the temporary directory; stop and remove those by hand. Afterwards, delete the app
at `api.slack.com/apps`, or the custom app in Teams, the Azure Bot and its
app registration.

| Flag | Setting | Does | Values | Default | When |
|---|---|---|---|---|---|
| `--service` | `chat.service` | Service to check. | `slack` or `teams`. | none; the command refuses to run without it. | always. |
| `--public-url` | `chat.public-url` | Public address of your own that leads to `--listen`, in place of a quick tunnel. | an https origin without a path. | none: a quick tunnel. | to keep one address between checks, or where quick tunnels are blocked. |
| `--listen` | `chat.listen` | Address of this machine that `--public-url` leads to. | `127.0.0.1` with a port. | none: a free port, for the quick tunnel. | with `--public-url`, and only then. |
| `--result-directory` | `chat.result-directory` | Directory the result file is written to, as `<service>-<UTC time>.md`. | a directory, made when it does not exist. | `test/acceptance/out/chat` in the checkout, which Git ignores. | to keep the result elsewhere. |

```sh
go run ./tools/infraweave-lab chat --service slack
go run ./tools/infraweave-lab chat --service teams
```

### Commands that do not exist

| Command | Why |
|---|---|
| `infraweave-lab onboard`, `infraweave-lab offboard` | an infrastructure that deploys infraweave calls onboarding and offboarding through its hooks |
| `infraweave-lab pki` | `tls issue` writes the TLS fixture |

## Settings

A setting is a flag, an `INFRAWEAVE_LAB_*` environment variable or a key
of the `--config` YAML file, and the first of those that is set wins:
**flag > environment > file > default**. The variable is
`INFRAWEAVE_LAB_` and the key in upper case with `.` and `-` as `_`.

The file is decoded strictly, with viper's `UnmarshalExact`: a key that
names no setting fails every command, including one that ignores that
setting. A command binds only its own flags, so a file may hold every
command's settings. The file holds `fips` at the top and one section each
for `test-selection`, `matrix`, `run`, `tunnel`, `app`, `tls`, `password`, `maps`,
`misses`, `bootstrap`, `unit`, `fips-gate`, `changed`, `baseline`,
`gocache`, `issue`, `status`, `release-check`, `reap` and `chat`, in the order `Config` in
`internal/devtools/lab` declares them; a section's keys are its
commands' flag names. Flags that are no setting are never bound:
`--config`, `--help`, `--version`, `test selection --explain`, `progress --once` and
`bootstrap --check`. The App's credentials, the GitHub token and passwords
are never settings. Each command's flag table gives a setting's values
and default.

| Key | Flag | Environment | Commands |
|---|---|---|---|
| `fips` | `--fips` | `INFRAWEAVE_LAB_FIPS` | `matrix parallel-job-partitions`, `run`, `unit` |
| `select-tests.base` | `--base` | `INFRAWEAVE_LAB_SELECT_TESTS_BASE` | `select-tests` |
| `select-tests.head` | `--head` | `INFRAWEAVE_LAB_SELECT_TESTS_HEAD` | `select-tests` |
| `select-tests.head-ref` | `--head-ref` | `INFRAWEAVE_LAB_SELECT_TESTS_HEAD_REF` | `select-tests` |
| `select-tests.maps` | `--maps` | `INFRAWEAVE_LAB_SELECT_TESTS_MAPS` | `select-tests` |
| `select-tests.format` | `--format` | `INFRAWEAVE_LAB_SELECT_TESTS_FORMAT` | `select-tests` |
| `select-tests.read` | `--read` | `INFRAWEAVE_LAB_SELECT_TESTS_READ` | `select-tests` |
| `matrix.test-selection` | `--test-selection` | `INFRAWEAVE_LAB_MATRIX_TEST_SELECTION` | `matrix parallel-job-partitions`, `matrix capability-profiles` |
| `matrix.cadence` | `--cadence` | `INFRAWEAVE_LAB_MATRIX_CADENCE` | `matrix capability-profiles` |
| `matrix.names` | `--names` | `INFRAWEAVE_LAB_MATRIX_NAMES` | `matrix parallel-job-partitions`, `matrix capability-profiles`, `matrix postgres-next` |
| `run.hosting-environment` | `--hosting-environment` | `INFRAWEAVE_LAB_RUN_HOSTING_ENVIRONMENT` | `capability-profile list`, `capability-profile show`, `matrix capability-profiles`, `matrix version-control-providers`, `matrix chat-services`, `preflight`, `run`, `up` |
| `run.capability-profile` | `--capability-profile` | `INFRAWEAVE_LAB_RUN_CAPABILITY_PROFILE` | `capability-profile show`, `matrix version-control-providers`, `matrix chat-services`, `run`, `up` |
| `run.parallel-job-partition` | `--parallel-job-partition` | `INFRAWEAVE_LAB_RUN_PARALLEL_JOB_PARTITION` | `run` |
| `run.provisioned-test-infrastructure` | `--provisioned-test-infrastructure` | `INFRAWEAVE_LAB_RUN_PROVISIONED_TEST_INFRASTRUCTURE` | `run`, `up` |
| `run.tags` | `--tags` | `INFRAWEAVE_LAB_RUN_TAGS` | `run` |
| `run.features` | `--features` | `INFRAWEAVE_LAB_RUN_FEATURES` | `run` |
| `run.stress` | `--stress` | `INFRAWEAVE_LAB_RUN_STRESS` | `run` |
| `run.directory` | `--directory` | `INFRAWEAVE_LAB_RUN_DIRECTORY` | `controls kubernetes`, `down`, `preflight`, `run`, `up`, `verify` |
| `run.test-selection` | `--test-selection` | `INFRAWEAVE_LAB_RUN_TEST_SELECTION` | `run` |
| `run.all` | `--all` | `INFRAWEAVE_LAB_RUN_ALL` | `run` |
| `run.dry-run` | `--dry-run` | `INFRAWEAVE_LAB_RUN_DRY_RUN` | `run` |
| `run.output` | `--output` | `INFRAWEAVE_LAB_RUN_OUTPUT` | `run` |
| `run.root` | `--root` | `INFRAWEAVE_LAB_RUN_ROOT` | `controls kubernetes`, `down`, `run`, `up`, `verify` |
| `run.terraform` | `--terraform` | `INFRAWEAVE_LAB_RUN_TERRAFORM` | `controls kubernetes`, `down`, `run`, `up`, `verify` |
| `run.docker` | `--docker` | `INFRAWEAVE_LAB_RUN_DOCKER` | `controls kubernetes`, `down`, `run`, `up`, `verify` |
| `run.chat-service` | `--chat-service` | `INFRAWEAVE_LAB_RUN_CHAT_SERVICE` | `run` |
| `run.version-control-provider` | `--version-control-provider` | `INFRAWEAVE_LAB_RUN_VERSION_CONTROL_PROVIDER` | `run` |
| `run.summary` | `--summary` | `INFRAWEAVE_LAB_RUN_SUMMARY` | `run` |
| `run.cloud-inputs` | `--cloud-inputs` | `INFRAWEAVE_LAB_RUN_CLOUD_INPUTS` | `preflight`, `run`, `up` |
| `run.worker-artifacts` | `--worker-artifacts` | `INFRAWEAVE_LAB_RUN_WORKER_ARTIFACTS` | `preflight`, `run`, `up` |
| `run.server-image` | `--server-image` | `INFRAWEAVE_LAB_RUN_SERVER_IMAGE` | `preflight`, `run`, `up` |
| `run.coverage` | `--coverage` | `INFRAWEAVE_LAB_RUN_COVERAGE` | `preflight`, `run`, `up` |
| `run.cover-images` | `--cover-images` | `INFRAWEAVE_LAB_RUN_COVER_IMAGES` | `preflight`, `run`, `up` |
| `run.capability-profiles` | `--capability-profile` | `INFRAWEAVE_LAB_RUN_CAPABILITY_PROFILES` | `preflight`, `run` |
| `run.job-timeout-minutes` | `--job-timeout-minutes` | `INFRAWEAVE_LAB_RUN_JOB_TIMEOUT_MINUTES` | `preflight`, `run`, `up` |
| `run.run-state` | `--run-state` | `INFRAWEAVE_LAB_RUN_RUN_STATE` | `down`, `run`, `up` |
| `run.run-state-role` | `--run-state-role` | `INFRAWEAVE_LAB_RUN_RUN_STATE_ROLE` | `down`, `run`, `up` |
| `run.run-state-region` | `--run-state-region` | `INFRAWEAVE_LAB_RUN_RUN_STATE_REGION` | `down`, `run`, `up` |
| `run.worker-pool-cloud` | `--worker-pool-cloud` | `INFRAWEAVE_LAB_RUN_WORKER_POOL_CLOUD` | `run` |
| `run.credential-issuing-path` | `--credential-issuing-path` | `INFRAWEAVE_LAB_RUN_CREDENTIAL_ISSUING_PATH` | `run` |
| `run.run-deploys-into-cloud` | `--run-deploys-into-cloud` | `INFRAWEAVE_LAB_RUN_RUN_DEPLOYS_INTO_CLOUD` | `run` |
| `run.owner` | `--owner` | `INFRAWEAVE_LAB_RUN_OWNER` | `down` |
| `tunnel.destination` | `--destination` | `INFRAWEAVE_LAB_TUNNEL_DESTINATION` | `tunnel install` |
| `tunnel.binary` | `--binary` | `INFRAWEAVE_LAB_TUNNEL_BINARY` | `tunnel run` |
| `tunnel.origin` | `--origin` | `INFRAWEAVE_LAB_TUNNEL_ORIGIN` | `tunnel run` |
| `tunnel.session-directory` | `--session-directory` | `INFRAWEAVE_LAB_TUNNEL_SESSION_DIRECTORY` | `tunnel run`, `tunnel stop`, `tunnel url` |
| `tunnel.wait` | `--wait` | `INFRAWEAVE_LAB_TUNNEL_WAIT` | `tunnel url` |
| `app.secret-file` | `--secret-file` | `INFRAWEAVE_LAB_APP_SECRET_FILE` | `app secret` |
| `app.journal-directory` | `--journal-directory` | `INFRAWEAVE_LAB_APP_JOURNAL_DIRECTORY` | `app restore` |
| `app.parked` | `--parked` | `INFRAWEAVE_LAB_APP_PARKED` | `app restore` |
| `tls.directory` | `--directory` | `INFRAWEAVE_LAB_TLS_DIRECTORY` | `tls issue` |
| `password.scheme` | `--scheme` | `INFRAWEAVE_LAB_PASSWORD_SCHEME` | `password hash` |
| `maps.output` | `--output`, `-o` | `INFRAWEAVE_LAB_MAPS_OUTPUT` | `maps fetch`, `maps landed`, `maps publish`, `maps reads` |
| `maps.commit` | `--commit` | `INFRAWEAVE_LAB_MAPS_COMMIT` | `maps landed`, `maps publish`, `maps reads`, `maps wait` |
| `maps.base` | `--base` | `INFRAWEAVE_LAB_MAPS_BASE` | `maps reads` |
| `maps.directory` | `--directory` | `INFRAWEAVE_LAB_MAPS_DIRECTORY` | `maps check` |
| `maps.max-age` | `--max-age` | `INFRAWEAVE_LAB_MAPS_MAX_AGE` | `maps check` |
| `misses.results` | `--results` | `INFRAWEAVE_LAB_MISSES_RESULTS` | `misses`, `misses rerun` |
| `misses.base-results` | `--base-results` | `INFRAWEAVE_LAB_MISSES_BASE_RESULTS` | `misses` |
| `misses.merged-results` | `--merged-results` | `INFRAWEAVE_LAB_MISSES_MERGED_RESULTS` | `misses` |
| `misses.base` | `--base` | `INFRAWEAVE_LAB_MISSES_BASE` | `misses` |
| `misses.output` | `--output` | `INFRAWEAVE_LAB_MISSES_OUTPUT` | `misses` |
| `bootstrap.directory` | `--directory` | `INFRAWEAVE_LAB_BOOTSTRAP_DIRECTORY` | `bootstrap` |
| `bootstrap.repo` | `--repo` | `INFRAWEAVE_LAB_BOOTSTRAP_REPO` | `bootstrap` |
| `bootstrap.state-bucket` | `--state-bucket` | `INFRAWEAVE_LAB_BOOTSTRAP_STATE_BUCKET` | `bootstrap` |
| `bootstrap.terraform` | `--terraform` | `INFRAWEAVE_LAB_BOOTSTRAP_TERRAFORM` | `bootstrap` |
| `unit.packages` | `--packages` | `INFRAWEAVE_LAB_UNIT_PACKAGES` | `unit` |
| `unit.profile` | `--profile` | `INFRAWEAVE_LAB_UNIT_PROFILE` | `unit` |
| `unit.all` | `--all` | `INFRAWEAVE_LAB_UNIT_ALL` | `unit` |
| `unit.parallel` | `--parallel` | `INFRAWEAVE_LAB_UNIT_PARALLEL` | `unit` |
| `fips-gate.directory` | `--directory` | `INFRAWEAVE_LAB_FIPS_GATE_DIRECTORY` | `fips-gate check`, `fips-gate record` |
| `fips-gate.shard` | `--shard` | `INFRAWEAVE_LAB_FIPS_GATE_SHARD` | `fips-gate record` |
| `fips-gate.status` | `--status` | `INFRAWEAVE_LAB_FIPS_GATE_STATUS` | `fips-gate record` |
| `fips-gate.started` | `--started` | `INFRAWEAVE_LAB_FIPS_GATE_STARTED` | `fips-gate record` |
| `fips-gate.matrix` | `--matrix` | `INFRAWEAVE_LAB_FIPS_GATE_MATRIX` | `fips-gate check` |
| `fips-gate.unit` | `--unit` | `INFRAWEAVE_LAB_FIPS_GATE_UNIT` | `fips-gate check` |
| `fips-gate.everything` | `--everything` | `INFRAWEAVE_LAB_FIPS_GATE_EVERYTHING` | `fips-gate check` |
| `revision.directory` | `--directory` | `INFRAWEAVE_LAB_REVISION_DIRECTORY` | `revision record` |
| `changed.workflow` | `--workflow` | `INFRAWEAVE_LAB_CHANGED_WORKFLOW` | `changed` |
| `changed.job` | `--job` | `INFRAWEAVE_LAB_CHANGED_JOB` | `changed` |
| `changed.packages` | `--packages` | `INFRAWEAVE_LAB_CHANGED_PACKAGES` | `changed` |
| `changed.paths` | `--paths` | `INFRAWEAVE_LAB_CHANGED_PATHS` | `changed` |
| `changed.parallel-job-partitions` | `--parallel-job-partitions` | `INFRAWEAVE_LAB_CHANGED_PARALLEL_JOB_PARTITIONS` | `changed` |
| `changed.inputs` | `--inputs` | `INFRAWEAVE_LAB_CHANGED_INPUTS` | `changed` |
| `changed.scheduled-run` | `--scheduled-run` | `INFRAWEAVE_LAB_CHANGED_SCHEDULED_RUN` | `changed` |
| `changed.status-context` | `--status-context` | `INFRAWEAVE_LAB_CHANGED_STATUS_CONTEXT` | `changed` |
| `changed.output` | `--output` | `INFRAWEAVE_LAB_CHANGED_OUTPUT` | `changed` |
| `changed.hosting-environment` | `--hosting-environment` | `INFRAWEAVE_LAB_CHANGED_HOSTING_ENVIRONMENT` | `changed` |
| `changed.capability-profile` | `--capability-profile` | `INFRAWEAVE_LAB_CHANGED_CAPABILITY_PROFILE` | `changed` |
| `changed.key` | `--key` | `INFRAWEAVE_LAB_CHANGED_KEY` | `changed` |
| `baseline.output` | `--output`, `-o` | `INFRAWEAVE_LAB_BASELINE_OUTPUT` | `baseline fetch`, `baseline merge`, `baseline publish` |
| `baseline.commit` | `--commit` | `INFRAWEAVE_LAB_BASELINE_COMMIT` | `baseline check`, `baseline merge`, `baseline publish` |
| `baseline.base` | `--base` | `INFRAWEAVE_LAB_BASELINE_BASE` | `baseline merge` |
| `baseline.cover` | `--cover` | `INFRAWEAVE_LAB_BASELINE_COVER` | `baseline merge` |
| `baseline.main-only` | `--main-only` | `INFRAWEAVE_LAB_BASELINE_MAIN_ONLY` | `baseline fetch` |
| `gocache.directory` | `--directory` | `INFRAWEAVE_LAB_GOCACHE_DIRECTORY` | `gocache age`, `gocache pack`, `gocache unpack` |
| `gocache.since` | `--since` | `INFRAWEAVE_LAB_GOCACHE_SINCE` | `gocache pack` |
| `gocache.output` | `--output`, `-o` | `INFRAWEAVE_LAB_GOCACHE_OUTPUT` | `gocache pack` |
| `gocache.commit` | `--commit` | `INFRAWEAVE_LAB_GOCACHE_COMMIT` | `gocache wait` |
| `gocache.systems` | `--systems` | `INFRAWEAVE_LAB_GOCACHE_SYSTEMS` | `gocache wait` |
| `identifiers.file` | `--file` | `INFRAWEAVE_LAB_IDENTIFIERS_FILE` | `identifiers check`, `identifiers mask` |
| `issue.title` | `--title` | `INFRAWEAVE_LAB_ISSUE_TITLE` | `issue` |
| `issue.result` | `--result` | `INFRAWEAVE_LAB_ISSUE_RESULT` | `issue` |
| `issue.directory` | `--directory` | `INFRAWEAVE_LAB_ISSUE_DIRECTORY` | `issue` |
| `issue.title-prefix` | `--title-prefix` | `INFRAWEAVE_LAB_ISSUE_TITLE_PREFIX` | `issue` |
| `status.result` | `--result` | `INFRAWEAVE_LAB_STATUS_RESULT` | `status` |
| `status.context` | `--context` | `INFRAWEAVE_LAB_STATUS_CONTEXT` | `status` |
| `status.directory` | `--directory` | `INFRAWEAVE_LAB_STATUS_DIRECTORY` | `status` |
| `status.hosting-environment` | `--hosting-environment` | `INFRAWEAVE_LAB_STATUS_HOSTING_ENVIRONMENT` | `status` |
| `status.commit` | `--commit` | `INFRAWEAVE_LAB_STATUS_COMMIT` | `status` |
| `release-check.base` | `--base` | `INFRAWEAVE_LAB_RELEASE_CHECK_BASE` | `release-check` |
| `release-check.head` | `--head` | `INFRAWEAVE_LAB_RELEASE_CHECK_HEAD` | `release-check` |
| `release-check.head-ref` | `--head-ref` | `INFRAWEAVE_LAB_RELEASE_CHECK_HEAD_REF` | `release-check` |
| `release-check.summary` | `--summary` | `INFRAWEAVE_LAB_RELEASE_CHECK_SUMMARY` | `release-check` |
| `reap.cloud-identifiers` | `--cloud-identifiers` | `INFRAWEAVE_LAB_REAP_CLOUD_IDENTIFIERS` | `reap` |
| `reap.run-state` | `--run-state` | `INFRAWEAVE_LAB_REAP_RUN_STATE` | `reap` |
| `reap.run-state-role` | `--run-state-role` | `INFRAWEAVE_LAB_REAP_RUN_STATE_ROLE` | `reap` |
| `reap.run-state-region` | `--run-state-region` | `INFRAWEAVE_LAB_REAP_RUN_STATE_REGION` | `reap` |
| `reap.directory` | `--directory` | `INFRAWEAVE_LAB_REAP_DIRECTORY` | `reap` |
| `reap.terraform` | `--terraform` | `INFRAWEAVE_LAB_REAP_TERRAFORM` | `reap` |
| `reap.bound` | `--bound` | `INFRAWEAVE_LAB_REAP_BOUND` | `reap` |
| `reap.dry-run` | `--dry-run` | `INFRAWEAVE_LAB_REAP_DRY_RUN` | `reap` |
| `publications.commit` | `--commit` | `INFRAWEAVE_LAB_PUBLICATIONS_COMMIT` | `publications choose` |
| `publications.output` | `--output` | `INFRAWEAVE_LAB_PUBLICATIONS_OUTPUT` | `publications choose` |
| `publications.branch` | `--branch` | `INFRAWEAVE_LAB_PUBLICATIONS_BRANCH` | `publications choose` |
| `publications.run` | `--run` | `INFRAWEAVE_LAB_PUBLICATIONS_RUN` | `publications choose` |
| `publications.plan` | `--plan` | `INFRAWEAVE_LAB_PUBLICATIONS_PLAN` | `publications choose` |
| `chat.service` | `--service` | `INFRAWEAVE_LAB_CHAT_SERVICE` | `chat` |
| `chat.public-url` | `--public-url` | `INFRAWEAVE_LAB_CHAT_PUBLIC_URL` | `chat` |
| `chat.listen` | `--listen` | `INFRAWEAVE_LAB_CHAT_LISTEN` | `chat` |
| `chat.result-directory` | `--result-directory` | `INFRAWEAVE_LAB_CHAT_RESULT_DIRECTORY` | `chat` |

A file that keeps a local deployment's settings:

```yaml
run:
  directory: /tmp/policy-workflows
  terraform: /opt/terraform-1.14/terraform
```

```sh
infraweave-lab up --hosting-environment local-machine --capability-profile policy-workflows --config lab.yaml
infraweave-lab verify --config lab.yaml
infraweave-lab down --config lab.yaml
```

## When to use what

**On a developer machine.**

- `infraweave-lab select-tests --format text` before pushing, to see what CI will
  run and why; `--explain <entry>` when something is selected that you do
  not expect.
- `infraweave-lab unit`, which `make test` runs, for the unit tests on
  Go's test cache.
- `infraweave-lab run --hosting-environment local-machine
  --capability-profile product-feature-acceptance --parallel-job-partition
  <name>` to run one parallel job partition as its CI job does, with
  `--features` and `--tags` to narrow it to what you are working on, and
  `--fips` or `--stress` to reproduce a FIPS or stress failure.
- `infraweave-lab run --hosting-environment local-machine
  --capability-profile go-acceptance-packages`, which
  `make accept-go-packages` runs, for the `TestAcc` go test functions
  beside the code.
- `infraweave-lab up --hosting-environment local-machine
  --capability-profile <capability-profile> --directory <directory>`,
  `verify` and `down` to keep a `local-docker-services` or
  `local-k3s-cluster` deployment while you work against it, and to check
  its controls without provisioning again.
- `infraweave-lab controls kubernetes --directory <directory>` after
  changing the cluster, the services root or cleanup, to prove two owners
  never reach each other's resources.
- `infraweave-lab progress <directory>` in a second terminal while a long
  acceptance run runs.
- `infraweave-lab chat --service <slack or teams>` after changing how
  infraweave talks to that service, and before a release that does.

**CI on a pull request.** Go's cache, restored from `main`, decides the
packages: `make test` on three systems and `run --hosting-environment
local-machine --capability-profile go-acceptance-packages` run every
package and Go skips the unchanged. `test-selection` decides the rest, and its outputs, the matrices `matrix parallel-job-partitions --test-selection` and
`matrix capability-profiles --test-selection` print, turn it into jobs: each
selected parallel job partition runs `run --hosting-environment
local-machine --capability-profile product-feature-acceptance
--parallel-job-partition <name>`, the whole parallel job partition;
each selected runner-local capability profile runs `run
--hosting-environment local-machine --capability-profile
<capability-profile> --fips --directory
"$RUNNER_TEMP/<directory>"`, `kubernetes-worker-execution` after
`controls kubernetes`; and the FIPS shards run with `--fips` when the test selection
selects FIPS. CI uploads each run
directory's evidence. A job that fails runs `misses rerun` and `misses`.
This run is the only gating run. See [README.md](README.md#what-runs-where).

**Push to `main`.** No acceptance run. The Publish workflow publishes the
landed run's read map (`maps publish`), coverage baseline (`baseline publish`)
and Go caches (`gocache unpack`), and runs `maps check`.

**A scheduled or dispatched run.** Only what pull requests never run.
Each scheduled job runs only when `changed` reports that something it
covers changed since its last pass; a dispatched run always runs.

- Nightly: `postgres=next`, and, once for each version control provider,
  `run --hosting-environment local-machine --capability-profile
  vcs-provider-integration --version-control-provider <provider>`, whose
  coverage is then `local-machine/vcs-provider-integration`'s entry
  of `main`'s baseline; a failed provider files an `issue`.
- Nightly too: once for each chat service, `run --hosting-environment
  local-machine --capability-profile chat-service-integration
  --chat-service <service>`, then `status` for a service that passed and
  `issue` for one that failed.
- Every second hour, from `main`, in no environment: `reap` on aws, azure, gcp
  and the test GitHub organization (`cloud-resource-reaper.yml`); a failed
  reap files an `issue`.
- Weekly and on dispatch, with no approval: `run --stress` on the
  parallel job partitions `matrix stress` prints.
- The cloud hosting environments' `cross-cloud-workers` runs on
  `managed-cloud-platform`, which the Quality gate's `cloud-controls` job
  proves on the fake provider; no workflow runs it on a cloud.

**Once per cloud.** `bootstrap <root>/<cloud>` from a maintainer's
machine, never from CI, when a one-time root changes.

## Decisions

The maintainer's decisions for the tool, as its rules. The rules every
capability profile shares are decision 0016's
([the testing decisions](../research/decisions/0016-testing-and-acceptance.md#the-testing-decisions));
this section links a row there rather than repeat it.

**One entry point, one path per target.** Decision 0016, rows D-E and D4:
`infraweave-lab` starts every acceptance run, and `TestE2EFeatures` is the
only path from a deployment manifest to the gherkin feature scenarios.

**Go's cache decides the packages.** Decision 0016, row D-K: the unit and
`go-acceptance-packages` runs use only flags Go's test cache accepts and
restore the cache from `main`; `test-selection` covers parallel job partitions,
capability profiles, images, FIPS and whether each Go job runs.

**A miss fixes the selector, never the schedule.** Decision 0016, row D-P.
A confirmed miss opens a `selector-miss` issue; nothing joins it into the
read map, and no scheduled run reruns unchanged code to look for misses.

**`TestE2E` fails, never skips.** Decision 0016, rows D8 and D27.

**Repository reads are recorded.** Decision 0016, row D9; this file's
completeness tests read it through `internal/platform/testkit/repofiles`.

**Imports point one way.** Decision 0016, rows D-U and D-X: the manifest
is `test/lab/deployment` and the GitHub App client `test/lab/githubapp`.

**`--provisioned-test-infrastructure` overrides the capability
profile's.** `run` and `up` run or provision on the named infrastructure
instead of the one the capability profile file names; the capability
profile's gherkin feature scenarios and parallel job partition stay the
same.

**An empty plan runs nothing and passes.** `run --test-selection` with nothing
selected for the capability profile prints `nothing selected` and exits 0.

**The census is strict on every infrastructure.** A run of
gherkin feature scenarios passes only when at least one ran and every step passed, on
`local-testcontainers` as on every other infrastructure, so a skipped or
undefined step fails it.

**`verify` is read-only.** It reads the journal and manifest and
provisions and destroys nothing; it writes only `verify.json`, and fails
naming the first control that fails. The two-owner controls, which
provision and destroy, are a command of their own, `controls kubernetes`,
never `verify`; it writes `controls.json` and cleans up both owners on
every exit path.

**Preflight pins Terraform exactly.** Preflight requires the exact
Terraform release `test/deps` pins and, on a mismatch, fails naming both
versions. It returns the version it found, which `result.json`'s
`terraformVersion` records. `local-k3s-cluster`'s preflight is
`local-docker-services`', with no further k3s check.

**The services root is a setting.** `run.root` names the Terraform root
the `local-docker-services` infrastructure applies, by default
`test/terraform/local-docker-services`, and `run.terraform` and
`run.docker` the executables, beside it.

**The manifest names the infrastructure that deployed it.** The optional
envelope key `deployedOn` names it; `platform` is the deployed
infraweave's section. When it is present, `test/lab/deployment`'s decoder
and writer require that infrastructure's sections; when it is absent, the
capability profile's infrastructure decides. `local-k3s-cluster`'s Attach
sets it, and `down` and `verify` act through the infrastructure it names.

**The tenants.** The deployed platform's tenants are `accountAdmin`,
`noRole`, `otherAccount` and `otherOrg`, the keys of the manifest's
`platform.keyFiles`. The manifest's `platform.runSpace` and
`platform.caFile` are required whenever the `platform` section is
present. Dex and the run space follow decision 0016, rows D-G and D-H.

**The deployed server is the release image, covered, behind a front.**
`run` of `deployed-server-journeys` builds the `server-cover` target of
the bake file around a `-cover` binary built as a release is, rather
than pulling one, so the pull request's own server runs. The server
listens on plain HTTP, as behind an ingress, and its public URL is an
HTTPS front on loopback, signed by the run's CA, that lives as long as the
run; `up` refuses the capability profile. Dex's issuer,
`https://dex:5556`, is the name the services' network resolves;
onboarding dials Dex's loopback port for it and TLS verifies the name, so
the server and onboarding see one issuer.

**A version control provider is a package.** `--version-control-provider`
and a capability profile's `optionalVersionControlProviders` name a
provider as its `@version-control-provider:` tag's suffix
(`bitbucket-data-center`), and `hosted-vcs-providers` maps it to its
root's directory (`test/terraform/hosted-vcs-providers/bitbucket-data-center`).
Each provider runs its three feature files on three deployments, in the
order sources, webhooks, feedback.

**A watch ends cleanly.** An interrupt ends `progress` with exit 0, and
nothing prints after it.

**`bootstrap` applies only what the maintainer confirms.** It takes one
`<root>/<cloud>` and no `--cloud` flag. `state/aws` is a target for its
later applies; its first apply and migration stay in the runbook, as the
bucket they create holds every root's state. It refuses under `CI` or
`GITHUB_ACTIONS`, has no `--yes`, applies only after the root's name is
typed, and skips the prompt for an empty plan. There is no destroy
command: the runbook destroys a root by hand. Decision 0016, row D15,
holds the roots' state.

**Preflight checks the operator through the backend's profile.** STS
`GetCallerIdentity` as the `infraweave-lab` profile must end in
`:user/infraweave-lab-operator`; then `HeadBucket` on the state bucket and
`HeadObject` on each prerequisite's state key. The provider's account
stays Terraform's own check.

**Every mapped value is a secret.** The public repository's
logs print variables, and the values name the clouds' accounts.
`landing-zone` and `dns` write none; `WORKERS_<CLOUD>_INPUTS` is manual,
which `--check` checks and `bootstrap` never writes; a missing environment
is refused, named. The `reaper-identity` roots write repository secrets,
since the reaper's job waits on no environment. The token is
`gh auth token`'s, captured in memory, and the values are
`terraform output -json`'s, sealed to the environment's or the
repository's public key.

## Keeping this file current

A pull request that adds or changes a command, a flag or a setting
updates this file and the command's help in the same change.
`TestUnitHelpDescribesEveryCommandAndFlag` fails on a command without a
description or an example and on a flag whose help does not say what it
does, its values, its default and when to use it;
`TestUnitDesignDocumentDescribesEveryCommand` fails when a command has no
heading here, a heading names no command, or a command's section does not
name one of its flags; `TestUnitDesignDocumentNamesEverySetting` fails
when a key of `Config` is missing from [Settings](#settings).
