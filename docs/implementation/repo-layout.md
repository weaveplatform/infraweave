# Repository layout

This guide is the package tree and the rules for placing new code. The
shape is [decision 0004](../research/decisions/0004-repository-architecture.md),
which adopts option 5 of the architecture options,
[the modular monolith](../research/architecture-options/5-modular-monolith.md):
business domains under `internal/<domain>/`, all of one
[shape](#the-shape-of-a-domain), over shared `platform`, `kernel` and `iac`
trees, with every worker-side process in `internal/agent`. Phase status lives
in the [implementation plan](plan.md); the
[definition of done](definition-of-done.md) holds the checks every pull
request passes.

Module: `github.com/weaveplatform/infraweave`. One Go module, two release
binaries (`infraweave` and `infraweavectl`), and developer commands under
`tools/`. Builds run with `GOWORK=off`, so a local `go.work` never hides a
dependency missing from `go.mod`.

The tests of `internal/layout` hold the repository to this guide: to the
[import rules](#import-rules), to the shape of a domain and to the tree below,
which names every package.

## The shape of a domain

```text
internal/<domain>/             package <domain>
├── doc.go
├── domain.go                  New(Deps) *Domain: the constructor
├── domain_*.go                further wiring
├── bind_*.go                  each serves one contract of an api from the core
├── metrics*.go                the registration of its instruments
├── api/                       what other domains may import
├── core/
│   ├── <area>/                rules and transactions, in an area named for what it owns
│   ├── model/                 types several areas share, where there are any
│   └── port/                  interfaces several areas share, where there are any
├── adapters/
│   ├── http/                  its partial of the API's strict server
│   ├── postgres/              its store and its migration stream
│   └── <provider>/            one per outside system, its fake beside it
└── <domain>test/              its test kit, where there is one
```

The root constructs and binds: a transaction, a permission check or an HTTP
answer there fails `TestUnitRulesStandInCore`, and so does a transaction in an
adapter. What decides nothing where it stands is listed with its reason in
`internal/layout/placement_test.go`.

### Known drift

`internal/layout/placement_test.go` also lists the rules that still stand
outside `core`; the list only shrinks:

- `access`: who may sign in, enter an account and hold a role is decided in
  the transactions of `adapters/postgres`, login policies included.
- `features`, `registry` and `stacks`: some changes open their transaction in
  `adapters/postgres`.
- `vcs`: the report of a failed job opens its transaction in the root.

## Annotated tree

`(Pn)` marks what the [plan](plan.md)'s phase n creates; everything else
exists. Names on one line share its description, and `{a,b}/` stands for `a/`
and `b/`.

```text
infraweave/
├── cmd/
│   ├── infraweave/                     one binary, one cobra file per process mode; excluded from coverage
│   │   ├── agent.go                    registers agent/cli: the launcher, the hidden runner and the
│   │   │                               Kubernetes worker controller; imports no internal/app
│   │   ├── main.go serve.go scheduler.go all.go
│   │   │                               the cobra root, which binds setting flags only, and the server's
│   │   │                               process modes
│   │   └── migrate.go secrets.go auth.go uninstall.go version.go mode.go
│   │                                   the commands that run once and exit
│   └── infraweavectl/                  main.go only: runs internal/ctl's command tree; a client, not a
│                                       process mode
├── api/                                specifications, the source of truth for every served API, and the
│   │                                   embeds of the bundles
│   ├── src/{api,worker,operator,registry}/
│   │                                   editable fragments: info.yaml, components-common.yaml,
│   │                                   paths-<family>.yaml
│   ├── proto/flows/app/v1/             the versioned App and Host gRPC services of Flows apps (P18d)
│   ├── api.openapi.yaml operator.openapi.yaml worker.openapi.yaml registry.openapi.yaml
│   │                                   the served documents; bundled by make bundle; committed; drift-checked
│   ├── oapi-server-<spec>.yaml oapi-client-<spec>.yaml
│   │                                   oapi-codegen's settings; oapi-overlay-api.yaml holds what only Go's
│   │                                   generator needs
│   ├── parity-baseline.deploy.json parity-baseline.flows.json
│   │                                   accepted parity gaps per reference
│   └── reference/
│       ├── spacelift/                  the Spacelift specification reference and its snapshots; generated
│       ├── spacelift-flows/            the Flows reference, its snapshots and the hand-written schemas.yaml
│       │                               for flow YAML; generated
│       └── provider-parity.yaml        Terraform provider renames, type changes and omissions (P24)
├── internal/
│   ├── access/                         organizations, accounts, members, sign-in, credentials, spaces and
│   │   │                               roles
│   │   ├── api/                        Authenticator, Authorizer, Spaces, Tokens, identity reads, events
│   │   ├── core/
│   │   │   ├── organization/ account/ space/
│   │   │   │                           the tenancy tree: organizations, their accounts, each account's spaces
│   │   │   ├── member/ user/ group/    people: members of an organization, managed users and groups of an
│   │   │   │                           account
│   │   │   ├── role/ binding/ authz/ holder/
│   │   │   │                           roles, who is bound to them where, the evaluator, and who holds a
│   │   │   │                           space
│   │   │   ├── authn/ session/ token/ apikey/
│   │   │   │                           credentials: the exchange, sessions, signed tokens and API keys
│   │   │   ├── sso/ linking/ mfa/ scim/
│   │   │   │                           identity providers, one person's linked identities, security keys,
│   │   │   │                           provisioning
│   │   │   ├── oauth/ loopback/ terraformlogin/
│   │   │   │                           the OAuth server for MCP clients, the CLI's browser login, Terraform's
│   │   │   │                           login.v1
│   │   │   ├── federation/             what relying parties read of an OIDC federation token
│   │   │   ├── breakglass/ operator/ orgadmin/
│   │   │   │                           the break-glass password, the operator API's and the organization
│   │   │   │                           admins' work
│   │   │   ├── chat/                   what a request from Slack or Teams may do
│   │   │   ├── settings/ reviewmeta/   account-wide settings; the review metadata runs reads
│   │   │   └── port/
│   │   └── adapters/{http,postgres,githuboauth,oidc,saml,scimserver}/
│   ├── agent/                          runs on customer hosts; links no domain and no server persistence
│   │   ├── cli/ config/                the cobra commands of the agent process modes, and the launcher's
│   │   │                               settings
│   │   ├── launcher/ client/ signedrun/ resources/
│   │   │                               the launcher's loop, its calls of the worker API, the check of an
│   │   │                               assignment's token, the host's use
│   │   ├── wire/ wire/management/      GENERATED clients of the worker API and of the account API operations
│   │   │                               the controller calls
│   │   ├── controller/                 reconciles the WorkerPool and Worker resources of Kubernetes
│   │   ├── executor/ executor/docker/ executor/kubernetes/
│   │   │                               the port to the runtime that runs a run, and its two drivers
│   │   ├── source/ workspace/ tools/ backend/
│   │   │                               a run's source, its workspace between containers, its tool binaries,
│   │   │                               its state backend
│   │   ├── bootstrap/ handoff/ phaseinputs/
│   │   │                               what reaches a run's container: a Pod's preparation stream, standard
│   │   │                               input, a phase's inputs
│   │   ├── runner/ exec/ vendors/ runlog/ modulesmanifest/
│   │   │                               the container's root process, a run's phases and hooks, each phase's
│   │   │                               commands, the masked log, the modules an initialization resolved
│   │   ├── initpolicy/ initcommand/    the worker's initialization policy, and the commands it may run in
│   │   │                               isolation
│   │   ├── cloudauth/ workeridentity/  cloud credentials assumed on the worker; the worker's own platform
│   │   │                               identity
│   │   ├── agenttest/
│   │   ├── vcsagent/                   long-polls /vcs-agent/v1 on serve (P19b)
│   │   ├── flowsagent/                 dials the Flows gateway on serve; docker, kubernetes and process
│   │   │                               executors (P18d)
│   │   └── cloudformation/ kubernetes/
│   │                                   the CloudFormation driver over the AWS SDK; the Kubernetes plan
│   │                                   document (P20)
│   ├── app/                            composition root: constructs the domains in the declared graph's
│   │   │                               order, binds the back edges, serves and schedules
│   │   ├── config/                     strict YAML (UnmarshalExact), flag > env > file; one Settings field
│   │   │                               per domain
│   │   └── domains.go router.go operations.go modes.go
│   │                                   the domains, the router, each operation's checks, and what each
│   │                                   process mode starts
│   ├── cloud/                          AWS, Azure and Google Cloud integrations and the credentials they give
│   │   │                               a run
│   │   ├── api/
│   │   ├── core/integration/
│   │   ├── adapters/{http,postgres,aws,azure,gcp,hostidentity,federationtest}/
│   │   └── adapters/aws/awsfake/ adapters/azure/entrafake/ adapters/gcp/gcpfake/ adapters/hostidentity/identityfake/
│   ├── configuration/                  contexts and config elements, attached to stacks and modules
│   │   ├── api/
│   │   ├── core/contexts/
│   │   └── adapters/{http,postgres}/
│   ├── ctl/                            infraweavectl's command tree over pkg/sdk only: profile, whoami,
│   │                                   version, api, operator and preview; the spacectl-shaped groups, flows
│   │                                   and mcp follow (P24b)
│   ├── devtools/                       libraries behind tools/; never linked into cmd/
│   │   ├── apiusage/                   which operations product code handles, and which response fields it
│   │   │                               never sets
│   │   ├── dataview/ docscheck/        tiers.md from the docs/data registers; the documentation's links,
│   │   │                               statuses and structure
│   │   ├── specref/ openapibundle/ stubgen/
│   │   │                               the API references, the fragment bundler, the 501 server's generator
│   │   ├── sigcheck/ pythonallowlist/ monitoringfiles/ workerchart/
│   │   │                               checks of signatures, Python, deploy/monitoring and the worker chart
│   │   ├── image/ image/cli/ image/runnerimage/
│   │   │                               infraweave-image: release images, and the runner images' catalogue
│   │   ├── gomoddownload/ jobtimings/ k8spin/ coverflush/ vendorsfixtures/
│   │   │                               what CI jobs and the dependency refresh run
│   │   └── lab/                        infraweave-lab: runs a capability profile on a hosting environment
│   │       ├── testinfrastructure/ localtestcontainers/ localdockerservices/ localk3scluster/
│   │       │                           the contract of provisioned test infrastructure, and the local kinds
│   │       ├── hostedvcsproviders/ hostedvcsproviders/{azuredevops,bitbucketcloud,bitbucketdatacenter,github,gitlab,hostedvcsproviderstest}/
│   │       │                           live version control providers
│   │       ├── hostedchatservices/ hostedchatservices/{slack,teams}/
│   │       │                           live chat services
│   │       ├── managedcloudplatform/ managedcloudplatform/{inputs,stages,runstate}/
│   │       │                           one infraweave on a cloud's managed services with worker clusters on
│   │       │                           all three
│   │       ├── managedcloudplatform/provider/ managedcloudplatform/provider/{aws,azure,gcp,fake,providertest}/
│   │       │                           what it needs from a cloud
│   │       ├── cloudresources/ bootstrap/ onboard/ publications/
│   │       │                           a cloud's standing resources, their one-time roots, the tenants a run
│   │       │                           signs in to, the artifacts it installs
│   │       ├── acceptancerun/ deployedserver/ perpackage/ mtimes/
│   │       │                           how a profile's tests run, against which server, and on Go's test
│   │       │                           cache
│   │       ├── testselection/ testselection/{graph,maps,repo}/ readmap/ misses/ drift/
│   │       │                           which tests a change selects, and the read map it uses
│   │       ├── baseline/ gocache/ fipsgate/ changed/ releasecheck/ revision/ status/ issue/ ci/
│   │       │                           what the workflows ask of it, and their rules
│   │       ├── journal/ evidence/ identifiers/ trace/
│   │       │                           a run's records, and what they must not hold
│   │       ├── reap/ reap/githubsources/
│   │       │                           destroys what a run left
│   │       ├── terraform/ kube/ command/ tunnel/ pki/ password/ ciidentity/ relyingparty/
│   │       │                           one Terraform stage, a cluster, a bounded command, a way in from the
│   │       │                           internet, a CA, password hashes, CI's identity, a relying-party root
│   │       └── app/ chat/ chat/front/ chat/workbench/
│   │                                   a maintainer's setup of the GitHub App, and checks of a chat service
│   │                                   by hand
│   ├── events/                         notifications and the audit trail: inbox, webhooks, streams, Slack and
│   │   │                               Teams
│   │   ├── api/
│   │   ├── core/
│   │   │   ├── routing/ rendering/ sending/ delivery/ usage/
│   │   │   │                           which policy rule a notification follows, its text, its dispatch,
│   │   │   │                           Commit checks' fan-out, worker usage
│   │   │   ├── inbox/ webhooks/ calling/ commenting/ streaming/
│   │   │   │                           the sinks: the account's inbox, HTTP endpoints, calls of them, pull
│   │   │   │                           request comments, open streams
│   │   │   ├── connecting/ joining/ posting/ chatting/ runmessage/
│   │   │   │                           chat: the Slack and the Teams connection, messages, requests made in a
│   │   │   │                           channel, a run's message
│   │   │   ├── trail/ shipping/ destinations/
│   │   │   │                           the audit trail: reading it, sending it to webhooks and to
│   │   │   │                           OpenTelemetry collectors
│   │   │   └── port/
│   │   └── adapters/{http,postgres,metrics,slack,teams}/
│   ├── features/                       the feature catalogue, tiers, grants and entitlements; the bottom of
│   │   │                               the domain graph
│   │   ├── api/
│   │   ├── core/{catalogue,entitlement}/
│   │   └── adapters/{http,postgres}/
│   ├── flows/                          Flows, belonging to the account, in its own PostgreSQL schema (P18c)
│   ├── gateway/                        HTTP surfaces that own no data and that no domain calls
│   │   ├── expressions/                checks, completes and evaluates expressions and policies over every
│   │   │                               domain's Surfaces()
│   │   └── console/                    the console's build, embedded; index.html fallback, cache headers, CSP
│   │                                   (P24c)
│   ├── iac/                            pure knowledge of the infrastructure-as-code tools, shared by server
│   │   │                               and agent
│   │   ├── {terraform,opentofu,terragrunt}/
│   │   │                               one vendor each: its settings, workflow and plan
│   │   ├── {pulumi,cloudformation,kubernetes}/
│   │   │                               (P20)
│   │   ├── ansible/                    (P20b)
│   │   ├── settings/ version/ workflow/ plan/ sanitize/ modulemetadata/
│   │   │                               what the vendors share
│   │   └── iactest/
│   ├── intelligence/                   AI integrations, Infra Assistant, Intent and MCP (P25)
│   ├── kernel/                         value types shared by domain APIs; parsing only, no I/O
│   │   ├── search/                     the generic search's predicates, order and cursor
│   │   └── vcsroutes/                  provider API route tables shared by vcs and agent/vcsagent (P19b)
│   ├── layout/                         the declared graph, and the tests that hold the repository to this
│   │                                   guide
│   ├── platform/                       infrastructure with no business rules
│   │   ├── sql/ sql/{migrate,notify,schema,search,integrity,sqltest}/ sql/search/searchtest/
│   │   │                               PostgreSQL: pools, streams, LISTEN, the platform's tables, generic
│   │   │                               search, orphan counts
│   │   ├── tx/                         tx.Do(ctx, db, opts, fn), Q, AfterCommit; the unit of work on the
│   │   │                               context
│   │   ├── outbox/ queue/ queue/queuetest/ cron/
│   │   │                               events in the caller's transaction, background jobs, schedules
│   │   ├── audit/ internalerror/ heartbeat/
│   │   │                               the audit write path, failures nobody waits for, which processes run
│   │   ├── objectstore/ objectstore/{s3,gcs,azureblob,fs,blobs,objectstoretest}/
│   │   │                               the logical stores, their drivers, and blobs consistent with
│   │   │                               PostgreSQL
│   │   ├── crypt/                      the keyring, envelope encryption and DeriveKey
│   │   ├── crypt/kek/ crypt/kek/{awskms,azurekv,gcpkms,vault,kektest}/
│   │   │                               what wraps the keyring's keys
│   │   ├── crypt/signer/ crypt/signer/{awskms,azurekv,gcpkms,vault,signertest}/
│   │   │                               what signs tokens
│   │   ├── seal/ mask/ private/        sealed formats, which hold no keys; secrets hidden in text; files only
│   │   │                               their owner reads
│   │   ├── expr/ rego/                 CEL expressions and templates; embedded OPA
│   │   ├── httpkit/
│   │   │   ├── problem/ strict/ page/  RFC 9457 problems, update semantics of strict handlers, cursors
│   │   │   ├── middleware/ middleware/{idempotency,ratelimit}/ serve/ moving/
│   │   │   │                           the listeners, their middleware, and deadlines that move with a
│   │   │   │                           transfer
│   │   │   ├── apisearch/ apidelta/ apihealth/
│   │   │   │                           API shapes several domains answer with
│   │   │   └── dispatch/               runs one REST operation in process as the caller, for flows and
│   │   │                               intelligence (P18d)
│   │   ├── egress/ outbound/ outbound/health/
│   │   │                               outgoing requests: refused addresses, records, each integration's
│   │   │                               health
│   │   ├── gen/{api,operator,worker}/  GENERATED strict servers, one package per spec
│   │   ├── buildinfo/ observe/ runnerimages/
│   │   │                               the version, logs, metrics and health, the runner images
│   │   └── testkit/repofiles/          how tests read repository files: Read, Open, FS and Walk, Root
│   ├── policies/                       policies, their attachments, inputs, combination, samples and
│   │   │                               simulation
│   │   ├── api/
│   │   ├── core/{policy,inputs,inputbuilder,combine,catalogue,sampling}/
│   │   ├── adapters/{http,postgres}/
│   │   └── policiestest/
│   ├── registry/                       modules, versions, test cases, providers and GPG keys
│   │   ├── api/
│   │   ├── core/{module,version,testcase,release,consumer,sharing,provider,gpg,port}/
│   │   └── adapters/{http,postgres,protocol}/ adapters/protocol/filetoken/
│   ├── resources/                      managed entities, scans and generic search (P22)
│   ├── runs/                           owns every table a run transition writes
│   │   ├── api/                        Creator, Scheduler, Reports, StateAccess, events
│   │   ├── core/
│   │   │   ├── machine/ lifecycle/     every transition as data, and the one place a run is created or moved
│   │   │   ├── trigger/ control/ approval/ review/ external/
│   │   │   │                           a caller's create, confirm, stop or approve; holds on external
│   │   │   │                           dependencies
│   │   │   ├── schedule/ timers/ dependencies/ references/
│   │   │   │                           the stack's queue, runs nobody moves, dependants and their outputs
│   │   │   ├── handover/ initialization/ runtimeconfig/ report/
│   │   │   │                           what a worker is given, and what it reports
│   │   │   ├── read/ changes/ logs/ traces/ diagnostics/ usage/ runfacts/
│   │   │   │                           what the API answers of runs, and what other domains read
│   │   │   └── policyinput/ policytrigger/ evidence/ surface/
│   │   │                               facts for policies, trigger policies, receipts and flags, expression
│   │   │                               variables
│   │   ├── adapters/{http,postgres,metrics}/
│   │   └── runstest/
│   ├── schedules/                      scheduled runs, tasks and deletes, and drift detection
│   │   ├── core/schedule/
│   │   └── adapters/{http,postgres}/
│   ├── stacks/                         stacks, their settings, hooks, labels, lock and dependencies
│   │   ├── api/
│   │   ├── core/{stack,dependency}/
│   │   └── adapters/{http,postgres}/
│   ├── state/                          Terraform state: workspaces, locks, versions, imports and retention
│   │   ├── api/
│   │   ├── core/{workspace,lock,version,imports,retention,signed,stackaudit,model,port}/
│   │   ├── adapters/{http,postgres}/
│   │   ├── adapters/backend/ adapters/urls/
│   │   │                               Terraform's http backend, and signed upload and download URLs
│   │   └── statetest/
│   ├── templates/                      blueprints, templates, versions and deployments (P21)
│   ├── vcs/                            version control: integrations, webhooks, what a push starts, feedback
│   │   ├── api/
│   │   ├── core/{integration,source,tags,lifecycle,intake,push,pullrequest,ignored,feedback,port}/ core/port/{sourcetest,webhooktest}/
│   │   ├── adapters/{http,postgres,observe}/
│   │   ├── adapters/{azuredevops,bitbucketcloud,bitbucketdc,github,gitlab,rawgit}/
│   │   │                               one per provider
│   │   ├── adapters/azuredevops/azuredevopsfake/ adapters/bitbucketcloud/bitbucketcloudfake/ adapters/bitbucketdc/bitbucketdcfake/
│   │   ├── adapters/github/githubfake/ adapters/gitlab/gitlabfake/
│   │   ├── adapters/{gitfetch,calllog,ratelimit,webhookauth,webhookcheck}/ adapters/calllog/calllogtest/
│   │   │                               what the providers share
│   │   ├── adapters/{gitmem,deliveryfake}/
│   │   │                               what their fakes share
│   │   ├── adapters/agentgateway/      the VCS agent's side of the server (P19b)
│   │   └── vcstest/labrepo/            the repositories of vcs-provider-integration
│   ├── vendors/                        the tool version catalogue, refreshed from the vendors' release
│   │   │                               indexes
│   │   ├── api/
│   │   ├── core/{catalogue,surface}/
│   │   └── adapters/{http,postgres,index}/ adapters/index/indextest/
│   └── workers/                        private worker pools, their workers and credentials
│       ├── api/
│       ├── core/{pool,worker,credential,images,sample}/
│       ├── adapters/{http,postgres}/
│       └── adapters/protocol/          the worker API
├── pkg/
│   ├── client/{api,operator}/          GENERATED clients, wrapped by pkg/sdk
│   ├── sdk/                            token exchange, idempotency keys, retries, iterators, typed problem
│   │                                   errors; every Go client uses it
│   └── flows/{app/v1,appsdk}/          GENERATED App and Host gRPC stubs, the one pkg/ package the agent
│                                       imports; the Go SDK for Flows apps (P18d)
├── test/
│   ├── acceptance/                     godog features, steps and the harness; ubuntu only
│   │   ├── features/                   <area>/<topic>.feature, tagged with dependencies and @op:<operationId>
│   │   ├── internal/harness/           runs the gherkin feature scenarios and places them by
│   │   │                               test/lab/capabilityprofile
│   │   └── internal/steps/{api,auth,authz,cli,cloud,configuration,events,expressions,organization,platform,policies,registry,runs,selftest,stacks,state,tiers,vcs,vendors,workers}/
│   │                                   one package per area; Register adds its steps to every scenario
│   ├── deps/                           starts the Docker dependencies of every TestAcc test; images.go pins
│   │                                   each by digest
│   ├── lab/                            what the acceptance harness and infraweave-lab share
│   │   ├── hosting-environments/       <hosting-environment>/<capability-profile>.yaml and gherkin-
│   │   │                               placement.yaml, the one definition of what runs where
│   │   ├── capabilityprofile/ deployment/ spacekinds/ tenant/ releases/
│   │   │                               the reader of it, the deployment manifest, a server's space guards,
│   │   │                               its first account, release indexes
│   │   └── githubapp/ vcslive/ chatlive/ chatlive/msgraph/
│   │                                   the reach into a live GitHub App, version control provider and chat
│   │                                   service
│   ├── bannedcalls/                    a module of its own that breaks each of the linter's bans on calls;
│   │                                   make lint-fixtures
│   ├── buildinputs/ instruments/       Go's test cache keyed on a built program; the metrics each process
│   │                                   serves
│   ├── githubapi/ slackapi/ teamsapi/  an authenticated GitHub client; fakes of Slack and of Teams
│   ├── specref/ openapibundle/ planfixtures/
│   │                                   generators that tools/ and the acceptance suite share
│   ├── fixtures/                       captures/<behavior>/, policy inputs Spacelift evaluated, vendor
│   │                                   documents, runner images
│   └── terraform/                      the roots infraweave-lab applies: cloud/, local-docker-services/ and
│                                       hosted-vcs-providers/<provider>/
├── web/console/                        the console: React and TypeScript, built by Vite (P24c)
├── tools/                              thin mains over internal/devtools; excluded from coverage
│   ├── {dataview,gomoddownload,infraweave-coverflush,infraweave-image,infraweave-lab,jobtimings,k8spin}/
│   └── {openapi-bundle,planfixtures,sigcheck,specref,stubgen,vendorsfixtures,workerchart}/
├── deploy/                             packaging and reference deployments
│   ├── docker-bake.hcl images/ infraweave-image/
│   │                                   every image, built through tools/infraweave-image
│   ├── helm/infraweave-workers/        chart for the worker controller and its launchers
│   ├── monitoring/                     Grafana dashboard, Prometheus alert rules and OpenTelemetry Collector
│   │                                   configuration
│   ├── terraform/modules/ terraform/examples/
│   │                                   aws, azure and gcp
│   └── compose/compose.yaml helm/infraweave/ check.sh
│                                       one infraweave on Docker, the server's chart, and static checks of
│                                       every deployment root (P27)
├── docs/                               research, decisions, architecture options, the implementation plan
├── Makefile                            every gate target; generate writes what "Generated code" lists
├── .golangci.yml                       the only linter
├── .testcoverage.yml                   95% total, 90% per package; generated paths excluded
└── go.mod                              one module, full patch Go version
```

The Terraform and OpenTofu provider's source lives in its own repository,
`weaveplatform/terraform-provider-infraweave`, and imports `pkg/sdk` at a
pinned version of this module
([0001](../research/decisions/0001-rest-first-spacelift-surface.md)). This
repository holds its parity oracle
(`api/reference/spacelift/terraform-schema.json`), its mapping file
(`api/reference/provider-parity.yaml`) and its acceptance configurations
under `test/terraform/`; where the provider's checks run is one of the
plan's [open items](plan.md#open-items). First-party Flows apps are OCI
images of their own, one per app version, built on `pkg/flows/appsdk` and
listed in infraweave's first-party app registry
([0020](../research/decisions/0020-reference-deployments-and-packaging.md)).

Python remains only in `deploy/images/runner-ansible/**` and
`deploy/images/tests/pulumi.py`, which run inside an image;
`internal/devtools/pythonallowlist` fails on any other Python file and on
any line outside its allowlist that starts Python or pip.

## Package names in the decision records

Decisions 0005 to 0024 name packages by responsibility. Decision 0004 places
them; read a record's package name through this table.

| Named in a record | Place in this layout |
|---|---|
| `internal/store`, `internal/store/migrations` | `internal/platform/sql`, `internal/platform/sql/migrate`; each domain's SQL files under its `adapters/postgres/migrations` |
| `internal/store/storetest` | `internal/platform/sql/sqltest` plus each domain's `adapters/postgres` tests |
| `internal/queue`, `internal/queue/queuetest`, `internal/cron` | `internal/platform/queue`, `internal/platform/queue/queuetest`, `internal/platform/cron` |
| `internal/objectstore`, `internal/objectstore/objectstoretest` | `internal/platform/objectstore`, `internal/platform/objectstore/objectstoretest` |
| `internal/secrets` | `internal/platform/crypt` |
| `internal/secrets/mask` | `internal/platform/mask` |
| `internal/policy`, `internal/policy/input`, `internal/policy/combine.go` | `internal/platform/rego` for the engine; `internal/policies` for types, inputs, combination and sampling; `internal/runs` for transition receipts/flags |
| `internal/run`, `internal/workerapi` | `internal/runs`; `internal/workers` (the `/worker/v1` adapter) |
| `internal/vcs/<provider>`, `internal/vcs/agent` | `internal/vcs/adapters/<provider>`; `internal/agent/vcsagent`, with route tables in `internal/kernel/vcsroutes` |
| `internal/authn`, `internal/authz` | `internal/access` |
| `internal/authz/actions.yaml`, `internal/authz/actions.gen.go` | `internal/access/api`, because callers name an action when they call the authorizer |
| `internal/statebackend`, `internal/registry` | `internal/state`, `internal/registry` |
| `internal/events`, `internal/audit` | `internal/events` for the sinks; the envelope, the kind registry and the outbox in `internal/platform/outbox`, the audit write in `internal/platform/audit` |
| `internal/expr` | `internal/platform/expr`; the editor endpoints in `internal/gateway/expressions` |
| `internal/flows`, `internal/flows/agent` | `internal/flows`, `internal/agent/flowsagent` |
| `internal/ai`, `internal/ai/tools`, `internal/intent` | `internal/intelligence` |
| `internal/features` | `internal/features`: the domain at the bottom of the domain graph that holds the catalogue, tiers, grants and entitlement |
| `internal/problem`, `internal/buildinfo`, `internal/telemetry`, `internal/clock` | `internal/platform/httpkit/problem`, `internal/platform/buildinfo`, `internal/platform/observe`; a clock is a `func() time.Time` in `Deps` |

A package no row names joins `internal/platform` when it holds no business
rule, and the domain that owns its rule otherwise.

## Code placement

| Code | Place | Rule |
|---|---|---|
| A business domain | `internal/<domain>/` | One directory per domain in the tree above; a new domain takes the [shape](#the-shape-of-a-domain) every domain has |
| What other domains call | `internal/<domain>/api/` | Interfaces, input and output types and events only; imports `internal/kernel`, `internal/platform/outbox` and the standard library |
| Domain wiring | `internal/<domain>/`: `domain.go`, `domain_*.go`, `bind_*.go`, `metrics*.go` | `New(Deps) *Domain`, what the domain hands others, the back edges it takes, and an alias of its strict partial named after the domain (`StacksAPI`); it constructs and binds, and holds no rule; only `internal/app` and `cmd/` import it |
| Domain logic | `internal/<domain>/core/<area>/` | Rules and transactions, always in an area named for what it owns; core never imports adapters |
| Types several areas share | `internal/<domain>/core/model/`, `internal/<domain>/core/port/` | Only where several areas share them; an area otherwise declares the interfaces it needs itself |
| Rules with no I/O | a package of their own inside the owning domain | The run transition table, priority levels, policy combination and version numbering are tested as tables |
| HTTP handlers | `internal/<domain>/adapters/http` (package `<domain>http`) | A strict-server partial for the domain's operations; hand-written chi routes for protocols that are not the REST API |
| SQL | `internal/<domain>/adapters/postgres` | The domain's store and its `migrations/` stream; foreign keys stay within the domain or point at the platform's tables, and another domain's ID is a plain column protected by a hold and a guard ([0004](../research/decisions/0004-repository-architecture.md)) |
| Provider shapes | one package per provider inside the owning domain | Its fake sits beside it. Each VCS provider's webhook and API shapes stay in `vcs/adapters/<provider>` behind one normalised event |
| Infrastructure | `internal/platform/...` | Anything with no business rule: SQL, unit of work, outbox and event envelope, queue, cron, object storage, encryption and sealed formats, the expression engine, HTTP kit, OPA runtime, generated servers, observability |
| Value types across domain APIs | `internal/kernel/...` | Parsing only, no I/O |
| IaC vendor knowledge | `internal/iac/<vendor>` | Pure; the server validates and parses with it, the agent runs commands with it |
| Code that runs on a customer host | `internal/agent/...` | Never a domain, SQL, the queue, object storage credentials or the keyring |
| A surface that owns no data | `internal/gateway/<surface>` | Served over what `internal/app` hands it; no domain calls it |
| Wiring and process modes | `internal/app/...` | The only place that sees every domain; back edges are bound after construction |
| Entry points | `cmd/infraweave`, `cmd/infraweavectl` | Thin cobra shims; logic belongs in `internal/`, for the CLI `internal/ctl` over `pkg/sdk` |
| Developer commands | `tools/<name>` over `internal/devtools/<name>` | `internal/devtools` is imported only by `tools/` and its own tests |
| Public Go API | `pkg/client/<spec>`, `pkg/sdk`, `pkg/flows/appsdk` | Generated clients, the SDK over them, and the Flows app SDK; nothing under `pkg/` imports `internal/` |
| The console | `web/console/` | TypeScript only; it calls the served REST API through its generated client and nothing else |

Further rules:

- **Consistency draws the boundary.** The `runs` domain owns every table a run
  transition writes, including the stack's run lock and run state, and commits
  a transition in one transaction. The transition also writes the stack's
  state projection through `stacksapi`, so a stack list filters, sorts and
  counts by run state from `stacks`' own table.
- **No foreign keys between domains.** A domain holds another's row through
  its `api/` (`Hold`, `FOR KEY SHARE` in the caller's transaction), guards
  its own rows' deletes and moves with the guards other domains register,
  and purges its rows of a deleted account or organization when it
  consumes `access`' `account.deleted` event
  ([0004](../research/decisions/0004-repository-architecture.md#repository-shape-a-modular-monolith)).
- **Cross-domain effects.** Queries, authorisation and policy decisions are
  synchronous calls on `api/` interfaces. Consequences are events appended to
  the outbox in the producer's transaction. `policies` owns the input
  contracts and imports none of its callers.
- **Every package has a `doc.go`.** Each Go package under `internal/` and
  `pkg/`, generated ones included, has a `doc.go` that holds its package
  comment: what the package is and does, then an `# Input and output`
  section (the network, files, processes, environment, clock and logs it
  touches, or none) and a `# Dependencies` section (what it imports and who
  may import it). docscheck fails a package without one.
- **No `vendor` path element.** The go command treats a directory named
  `vendor` as vendored code, so IaC vendor code lives under `internal/iac` and
  `internal/agent/vendors`, and the catalogue domain is `internal/vendors`.
- **Hand-written protocols.** VCS webhooks, the Terraform `http` state backend,
  service discovery, `modules.v1`, `providers.v1`, `login.v1`, the Flows
  agent gateway and the MCP surfaces are chi routes the owning domain
  contributes through `Routes`.
- **One operation, one owner.** `internal/app/router.go` composes the strict
  server by embedding each domain's partial at depth one and
  `UnimplementedStrict` at depth two. Each partial is embedded under its
  domain's alias, since an embedded field takes its type's name, and the
  assertion `var _ api.StrictServerInterface = apiServer{}` makes an
  operation two domains implement fail to compile.
- **The agent process modes import `internal/agent` only.** `cmd/infraweave/agent.go`
  is the one place the agent path meets the rest of the binary.

## Naming

- **Domains** are plural nouns as in the tree (`stacks`, `runs`,
  `policies`), except where the domain is a mass noun (`access`, `state`,
  `configuration`, `registry`, `intelligence`). A domain's root package has
  its name, and `internal/app` imports it under an alias (`stacksdomain`,
  `runsdomain`), as a variable there has the plain name.
- **Provider and vendor packages** use the product name in lower case without
  separators: `github`, `gitlab`, `bitbucketcloud`, `bitbucketdc`,
  `azuredevops`, `opentofu`, `cloudformation`.
- **Generated Go files** end in `.gen.go`, so lint and coverage exclusions
  match them; generated directories are `internal/platform/gen/<spec>`,
  `internal/agent/wire` and `pkg/client/<spec>`.
- **Spec fragments** are `api/src/<spec>/paths-<family>.yaml`, one per family,
  created with `make scaffold TAG=<reference tag> FAMILY=<family>`; shared
  schemas stay in `components-common.yaml`. An `operationId` keeps the
  reference's name, so the parity check matches it.
- **Migrations** are `NNNNN_snake_case.sql`, five digits, gap-free within a
  domain's stream, under `internal/<domain>/adapters/postgres/migrations/`
  ([0005](../research/decisions/0005-persistence-postgresql.md#migrations)).
  Migrations are forward only; a file that must run outside a transaction
  starts with `-- infraweave:no-transaction`.
- **Fakes** end in `fake` and **test kits** in `test`. A fake of an external HTTP
  API is `<client>fake` beside the client, built on a chi router with
  selectable fault modes; a domain's own test kit is `<domain>test`.

## Tests and fixtures

From [decision 0016](../research/decisions/0016-testing-and-acceptance.md) and
option 5's
[tests and enforcement](../research/architecture-options/5-modular-monolith.md#tests-and-enforcement).

| Kind | Name | Location | Runs on |
|---|---|---|---|
| Unit | `TestUnit<Name>` | beside the code in `_test.go`; `core/` packages use fakes of other domains' `api` | ubuntu, macOS, Windows |
| Store | `TestAcc<Name>` | `internal/<domain>/adapters/postgres/*_test.go` through `internal/platform/sql/sqltest` | ubuntu |
| Domain | `TestAcc<Name>` | `internal/<domain>/domain_test.go`: the domain on `sqltest` with fake `api` dependencies | ubuntu |
| Contract tests | `TestAcc` (local disk `TestUnit`) | `internal/platform/queue/queuetest`, `internal/platform/objectstore/objectstoretest`, `internal/iac/iactest`, `internal/agent/agenttest` | ubuntu; local disk everywhere |
| Machine | `TestUnit<Name>` | `internal/runs/core/machine`: every transition row and every illegal pair | all three |
| Policy corpus | `TestUnitPolicyLibrary` | `internal/policies/core/combine` and `internal/platform/rego` over the example library | all three |
| Acceptance | `TestAccFeatures` | `test/acceptance/features/<area>/<topic>.feature`, godog `Strict: true` | ubuntu |
| Captures | `TestAccCaptures`, `TestUnitCaptureRedaction` | `test/fixtures/captures/<behavior>/` | ubuntu; redaction everywhere |
| Provider | `TestAccProvider` | `test/terraform/<resource>/` | ubuntu |
| CLI | `TestAccFeatures` | `test/acceptance/features/cli/<area>.feature`, one per row of report 06 section 8 | ubuntu |
| Live object store | `TestE2E<Driver>Cloud` (`TestE2ES3Cloud`, `TestE2EGCSCloud`, `TestE2EAzureBlobCloud`) | beside the driver in `internal/platform/objectstore/{s3,gcs,azureblob}` | ubuntu, against a real cloud's bucket: `infraweave-lab run --hosting-environment <cloud> --capability-profile object-storage-drivers` in `cloud-hosting-environments.yml`, weekly when its inputs changed |
| Live keys and signers | `TestE2E<Driver>Live` | beside the driver in `internal/platform/crypt/kek/{gcpkms,azurekv}` and `internal/platform/crypt/signer/{awskms,azurekv,gcpkms}` | ubuntu, against a real cloud's key service, run by a maintainer; no CI workflow runs them |
| Version control provider source contract | `TestE2E<Provider>SourceContract` | `source_contract_test.go` beside each adapter in `internal/vcs/adapters/<provider>` | ubuntu, as the first step of `infraweave-lab run --hosting-environment local-machine --capability-profile vcs-provider-integration --version-control-provider <provider>`, which `vcs-provider-integration.yml` runs |
| Deployed acceptance | `TestE2EFeatures` | `test/acceptance`, over the feature files of `test/acceptance/features` | ubuntu, in every capability profile whose provisioned test infrastructure is not `local-testcontainers`; it fails when the deployment manifest is missing |
| Console unit | Vitest | beside the code in `web/console/` | ubuntu |
| Console journeys | Playwright | `web/console/e2e/`, against a real `infraweave all` | ubuntu |

- **Test dependency kind by name.** The test dependency kind is what a go test
  function needs in order to run, carried by its name prefix, so it belongs to
  the function, not the package: `TestUnit` needs nothing outside the test
  process, `TestAcc` needs only Docker on the machine, and `TestE2E` needs
  provisioned or live infrastructure and fails, never skips, when a
  prerequisite is missing. A top-level `Test` function with none of the three
  prefixes fails `TestUnitRepositoryTestNames`.
- **Feature files** are named `<area>/<topic>.feature`, where `<area>` is the
  domain or concern (`runs/terraform.feature`, `events/webhooks.feature`,
  `authz/spaces.feature`). A gherkin feature scenario carries dependency tags
  (`@postgres`, `@objectstore`, `@vault`, `@terraform`, `@tofu`, `@oidc`,
  `@vcs`, `@vcs-provider-integration`, `@chat-service-integration`, `@ai`,
  `@kubernetes`, `@flows-agent`),
  one `@op:<operationId>` tag per
  operation it exercises, and `@case:success`, `@case:denial` or
  `@case:failure` for the kind of path it proves; one for a Terraform
  provider also carries `@provider:<capability record id>`.
- **Capture fixtures** hold `meta.yaml`, `request.graphql`, `response.json` and
  `expect.yaml` per capture
  ([0016](../research/decisions/0016-testing-and-acceptance.md#capture-fixtures)).
- **Package fixtures** stay in `testdata/` beside the package.
- **Time** comes from the clock a test passes in `Deps`; code that
  waits is tested under `testing/synctest`.

## Import rules

`internal/layout/imports_test.go` judges every import in the repository,
tests included, by a list of rules. The first rule that applies decides, and
`TestUnitImportRules` holds each to an import it allows and one it refuses.

| Importer | May import |
|---|---|
| a domain's `api` | the standard library, `kernel` and `platform/outbox` |
| a domain's `core` | its own `api` and `core`, `kernel`, `platform`, and the `api` packages its row of the [declared graph](#declared-graph) names; never its adapters |
| the rest of a domain | the same, and its own adapters |
| `gateway` | `gateway`, `kernel` and `platform` |
| `platform` | `platform`, `kernel` and `iac` |
| `iac` | `iac` and `kernel`; no database driver, as the agent links all of it |
| `kernel` | `kernel` |
| `agent` and `cmd/infraweave/agent.go` | `agent`, `iac`, `kernel`, and of `platform` only `buildinfo`, `observe`, `rego`, `runnerimages`, `httpkit/serve`, `seal`, `expr` and `mask`; no database driver |
| `ctl` and `cmd/infraweavectl` | `ctl`, `pkg/sdk`, `platform/buildinfo` and `platform/private` |
| `pkg` | `pkg` |
| `app` | any domain's root and `api`, `gateway`, `kernel`, `platform`, `iac` and `pkg` |

| Imported | By |
|---|---|
| a domain's root | `internal/app`, `cmd` and the domain's own test kit |
| a domain's fakes and test kits | that domain; the tests of `internal/app`; `test/` and `internal/devtools`; the four cloud fakes also by the tests of `agent/cloudauth` and `agent/workeridentity` |
| anything else below a domain | that domain alone |
| `app` | `cmd` and `internal/devtools/lab` |
| `devtools` | `devtools`, `tools` and the tests of `api/` |
| `test/` and `platform/testkit` | tests, fakes, test kits and developer tools |
| `test/acceptance` | itself; an area's steps only by its root, as areas share a scenario through `harness.World` alone |
| Microsoft's Graph SDK | `test/lab/chatlive/msgraph`, as all that links it takes a minute longer to build |

Of the packages under `test/`, `specref` and `openapibundle` import nothing of
the product, `lab` only `platform/testkit` and, for owner-only files,
`platform/private`, and `deps` never `lab`. infraweave-lab imports of `test/`
only `buildinputs`, `deps`, `lab`, `slackapi` and `teamsapi`. The exceptions to
these rules stand in `imports_test.go`, each with its reason, and one that no
import uses fails.

`.golangci.yml` bans calls rather than imports: `time.Sleep`, direct file reads
and changes of directory in test code. `make lint-fixtures` proves each ban
fires, on the module in `test/bannedcalls`.

### Declared graph

`internal/layout/graph.go` declares which domain may import whose `api`
([0004](../research/decisions/0004-repository-architecture.md)). Each domain
imports only domains above it in this table, so the graph is acyclic, and the
migration streams run in the table's order. A domain's tables reference no
other domain's: `TestAccSchemaDependencies` holds the schema to the same graph.
`internal/app/domains.go` constructs the domains in that order too, except
that `cloud` comes after `state`. A back edge is a call to a domain
constructed later, bound after construction; it adds no import.

| Domain | Imports the `api` of | Is handed, after construction |
|---|---|---|
| `features` | none | |
| `access` | features, and `iac` | login policies by `policies`; run access and usage by `runs` |
| `workers` | features, access | scheduling, reports, liveness, signals and queues by `runs`; the users of a pool by `stacks`; the spaces of stacks and modules by `stacks` and `registry`; notification counts by `events` |
| `vendors` | features, access, and `iac` | |
| `stacks` | features, access, vendors, workers, and `iac` | its configuration by `configuration`; its policies by `policies`; its status and its destroy run by `runs`; managed state and rollbacks by `state`; attachments and credentials by `cloud`; the versions, IDs, stars and pool use of modules by `registry`; sources, integrations, tags and pull requests by `vcs`; schedules by `schedules`; webhooks, integrations and notification counts by `events` |
| `configuration` | features, access, stacks, and `iac` | a module's attachments by `registry` |
| `policies` | features, access, stacks | a module's attachments by `registry`; notification counts by `events` |
| `cloud` | features, access, stacks, workers | a module's attachments by `registry`; notification counts by `events` |
| `runs` | features, access, stacks, configuration, cloud, policies, workers, vendors, and `iac` | state versions by `state`; credentials by `cloud`; a module's runs, owners, releases and test and parse hooks by `registry`; sources by `vcs`; drift hooks by `schedules` |
| `state` | features, access, stacks, runs | |
| `registry` | features, access, workers, stacks, configuration, policies, runs, cloud, and `iac` | sources, integrations, tags and pull requests by `vcs`; webhooks and integrations by `events` |
| `vcs` | features, access, stacks, configuration, workers, runs, registry, policies | |
| `schedules` | features, access, stacks, runs | |
| `events` | features, access, workers, stacks, runs, vcs, policies, registry | |

A domain also registers guards with the owners of what it holds: with `access`
for spaces, `stacks` for stacks, `workers` for pools and `registry` for modules.
The owner asks them before it deletes or moves the row.

The domains to come import: `templates` features, access, stacks and runs;
`resources` the same with state and workers; `intelligence` features, access,
workers, stacks, policies, runs and cloud; `flows` features, access, stacks,
runs and templates. `gateway/expressions` imports no domain: `internal/app`
hands it every domain's `Surfaces()`.

Intent operations and scan runs reach worker pools through `runsapi`, so
workers claim every job through one path. Each domain's `features` edge is
how it checks a limit or a feature; `access` supplies the authorizer, spaces
and tokens every domain uses.

## Generated code

Generated files are committed and drift-checked; nobody edits them by hand.

| Output | Source | Regenerate | Verify |
|---|---|---|---|
| `api/<spec>.openapi.yaml` | `api/src/<spec>/*.yaml` | `make bundle` (part of `make generate`) | `make verify-generate` |
| `api/src/api/paths-<family>.yaml` (first draft) | a reference tag, Deploy or Flows | `make scaffold [PRODUCT=flows] TAG=<tag> FAMILY=<family>`, then edited by hand | reviewed; the bundle is verified |
| `internal/platform/gen/<spec>/server.gen.go` | the bundle, `api/oapi-server-<spec>.yaml` | `make generate` | `make verify-generate` |
| `internal/platform/gen/<spec>/unimplemented.gen.go` | the generated server | `make generate` (stubgen) | `make verify-generate` |
| `pkg/client/<spec>`, `internal/agent/wire` | the bundle, `api/oapi-client-<spec>.yaml` | `make generate` | `make verify-generate` |
| `web/console/src/api/` | the served bundles, through orval | `make generate` (needs the pinned Node.js) | `make verify-generate` |
| The `App` and `Host` stubs | `api/proto/flows/app/v1/` | `make generate` | `make verify-generate`; `buf breaking` against the last release |
| `api/reference/spacelift/spacelift.openapi.yaml`, `coverage.md` | the snapshots and `rest-mapping.yaml` | `make reference` | `make verify-reference` |
| `api/reference/spacelift/` snapshots and `sources.lock.yaml` | upstream at the pinned versions | `make reference-fetch` (network) | `openapi-spec-update.yml` |
| `api/reference/spacelift-flows/flows.openapi.yaml`, `coverage.md` | the provider structs, flowctl's `src/api.ts`, `schemas.yaml` and `rest-mapping.yaml` | `make reference` | `make verify-reference` |
| `api/reference/spacelift-flows/` snapshots and `sources.lock.yaml` | upstream at the pinned versions | `make reference-fetch` (network) | `openapi-spec-update.yml` |
| `docs/data/flows-sdk-inventory.json` | the pinned `@slflows/sdk` `index.d.ts`, identifiers only | `make reference-inventory` | `make verify-reference` |
| [`docs/data/graphql-inventory.json`](../data/graphql-inventory.json), [`docs/research/reference/29-data-model-inventory.md`](../research/reference/29-data-model-inventory.md) | the introspection snapshot | `make reference-inventory` | `make verify-reference` |
| `internal/features/core/catalogue/catalogue.gen.go` | [`docs/data/features.json`](../data/features.json), with the `tier-feature:` records of [`capabilities.json`](../data/capabilities.json) | `make generate` | `make verify-generate` ([0021](../research/decisions/0021-capability-scope-and-supersession.md#the-feature-catalogue-pd-05)) |
| [`docs/implementation/tiers.md`](tiers.md) | `docs/data/features.json` and `capabilities.json` | `make generate` (dataview) | `make verify-generate`; `TestUnitCommittedView` |
| `internal/access/api/actions.gen.go` | the `Action` enum of the introspection snapshot | `specref` | `make verify-reference` ([0007](../research/decisions/0007-authorization-spaces-and-roles.md)) |
| `api/reference/provider-parity.yaml` | hand-maintained mapping (P24) | none | `specref provider-parity` |

`make bundle` merges each spec's fragments, `info.yaml` with the document head
and `components-*.yaml` and `paths-<family>.yaml` with only `paths` and
`components`, and fails when any of these happens:

- `info.yaml` is missing, or holds keys other than its own;
- a fragment holds anything besides `paths` and `components`;
- a path, `operationId` or component is defined twice, and the error names both files;
- a fragment uses a schema keyword that only OpenAPI 3.0 has, such as `nullable`;
- an operation describes no responses;
- the result is not valid OpenAPI 3.1.0.

One generated `StrictServerInterface` spans many domains. `internal/app`
composes it by embedding, and each domain's root package re-exports its
partial under its domain's name (`StacksAPI`), because `internal/app` cannot import the domain's
`adapters/http` package
([generated code](../research/architecture-options/5-modular-monolith.md#generated-code)).

## Policy ownership

`platform/rego` is below domains and can be imported by the agent. The
`policies` domain owns policy data, inputs, combination and tooling; runs owns
its receipt/flag migrations. Policy construction follows configuration and
precedes runs. Runs/VCS import policiesapi; access owns its LoginEvaluator
interface and app injects policies' implementation after both are built.
No caller becomes a policies import to enable a read projection or a callback.
The declared graph enforces the same directions. Expressions
serves the check endpoint through `policies.Surfaces()` without importing policy
internals. The shared `iac/sanitize` package sits below agent and policies.
