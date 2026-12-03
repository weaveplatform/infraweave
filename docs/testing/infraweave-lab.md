# infraweave-lab

Status: describes the commands, flags and settings of `infraweave-lab` on
`main`. Behaviour that open tickets add is marked *planned*, with the
ticket on a `ref:` line. `TestUnitDesignDocumentDescribesEveryCommand`
holds this file to the command tree and `TestUnitHelpDescribesEveryCommandAndFlag`
holds `--help` to the same standard (`internal/devtools/lab/help_test.go`).

`infraweave-lab` (`tools/infraweave-lab`, logic in `internal/devtools/lab`)
is the one entry point to the acceptance suites, locally and in CI. It
plans what a change selects, runs a suite on the platform it needs,
provisions and removes those platforms on their own, and prepares the VCS
lab's fixtures. This file is its design: the model it works in, every
command, every setting, when to use what, and the rules the maintainer has
decided. The scenario files in this directory say what each suite proves;
this file says how the tool runs them.

`infraweave-lab --help` and `infraweave-lab <command> --help` carry the
same descriptions: every command has a description and an example, and
every flag says what it does, its values, its default and when to use it.

## The model

### Suites

A suite is one YAML file of [`test/lab/suites`](../../test/lab/suites),
named for the file: what `infraweave-lab run <suite>` runs. The binary
embeds the files, and the acceptance harness reads the same files through
`test/lab/suite`, so the tool and the harness never disagree about which
scenarios a suite runs. A suite file sets:

| Key | Meaning |
|---|---|
| `kind` | empty runs godog features; `packages` runs the native `TestAcc` tests beside the code (the `native` suite) |
| `target` | `process`, infraweave built from the checkout and started by the harness, or `deployed`, a platform the suite deploys |
| `partition` | the partition whose scenarios the suite runs; empty runs every scenario outside the labs |
| `tags` | a Cucumber tag expression that narrows the partition |
| `features` | the feature directory or file, relative to `test/acceptance` |
| `platform` | where the scenarios run (below) |
| `roots` | the Terraform roots the suite applies; a change under one selects the suite |
| `clouds`, `hostCloud`, `bounds` | a managed cloud suite's clouds, the cloud hosting its platform, and the resource, cost and time limits a reviewer approves |
| `optional` | providers whose missing prerequisites skip their part of the run, reported as skipped, never as passed |

`infraweave-lab suite list` prints them all and `suite show <suite>` one,
with its SHA-256 digest, which a deployment journal records.

### Partitions

`test/lab/suites/partitions.yaml` is no suite: it places each scenario in
one partition, the first that lists one of its tags. The lab partitions
(`vcs-lab`, `kubernetes-lab`, `managed-cloud-workers`, `scim-compliance`)
come first and never run in a pull request job; then the pull request
partitions, each one CI job (`terraform-plans`, `terraform-vcs`,
`terraform`, `run-credentials`, `runs`, `integrations`, `identity`, and
`core`, which takes every scenario no other partition lists). `matrix`
prints the pull request partitions as the CI matrix.
[acceptance-process.md](acceptance-process.md) describes them.

### Platforms and the Registry

A suite's platform is what `infraweave-lab` provisions before its
scenarios start, and so whether a pull request may run it at all.

| Platform | What it provisions | Runs on the runner | Provided on `main` |
|---|---|---|---|
| `containers` | nothing: testcontainers starts what each scenario's tags name | yes | yes |
| `dockerservices` | Terraform-owned PostgreSQL, RustFS and TLS Gitea on the runner's Docker | yes | yes |
| `kubecluster` | the Docker services and a privileged k3s cluster beside them | yes | yes |
| `vcs` | repositories on the hosted VCS providers | no | planned |
| `aws`, `azure`, `google` | the platform and worker pools on one managed cloud | no | planned |
| `multicloud` | every cloud's pools against one platform | no | planned |

ref: LAB-06 #1025 (`kubecluster`), LAB-08 #1027 (`vcs`), LAB-09 #1028 to
LAB-12 #1031 (the clouds)

The Registry (`registry` in `internal/devtools/lab/run.go`) maps each
platform to the package that provides it: `containers`,
`dockerservices` and `kubecluster` today. A platform without an entry is refused by `run`
and `up`, naming it. Every provided platform does the same five things in
order: Preflight checks the prerequisites and applies nothing when one is
missing; Up provisions; Attach writes the deployment manifest; Diagnostics
keeps evidence of a failure; Down removes everything the run owns and
verifies its absence.

A suite on `containers` runs `TestAccFeatures`; a suite on any other
platform runs the same feature files through `TestE2EFeatures` against the
deployment. `--platform` on `run` and `up` replaces the suite's platform.

### Providers

A provider is one external service a platform reaches: a VCS provider
(`github`, `gitlab`, `bitbucketcloud`, `bitbucketdc`, `azuredevops`) or a
managed cloud. A provider is required unless its suite file lists it under
`optional`; an optional provider whose prerequisites are missing reports
as skipped. A `TestE2E` test fails, and never skips, when any other
prerequisite is missing. `dockerservices` refuses a suite that declares an
optional provider, since nothing on that platform is optional.

### The run directory and the journal

Every `run` and `up` works in one run directory: `--directory`, new or
empty, or for `run` alone `test/acceptance/out/lab/<suite>`, emptied
first. An existing directory with anything in it is refused, so a run
never adopts another's resources. A platform that provisions writes, before
anything exists, the journal `deployment.json`: the run's owner, the
suite, the Terraform executable and, for a managed cloud suite, the suite
file's digest and each cloud's stages. `down` and `verify` take the
directory and read the journal. Every file the tool writes there is
readable by its owner alone.

| File | Written by | Holds |
|---|---|---|
| `deployment.json` | `up`, `run` on a provisioning platform | the journal |
| `acceptance.json` | `up`, `run` on a provisioning platform | the deployment manifest |
| `readiness.json` | `dockerservices` and `kubecluster` Up | the owned resources and each service's readiness |
| `verify.json` | `verify` | each control and whether it passed |
| `controls.json` | `controls kubernetes` | the checkout, each failure control that passed, both owners' cleanups and whether all passed |
| `cleanup.json` | `down`, every `run` that provisioned | what Down destroyed and found remaining |
| `result.json` | `run` | the outcome: suite, revision, dirty tree, passed, Terraform version, partition, tags, features, FIPS, images, the scenario and step census, the error and the cleanup |
| `evidence/` | `run`, a failed `up` | `acceptance.log`, the cucumber report, and redacted diagnostics such as `terraform.log` |
| `coverage/` | `run` on a provisioning platform | the covered profiles |
| `pki/`, the Terraform stage's files, `bootstrap.log` | `dockerservices` and `kubecluster` Up; `kubecluster` adds the cluster's CA, client identity and kubeconfig under `pki/` | private inputs; Down deletes the keys, the saved plan and the state backup once absence is verified |

`run` on `containers` writes its coverage and `cucumber.json` to
`cover/accept`, and `run native` to `cover/native`, where `make accept`
and `make accept-native` write them.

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

The deployment manifest, `acceptance.json`, is the one file a platform
hands the scenarios: `TestE2EFeatures` reads the file
`INFRAWEAVE_LAB_MANIFEST` names, and `run` sets that variable. Its types
and its decoder are `test/deps`'s `Deployment` and `DecodeDeployment`. It
is strict JSON, schema 2:

```json
{
  "schema": 2,
  "owner": "iw-lab-<32 hex>",
  "suite": "policies",
  "services": {
    "postgres": {"container": "<64 hex>", "dsn": "postgres://..."},
    "objectStore": {"container": "<64 hex>", "endpoint": "http://127.0.0.1:<port>"},
    "gitea": {"container": "<64 hex>", "url": "https://127.0.0.1:<port>", "caFile": "<dir>/pki/gitea-ca.pem"}
  }
}
```

The envelope is `schema`, `owner`, `suite` and, optionally, `deployedOn`,
the platform that deployed the manifest. `platform` is a section, the
deployed infraweave, so the platform that deployed it has a key of its
own. The platform `deployedOn` names, or the suite's platform when it is
absent, decides exactly which sections the manifest carries, and
`DecodeDeployment` and `WriteDeployment` refuse any other section and any
unknown key:

| Section | Platforms | Holds |
|---|---|---|
| `services` | every platform | the Docker services: PostgreSQL's DSN, the object store's endpoint, Gitea's URL and the file of the CA that issued its certificate (`caFile`) |
| `kubernetes` | `kubecluster` | the k3s container, API endpoint, the owned namespace and the private kubeconfig file |
| `vcs` | `vcs` | the public webhook URL, the ingress's listen address, the hook journal directory, the provider's Terraform root and, for GitHub, the App's readiness and parked URL |
| `workers` | the clouds | each cloud's worker installation: cluster, namespace and pools |
| `platform` | the clouds | the deployed infraweave: provider, public URL, organization, account, and `keyFiles`, each tenant's private API key file; a key never appears in the manifest |

The `platform` section also holds `caFile`, the absolute path of the CA
the harness trusts beside the system roots, required whenever the section
is present, and `runSpace`, the run space onboarding creates, optional
until the quality gate moves to `infraweave-lab`. The schema is 2.

ref: ACC-02 #1045 (`platform.caFile`), LAB-13 #1032 (`platform.runSpace`)

`kubecluster`'s Attach sets `deployedOn` to `kubecluster`, so a
`kubernetes` deployment carries `services` and `kubernetes` even when
`--platform` provisioned it, and `down` and `verify` act through the
platform it names; a manifest without it, or no manifest, as after a
failed `up`, is acted on through `dockerservices`, whose cleanup is the
cluster's too.

ref: LAB-06 #1025 (`deployedOn`)

### Ownership

Every run has one owner, `iw-lab-` and 32 hexadecimal digits, made fresh
for the run and written to the journal before anything exists. Every
resource the run creates carries it: Docker containers, volumes and
networks carry the label `io.infraweave.lab.owner`, and the Terraform
state and variables name it. Cleanup acts only on what carries the
journal's owner, refuses an owner of any other shape before it reaches a
filter, and passes only when it reads back an empty Terraform state and no
resource with the owner's label. A failed cleanup keeps the journal, so
the next `down` can finish it; a second `down` verifies absence again.

## Commands

| Command | Does | Provisions | Destroys | Network |
|---|---|---|---|---|
| [`suite list`, `suite show`](#infraweave-lab-suite) | prints the suites | no | no | no |
| [`matrix`](#infraweave-lab-matrix) | prints the CI matrix | no | no | no |
| [`plan`](#infraweave-lab-plan) | prints what a change selects | no | no | `gh`, for the maps |
| [`run`](#infraweave-lab-run) | runs a suite | on a provisioning platform | what it provisioned, on every exit | what the scenarios reach |
| [`up`](#infraweave-lab-up) | provisions a platform | yes | what it applied, when it fails | image pulls |
| [`verify`](#infraweave-lab-verify) | checks a deployment's controls | no | no | the services' and the cluster's loopback ports |
| [`down`](#infraweave-lab-down) | removes a deployment | no | yes | no |
| [`controls kubernetes`](#infraweave-lab-controls-kubernetes) | proves the cluster's two-owner failure controls | two owners' deployments | both, on every exit | image pulls |
| [`progress`](#infraweave-lab-progress) | prints a running suite's progress | no | no | no |
| [`maps features`](#infraweave-lab-maps-features) | joins the partitions' feature maps | no | no | no |
| [`maps reads`](#infraweave-lab-maps-reads) | merges the recorded reads into the read map | no | no | no |
| [`maps check`](#infraweave-lab-maps-check) | fails when main's newest maps drift | no | no | `gh`, for the maps |
| [`misses`](#infraweave-lab-misses) | reports the queue's failures no plan selected | no | no | no |
| [`tunnel`](#infraweave-lab-tunnel) | runs the VCS lab's quick tunnel | a tunnel | the tunnel, on `stop` | Cloudflare |
| [`app`](#infraweave-lab-app) | sets up, checks and restores the GitHub App | no | no | GitHub, for `restore` |
| [`tls issue`](#infraweave-lab-tls-issue) | writes a TLS fixture | no | no | no |
| [`password hash`](#infraweave-lab-password-hash) | hashes a password | no | no | no |
| [`bootstrap`](#infraweave-lab-bootstrap) | applies a one-time cloud root and writes its secrets | the root, after you confirm | no | AWS, the root's cloud and GitHub |

Every command exits 0 when it succeeds and 1 when it fails, after printing
`infraweave-lab: <error>` to standard error; an unknown command, a missing
argument and a setting that does not load fail the same way. No command
has another exit status. Errors and progress lines go to standard error,
output to standard output.

`run`, `up`, `down`, `verify` and `controls kubernetes` find the repository as the nearest
directory at or above the working directory whose `go.mod` declares
`github.com/weaveplatform/infraweave`, and fail outside one; `plan` asks
`git` for it.

### `infraweave-lab`

The root prints its help. Its one flag, `--config`, is global: every
command takes it (see [Settings](#settings)). `--version` prints the
build's version and `--help` the help of any command.

### `infraweave-lab suite`

Prints the help of `list` and `show`. Reads the embedded suite files and
nothing else, and writes nothing.

#### `infraweave-lab suite list`

Prints one row per suite: name, target (`-` for the native suite),
platform, partition (`-` for every scenario outside the labs), tags and
clouds. Use it to find the suite to run and the platform it provisions.

#### `infraweave-lab suite show`

`suite show <suite>` prints one suite's file as YAML, with
`partitionTags`, the tags that place a scenario in its partition;
`platformCloud`, the cloud hosting a managed cloud suite's platform; and
`digest`. It fails naming the suite when no file defines it.

### `infraweave-lab matrix`

Prints the GitHub Actions matrix of the acceptance partitions as one line
of JSON, `{"include": [...]}`: each pull request partition in placement
order, each with a 75-minute job budget, so the Go deadline of 60 minutes
fires first and names the test still running. The quality gate's `plan`
job prints it for the `accept` jobs. `--fips` prints the FIPS jobs'
matrix, which puts the `native` shard first; the flag is the `fips`
setting.

`--plan <plan.json>` (`matrix.plan`) keeps what a plan selects: each
partition with a selected feature, whose shard lists those features
comma separated in `features`, which `run --features` takes, and, under
`--fips`, `native` when the plan's `acc` section names a package. A plan
that selects everything keeps every shard, with no `features`; one that
selects nothing prints `{"include":[]}`, and the workflow starts no job.

| Flag | Setting | Meaning |
|---|---|---|
| `--fips` | `fips` | the FIPS jobs' matrix, `native` first |
| `--plan` | `matrix.plan` | plan file whose selection the matrix keeps; default every shard |

### `infraweave-lab plan`

Diffs the working tree, or `--head`, against the merge-base of `HEAD` and
`origin/main`, or `--base`, and prints the unit packages, the native `acc`
packages, the features by partition, the runner-local suites and the
images the change selects, each with its reasons. It reads the selection
maps (`reads.json`, `features.json`) recorded at the base, or at the
newest of its first parents that has them, from the
`selection-maps-<commit>` artifact through `gh`, or from `--maps`.

A change it cannot attribute selects everything, naming the rule: `base`,
`head`, `path` (a run-everything path changed), `go-list`, `features` or
`maps`. None of these is an error: `plan` fails only outside a repository
or when the suite files do not load. It runs `git`, `go list` and `gh`,
and writes nothing.

| Flag | Setting | Meaning |
|---|---|---|
| `--base` | `plan.base` | revision to diff from; default the merge-base of `HEAD` and `origin/main` |
| `--head` | `plan.head` | commit to plan, which must be the checked-out one; default the working tree |
| `--maps` | `plan.maps` | directory of `reads.json` and `features.json`; default fetch the artifact |
| `--format` | `plan.format` | `json` (default, schema 1, for CI) or `text` (for a reader) |
| `--explain` | none | print the chain of reasons for one package, feature, suite, image or path instead |

The plan's JSON and the selection rules are in the
[README's Selection section](README.md#selection).

### `infraweave-lab run`

`run <suite>` runs one suite and fails unless it passes. A features suite
on `containers` runs `TestAccFeatures` as `make accept PARTITION=<partition>`
does. A features suite on any other platform runs `TestE2EFeatures`: the
platform's Preflight, Up and Attach, then the scenarios against the
manifest, then Down on every exit once Up provisioned anything, then
Diagnostics after a failure. The native suite runs every `TestAcc` test
but `TestAccFeatures`, as `make accept-native` does, or only the `acc`
packages of `--plan`. A features run passes only when at least one
scenario ran and every step passed, so a skipped or undefined step fails
it, and with `--features` only when every scenario came from the list.
`run` prints `result.json` on standard output.

| Flag | Setting | Meaning |
|---|---|---|
| `--platform` | `run.platform` | platform to run on instead of the suite's; `containers`, `dockerservices` or `kubecluster` today |
| `--tags` | `run.tags` | tag expression ANDed with the suite's; default `INFRAWEAVE_ACCEPT_TAGS` |
| `--features` | `run.features` | feature files, relative to `test/acceptance`, below the suite's features |
| `--stress` | `run.stress` | `INFRAWEAVE_ACCEPT_STRESS` for the run; `--stress` alone is `refuse=0.2,latency=500ms,cpus=0.5`; give a value as `--stress=<list>` |
| `--directory` | `run.directory` | new or empty run directory; default `test/acceptance/out/lab/<suite>`, emptied |
| `--plan` | `run.plan` | plan file whose `acc` section the native suite runs; an empty section prints `nothing selected` and exits 0 |
| `--record-features` | `run.record-features` | give each feature its own GOCOVERDIR and write `features.json` beside `result.json`; refuses a working tree with uncommitted changes |
| `--fips` | `fips` | build with `GOFIPS140=certified` and run with `GODEBUG=fips140=only`, as `FIPS=1` |
| `--root`, `--terraform`, `--docker` | `run.root`, `run.terraform`, `run.docker` | the `dockerservices` and `kubecluster` platforms' Terraform root and executables |

The variables `run` sets for the acceptance suite (`INFRAWEAVE_ACCEPT_PARTITION`,
`_TAGS`, `_FEATURES`, `_CUCUMBER`, `_OUT`, `_BINARY`, `INFRAWEAVE_LAB_MANIFEST`
and `GOWORK`) replace the inherited ones; the rest of the environment
passes through.

`--record-features` writes `features.json`, keyed by the checked-out
commit, beside `result.json`, recording each feature's covered packages
and steps; it refuses a working tree that differs from the commit and
names the changed paths. The per-feature coverage is merged back into
`cover/accept`, so its totals equal an unrecorded run's.

ref: UNIT-05 #1055

### `infraweave-lab up`

`up <suite>` provisions the suite's platform, or `--platform`'s, into
`--directory` and runs no scenario. Preflight applies nothing when a
prerequisite is missing: for `dockerservices`, a Docker CLI that reaches
no daemon, a Terraform other than the pinned release (naming both
versions), a missing services root, or a suite that declares an optional
provider. `kubecluster`'s Preflight is the same; it checks nothing
more, since k3s runs from the services root. Up writes the journal,
applies the owned resources and waits for each service, and on
`kubecluster` then for the cluster: its container's owner labels, then
the kubeconfig it exports reaching `/readyz` with one Ready node and the
namespace annotated with the owner. A cluster that does not become ready
fails `up`, and `run`, naming the check that last failed. Attach writes
`acceptance.json`, which `up` also prints. A
failed `up` keeps its diagnostics in `evidence/` and destroys what it
applied. `containers`, which provisions nothing, is refused.

Flags: `--directory` (`run.directory`, required), `--platform`
(`run.platform`), and `--root`, `--terraform` and `--docker` as for `run`.
Use `up` to keep a deployment between runs while you work against it, and
`down` when you are done.

### `infraweave-lab verify`

Reads the journal and manifest in `--directory` and checks the
deployment's controls, in order, provisioning and destroying nothing: the
manifest is the journal's, every service passes readiness, the Terraform
state holds resources the journal's owner owns, and Docker lists the
owner-labelled containers, volumes and networks. A deployment with a
cluster adds the cluster control: its containers are running, labelled
with the owner, suite and service and publish their ports on loopback,
the kubeconfig reaches `/readyz` with one Ready node, and the namespace
carries the owner annotation. It writes and prints `verify.json` and fails
naming the first control that fails. The two-owner controls are
`controls kubernetes`'s.

Flags: `--directory` (`run.directory`, required), and `--root`,
`--terraform` and `--docker` as for `run`, naming what `up` used. It reads
the journal of a `dockerservices` or `kubecluster` deployment, acts
through the platform the manifest's `deployedOn` names, and refuses any
other journal.

### `infraweave-lab down`

Destroys what the journal in `--directory` owns once the Terraform state
and variables name the journal's owner, then reads back an empty state and
no container, volume or network with the owner's label, and only then
deletes the private inputs. It writes and prints `cleanup.json`, and fails
when anything the run owned remains, keeping the journal. Run again, it
verifies absence again.

Flags: `--directory` (`run.directory`, required), and `--root`,
`--terraform` and `--docker` as for `run`, naming what `up` used. It reads
the journal of a `dockerservices` or `kubecluster` deployment, acts
through the platform the manifest's `deployedOn` names, and refuses any
other journal.

### `infraweave-lab controls`

Prints the help of `kubernetes`. `controls` proves a platform's failure
controls that `verify` cannot, since they provision and destroy: two
owners' deployments, each owner's records refused against the other's
resources, and cleanup that removes one owner and leaves the other.

#### `infraweave-lab controls kubernetes`

Provisions two owners' deployments of the `kubernetes` suite on
`kubecluster` into `--directory` (`run.directory`, new or empty,
required), one in `a` and one in `b`, and requires, in order:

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
`down`. `--root`, `--terraform` and `--docker` are as for `run`. These are
`verify_kubernetes.py`'s controls; CI runs them before the suite.

ref: LAB-06 #1025, LAB-14 #1033

### `infraweave-lab progress`

`progress <directory>` prints the newest record of the first eight
`progress.jsonl` files under the directory as one line, `acceptance
progress` and JSON, at once and every 30 seconds until interrupted, which
ends it with exit 0. `go test` buffers a test's output until the test
ends; the acceptance suite appends to `progress.jsonl` as it goes, so this
shows where a running suite is. Records keep bounded scalar fields only,
never a request body or an error. `--once` prints one snapshot and exits;
it is no setting.

### `infraweave-lab tunnel`

Runs the VCS lab's webhook path: a cloudflared quick tunnel, which needs
no account, from a public `trycloudflare.com` URL to the lab's local
ingress, so GitHub, Bitbucket Cloud and Azure DevOps can reach a run on
the runner. A session directory, readable by its owner alone, holds one
session's `session.json`, `ready.json`, `stop.json` and `result.json`.

#### `infraweave-lab tunnel install`

Downloads the cloudflared release `test/deps` pins, verifies its checksum
and writes it to `--destination` (`tunnel.destination`), a new file. Linux
only; an existing file is refused.

#### `infraweave-lab tunnel run`

Starts `--binary` (`tunnel.binary`) with an empty private configuration
and none of this process's credentials, tunnelling to `--origin`
(`tunnel.origin`, `http://127.0.0.1:<port>` or `http://localhost:<port>`),
in `--session-directory` (`tunnel.session-directory`). It stops a tunnel
that has not opened within 45 seconds, runs until `tunnel stop` or an
interrupt, and records how the session ended.

#### `infraweave-lab tunnel url`

Waits up to `--wait` (`tunnel.wait`, default 1m0s; 0 checks once) for the
tunnel in `--session-directory` to open and prints its URL, failing and
naming the bound when it does not open within 45 seconds or the wait.

#### `infraweave-lab tunnel stop`

Asks the tunnel in `--session-directory` to stop, waits up to 15 seconds
for its recorded end, and fails when a tunnel that opened exited on its
own rather than on request.

### `infraweave-lab app`

Manages the GitHub App the VCS lab's github provider receives webhooks
through. Between runs its hook is parked at a fixed URL; a run leases the
hook to its own tunnel after journaling how to restore it. The App's
credentials come from the environment alone, never a flag or a file, and
every error is scrubbed of them.

#### `infraweave-lab app secret`

Derives the App's webhook secret from the App ID in
`INFRAWEAVE_TEST_VCS_USER` and the private key in
`INFRAWEAVE_TEST_VCS_TOKEN`, writes it to `--secret-file`
(`app.secret-file`), a new private file, and prints the key's fingerprint
and the readiness value to record as `LAB_GITHUB_HOOK_READY`. It makes no
API call. An operator runs it once, at setup.

#### `infraweave-lab app check`

Fails, naming the variable at fault, unless `LAB_GITHUB_APP_ID` and
`LAB_GITHUB_APP_PRIVATE_KEY` hold a valid App key,
`LAB_GITHUB_HOOK_READY` is that key's readiness and
`LAB_GITHUB_HOOK_PARKED_URL` is a valid parked URL. No API call, no
file. Run it before a GitHub lab run provisions anything.

#### `infraweave-lab app restore`

Restores the App hook of every cleanup journal in `--journal-directory`
(`app.journal-directory`, the manifest's `vcs.hookJournals`) through the
GitHub API, verifying every changed property, and fails naming each hook
it cannot restore. A directory without journals needs no credential. Run
it after a GitHub lab run that failed.

### `infraweave-lab tls`

Prints the help of `issue`.

#### `infraweave-lab tls issue`

Creates `--directory` (`tls.directory`), new and readable by its owner
alone, and writes `gitea-ca.pem`, `gitea-cert.pem` and `gitea-key.pem`: a
CA and a server certificate it signs for `localhost`, `127.0.0.1` and
`::1`, with FIPS-compatible keys. The `dockerservices` platform issues its
own during `up`; this is for a deployment made another way.

### `infraweave-lab password`

Prints the help of `hash`.

#### `infraweave-lab password hash`

Reads the password as the first line of standard input, so it never
appears in a process list, and prints its hash in `--scheme`
(`password.scheme`): `pbkdf2`, the break-glass hash
`infraweave auth hash-password` prints, or `bcrypt` at cost 12, a Dex
static password. Spaces are part of the password; an empty one fails.

### `infraweave-lab maps`

`maps` builds the selection maps `plan` reads; it prints its help. `plan`
uses the maps at a pull request's merge-base, or the newest older ones,
and runs everything when none exist.

### `infraweave-lab maps features`

`maps features -o features.json <fragment>...` joins the `features.json`
fragments that each partition's `run --record-features` wrote: every
feature covers the union of the packages and steps its fragments record.
It refuses fragments of different commits and a feature that covers no
package.

| Flag | Setting | Meaning |
|---|---|---|
| `--output`, `-o` | `maps.output` | file the joined map is written to; required |

ref: UNIT-05 #1055

### `infraweave-lab maps reads`

`maps reads -o reads.json --commit <commit> <recording directory>` merges
the JSON lines each test binary appended to the directory
`INFRAWEAVE_TEST_READS` named into the read map `reads.json`, through
`test/repofiles`' merge: each package directory with the files its tests
read outside it and the directories they walked. Every package with
TestUnit or native TestAcc tests that `go list` finds gets an entry, an
empty one when its tests read nothing outside it, so `maps check` can
tell a package the map never saw from one that reads nothing. The merge
queue's unit
runs on three systems and its native run write into separate
directories, which its `maps` job downloads into one, since each binary's
recording has a name of its own. A line that does not decode, or a path
that is not clean and relative, is refused, and so is a commit that is
not a full hash.

| Flag | Setting | Meaning |
|---|---|---|
| `--output`, `-o` | `maps.output` | file the read map is written to; required |
| `--commit` | `maps.commit` | the commit the recorded runs tested; required |

### `infraweave-lab maps check`

`maps check` is the nightly drift check on main. It fetches the newest
`selection-maps-<commit>` artifact of `HEAD` or its 50 first parents with
`gh`, or reads `--directory`, and fails when:

- the maps' commit is more than `--max-age` older than `HEAD`, which
  means the merge queue's `maps` job stopped publishing;
- a package of `HEAD` with TestUnit or native TestAcc tests has no entry
  in `reads.json`;
- a feature file under `test/acceptance/features` has no entry in
  `features.json`.

It prints the commits it compared and each problem as Markdown, for the
job summary. With no maps at all it fails too, as a plan without maps
runs everything.

| Flag | Setting | Meaning |
|---|---|---|
| `--directory` | `maps.directory` | directory holding `reads.json` and `features.json`; by default the newest artifact |
| `--max-age` | `maps.max-age` | how much older than `HEAD` the maps may be; `24h` |

### `infraweave-lab misses`

`misses --plans <directory> --results <directory>` is the merge queue's
miss report. A pull request runs only what its plan selects, and the
queue runs everything, so a test that fails in the queue outside every
grouped pull request's plan would have passed unseen on the pull
request: a selector bug. `misses` reads each grouped pull request's plan,
recomputed against its parent in the queue, and the results the run's
jobs left: go test output, as `-json` events or text, whose failed
packages it takes, and the partitions' `cucumber.json`, whose features
with a failed or undefined step it takes. It prints each failure, the
jobs it failed in and the plans that selected it, and a failure no plan
selected is a miss. A plan that selects everything selects every
failure.

It exits 0 whatever failed, and 1 only when it cannot read the plans or
results; the queue's own jobs decide whether the group merges.

| Flag | Setting | Meaning |
|---|---|---|
| `--plans` | `misses.plans` | directory of `<label>.json` plans; required |
| `--results` | `misses.results` | directory with a subdirectory of results per job; required |
| `--output` | `misses.output` | file the misses are written to as JSON |

### `infraweave-lab bootstrap`

`bootstrap <root>/<cloud>` applies one of the one-time roots under
`test/terraform/platform`, such as `landing-zone/aws` or
`objectstore/google`, whose state lives in the lab state bucket, and
writes the GitHub environment secrets that
`test/terraform/platform/bootstrap.yaml` maps from its outputs. The
mapping is strict YAML: the bucket, its region, the backend profile and
the operator user, then each root's state key, the roots it requires, its
environment, `secrets` (secret name to output, then a key path into the
output's object) and `manual`, the secrets a maintainer writes by hand.

It refuses to run when `CI` or `GITHUB_ACTIONS` is set. Preflight then
fails naming the check: `inputs` (the root's `terraform.tfvars` sets every
variable without a default), `operator identity` (the `infraweave-lab`
AWS profile signs in as `user/infraweave-lab-operator`), `state bucket`,
`prerequisite <root>` (that root's state is in the bucket) and
`GitHub environment <name>`. It prints the plan's summary, redacted, and
applies that saved plan only after you type the root's name at
`Type <root>/<cloud> to apply this plan:`; anything else, or the end of
the input, applies nothing. There is no `--yes`. An empty plan skips the
prompt. Each mapped output is then sealed to the environment's public key
and written through the GitHub API as your `gh auth token`; no value is
printed, logged or passed as an argument. The runbook is in
[bootstrap.md](bootstrap.md).

`--check [<root>/<cloud>]` applies nothing: it prints, per environment,
the mapped and manual secrets the environment lacks, and fails when any
is missing.

| Flag | Setting | Meaning |
|---|---|---|
| `--check` | none | list the missing secrets instead of applying |
| `--directory` | `bootstrap.directory` | private directory for the stage's provider data, log, saved plan and `bootstrap.json`; default a new temporary one |
| `--repo` | `bootstrap.repo` | the repository whose environments get the secrets; default `weaveplatform/infraweave` |
| `--terraform` | `bootstrap.terraform` | the Terraform executable; default `terraform` on the `PATH` |

The directory keeps the log, scrubbed of every output value, and
`bootstrap.json`: the redacted plan summary, whether it applied, and the
names of the secrets written. The saved plan, which holds the plan's
values, is deleted when the command ends.

### Planned commands and commands that do not exist

- There is no `onboard` or `offboard` command: the cloud platform calls
  onboarding and offboarding through its hooks. ref: LAB-13 #1032
- There is no `pki` command: `tls issue` writes the TLS fixture.

`test/acceptance/cmd/infraweave-lab` is a different binary of the same
name: the helper `test/terraform/lab/labctl.py` and `cloudlab.py` call,
with commands such as `install-tunnel` and `hash-password`. It goes with
the Python. ref: LAB-14 #1033

## Settings

A setting is a flag, an `INFRAWEAVE_LAB_*` environment variable or a key
of the `--config` YAML file, and the first of those that is set wins:
**flag > environment > file > default**. The variable is
`INFRAWEAVE_LAB_` and the key in upper case with `.` and `-` as `_`.

The file is decoded strictly, with viper's `UnmarshalExact`: a key that
names no setting fails every command, including one that ignores that
setting. A command binds only its own flags, so a file may hold every
command's settings. Flags that are no setting are never bound: `--config`,
`--help`, `--version`, `plan --explain`, `progress --once` and
`bootstrap --check`. The App's credentials, the GitHub token and
passwords are never settings.

| Key | Flag | Environment | Default | Commands |
|---|---|---|---|---|
| `fips` | `--fips` | `INFRAWEAVE_LAB_FIPS` | `false` | `matrix`, `run` |
| `matrix.plan` | `--plan` | `INFRAWEAVE_LAB_MATRIX_PLAN` | none | `matrix` |
| `plan.base` | `--base` | `INFRAWEAVE_LAB_PLAN_BASE` | merge-base of `HEAD` and `origin/main` | `plan` |
| `plan.head` | `--head` | `INFRAWEAVE_LAB_PLAN_HEAD` | the working tree | `plan` |
| `plan.maps` | `--maps` | `INFRAWEAVE_LAB_PLAN_MAPS` | fetch `selection-maps-<commit>` | `plan` |
| `plan.format` | `--format` | `INFRAWEAVE_LAB_PLAN_FORMAT` | `json` | `plan` |
| `run.platform` | `--platform` | `INFRAWEAVE_LAB_RUN_PLATFORM` | the suite's | `run`, `up` |
| `run.tags` | `--tags` | `INFRAWEAVE_LAB_RUN_TAGS` | `INFRAWEAVE_ACCEPT_TAGS`, or none | `run` |
| `run.features` | `--features` | `INFRAWEAVE_LAB_RUN_FEATURES` | the suite's features | `run` |
| `run.stress` | `--stress` | `INFRAWEAVE_LAB_RUN_STRESS` | none | `run` |
| `run.directory` | `--directory` | `INFRAWEAVE_LAB_RUN_DIRECTORY` | `test/acceptance/out/lab/<suite>` for `run`; required for `up`, `verify`, `down`, `controls kubernetes` | `run`, `up`, `verify`, `down`, `controls kubernetes` |
| `run.plan` | `--plan` | `INFRAWEAVE_LAB_RUN_PLAN` | none | `run` |
| `run.root` | `--root` | `INFRAWEAVE_LAB_RUN_ROOT` | `test/terraform/lab/services` | `run`, `up`, `verify`, `down`, `controls kubernetes` |
| `run.terraform` | `--terraform` | `INFRAWEAVE_LAB_RUN_TERRAFORM` | `terraform` on the `PATH` | `run`, `up`, `verify`, `down`, `controls kubernetes` |
| `run.docker` | `--docker` | `INFRAWEAVE_LAB_RUN_DOCKER` | `docker` on the `PATH` | `run`, `up`, `verify`, `down`, `controls kubernetes` |
| `tunnel.destination` | `--destination` | `INFRAWEAVE_LAB_TUNNEL_DESTINATION` | required | `tunnel install` |
| `tunnel.binary` | `--binary` | `INFRAWEAVE_LAB_TUNNEL_BINARY` | required | `tunnel run` |
| `tunnel.origin` | `--origin` | `INFRAWEAVE_LAB_TUNNEL_ORIGIN` | required | `tunnel run` |
| `tunnel.session-directory` | `--session-directory` | `INFRAWEAVE_LAB_TUNNEL_SESSION_DIRECTORY` | required | `tunnel run`, `url`, `stop` |
| `tunnel.wait` | `--wait` | `INFRAWEAVE_LAB_TUNNEL_WAIT` | `1m0s` | `tunnel url` |
| `app.secret-file` | `--secret-file` | `INFRAWEAVE_LAB_APP_SECRET_FILE` | required | `app secret` |
| `app.journal-directory` | `--journal-directory` | `INFRAWEAVE_LAB_APP_JOURNAL_DIRECTORY` | required | `app restore` |
| `tls.directory` | `--directory` | `INFRAWEAVE_LAB_TLS_DIRECTORY` | required | `tls issue` |
| `password.scheme` | `--scheme` | `INFRAWEAVE_LAB_PASSWORD_SCHEME` | required | `password hash` |
| `maps.output` | `--output`, `-o` | `INFRAWEAVE_LAB_MAPS_OUTPUT` | required | `maps features`, `maps reads` |
| `maps.commit` | `--commit` | `INFRAWEAVE_LAB_MAPS_COMMIT` | required | `maps reads` |
| `maps.directory` | `--directory` | `INFRAWEAVE_LAB_MAPS_DIRECTORY` | the newest artifact | `maps check` |
| `maps.max-age` | `--max-age` | `INFRAWEAVE_LAB_MAPS_MAX_AGE` | `24h0m0s` | `maps check` |
| `misses.plans` | `--plans` | `INFRAWEAVE_LAB_MISSES_PLANS` | required | `misses` |
| `misses.results` | `--results` | `INFRAWEAVE_LAB_MISSES_RESULTS` | required | `misses` |
| `misses.output` | `--output` | `INFRAWEAVE_LAB_MISSES_OUTPUT` | none | `misses` |
| `bootstrap.directory` | `--directory` | `INFRAWEAVE_LAB_BOOTSTRAP_DIRECTORY` | a new private temporary directory | `bootstrap` |
| `bootstrap.repo` | `--repo` | `INFRAWEAVE_LAB_BOOTSTRAP_REPO` | `weaveplatform/infraweave` | `bootstrap` |
| `bootstrap.terraform` | `--terraform` | `INFRAWEAVE_LAB_BOOTSTRAP_TERRAFORM` | `terraform` on the `PATH` | `bootstrap` |

A file that keeps a local deployment's settings:

```yaml
run:
  directory: /tmp/lab-policies
  terraform: /opt/terraform-1.14/terraform
```

```sh
infraweave-lab up policies --config lab.yaml
infraweave-lab verify --config lab.yaml
infraweave-lab down --config lab.yaml
```

## When to use what

**Local development.**

- `infraweave-lab plan --format text` before pushing, to see what CI will
  run and why; `--explain <entry>` when something is selected that you do
  not expect.
- `infraweave-lab run <partition>` to run one partition as its CI job
  does, with `--features` and `--tags` to narrow it to what you are
  working on, and `--fips` or `--stress` to reproduce a FIPS or stress
  failure.
- `infraweave-lab up <suite> --directory <dir>`, `verify` and `down` to
  keep a `dockerservices` or `kubecluster` deployment while you work
  against it, and to check its controls without provisioning again.
- `infraweave-lab controls kubernetes --directory <dir>` after changing
  the cluster, the services root or cleanup, to prove two owners never
  reach each other's resources.
- `infraweave-lab progress test/acceptance/out` in a second terminal while
  a long suite runs.

**CI on a pull request.** `plan` decides what runs. Each selected
partition runs `run <partition>`, the native packages `run native --plan
plan.json`, and a selected runner-local suite `run <suite> --directory
"$RUNNER_TEMP/..."`; CI uploads the run directory's evidence. Today the
quality gate still runs every partition through `make accept` and the
`policies` and `kubernetes` batches through `labctl.py`, with a
report-only job comparing `run identity` against `make accept` and
another running `controls kubernetes` and comparing `run kubernetes
--fips` against `labctl.py`'s `kubernetes` batch, until the gate moves to
`infraweave-lab`. See [README.md](README.md#what-runs-where).

ref: LAB-14 #1033, UNIT-06 #1056

**Merge queue.** Every partition, `run native`, every FIPS shard
(`run --fips`) and both runner-local suites, in full: the queue ignores
selection and enforces the coverage gate.

**Nightly.** The suites pull requests never run: every partition and
native on the newest tool releases, postgres-next, `objectstore-cloud`
and the VCS providers, whose runs need the tunnel and, for GitHub, the
App that `tunnel` and `app` manage.

**Weekly and before a release.** `run --stress` on the stress partitions,
and, approved once per run, the cloud suites (`workers-<cloud>`,
`workers-multicloud`, `federation-<cloud>`, `kek-cloud`).

## Decisions

The maintainer's decisions so far, as the tool's rules.

**`--platform` overrides the suite's platform.** `run` and `up` run or
provision on the named platform instead of the one the suite file names;
the suite's scenarios and partition stay the same.

ref: LAB-04 #1023 (PR #1083), decision 2

**An empty plan runs nothing and passes.** `run native --plan` with an
empty `acc` section prints `nothing selected` and exits 0.

ref: LAB-04 #1023 (PR #1083), decision 1

**The census is strict on every platform.** A features run passes only
when at least one scenario ran and every step passed, on `containers` as
on every other platform, so a skipped or undefined step fails it.

ref: LAB-04 #1023 (PR #1083), decision 5

**`verify` is read-only.** It reads the journal and manifest and
provisions and destroys nothing; it checks readiness, Terraform state
ownership and the owner-labelled resources, writes only `verify.json`, and
fails naming the first control that fails. On a cluster deployment it
adds the cluster check: containers running, labelled and publishing their
ports, the kubeconfig reaching `/readyz` with one Ready node, and the
namespace carrying the owner annotation. The two-owner controls, which
provision and destroy, are a command of their own, `controls kubernetes`,
never `verify`; it writes `controls.json` and cleans up both owners on
every exit path.

ref: LAB-05 #1024 (PR #1095), decision 2; LAB-06 #1025, decision 1

**Preflight pins Terraform exactly.** Preflight requires the exact
Terraform release `test/deps` pins and, on a mismatch, fails naming both
versions. It returns the version it found, which `result.json`'s
`terraformVersion` records. The cluster platform's preflight is the same
as the Docker services', with no further k3s check.

ref: LAB-05 #1024 (PR #1095), decisions 3 and 4; LAB-06 #1025, decision 3

**The services root is a setting.** `run.root` names the Terraform root
the `dockerservices` platform applies, by default
`test/terraform/lab/services`, and `run.terraform` and `run.docker` the
executables, beside it.

ref: LAB-05 #1024 (PR #1095), decision 4

**The manifest names the platform that deployed it.** The optional
envelope key `deployedOn` names it; `platform` is already the cloud
section. When it is present, `DecodeDeployment` and `WriteDeployment`
require that platform's sections; when it is absent, the suite's platform
decides. `kubecluster`'s Attach sets it, and `down` and `verify` act
through the platform it names.

ref: LAB-06 #1025, decision 2

**Recorded feature maps go beside `result.json`.** `run --record-features`
writes `features.json` beside `result.json` in the run directory, keyed by
the checked-out commit, and refuses a dirty tree; `maps features` joins
the partitions' fragments into one map.

ref: UNIT-05 #1055 (PR #1096), decisions 1, 2 and 4

**The tenants.** The deployed platform's tenants are `accountAdmin`,
`noRole`, `otherAccount` and `otherOrg`, the keys of the manifest's
`platform.keyFiles`. The manifest's `platform.runSpace` is optional until
the quality gate moves to `infraweave-lab`, and `platform.caFile` is
required whenever the `platform` section is present. There is no
`onboard` or `offboard` command.

ref: LAB-13 #1032 (PR #1093), decisions 1, 6 and 10; ACC-02 #1045 (PR #1092), decisions 3 and 6

**`TestE2E` fails, never skips.** A missing prerequisite fails an
end-to-end run; only a provider the suite file lists under `optional`
reports as skipped.

ref: decision 0016; PR #1067

**A watch ends cleanly.** An interrupt ends `progress` with exit 0, and
nothing prints after it.

ref: PR #1091, decision 2

**Repository reads are recorded.** Tests read repository files only
through `test/repofiles`, which records each read for the selection maps;
this file's completeness test reads it that way.

ref: UNIT-09 #1077 (PR #1086)

**`bootstrap` applies only what the maintainer confirms.** It takes one
`<root>/<cloud>` and no `--cloud` flag; `state/aws` is no target, and its
first apply and migration stay in the runbook. It refuses under `CI` or
`GITHUB_ACTIONS`, has no `--yes`, applies only after the root's name is
typed, and skips the prompt for an empty plan. There is no destroy
command: the runbook destroys a root by hand.

ref: LAB-15 #1058, decisions 4, 5 and 9

**Preflight checks the operator through the backend's profile.** STS
`GetCallerIdentity` as the `infraweave-lab` profile must end in
`:user/infraweave-lab-operator`; then `HeadBucket` on the state bucket and
`HeadObject` on each prerequisite's state key. The provider's account
stays Terraform's own check.

ref: LAB-15 #1058, decision 3

**Every mapped value is an environment secret.** The public repository's
logs print variables, and the values name the labs' accounts. `landing-zone`
and `dns` write none; `WORKERS_<CLOUD>_INPUTS` is manual, which `--check`
checks and `bootstrap` never writes; a missing environment is refused,
named. The token is `gh auth token`'s, captured in memory, and the values
are `terraform output -json`'s, sealed to the environment's public key.

ref: LAB-15 #1058, decisions 6 and 7

## Keeping this file current

A pull request that adds or changes a command, a flag or a setting
updates this file and the command's help in the same change.
`TestUnitHelpDescribesEveryCommandAndFlag` fails on a command without a
description or an example and on a flag whose help does not say what it
does, its values, its default and when to use it;
`TestUnitDesignDocumentDescribesEveryCommand` fails when a command has no
heading here, a heading names no command, or a command's section does not
name one of its flags.
