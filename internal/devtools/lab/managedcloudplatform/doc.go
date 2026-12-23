// Package managedcloudplatform is the managed cloud platform: a run that
// hosts the platform in a cloud, its worker pools in every cloud, and
// onboards it through the runner's one Dex.
//
// New returns the platform infraweave-lab registers for
// managed-cloud-platform, from the run's Settings and the cloud
// providers; its run-state store is opened from Settings.RunState when a
// run first needs it. Up brings a run's deployment up after its Preflight
// passed: it reads every worker pool cloud's inputs and the release pins,
// writes the journal, every stage pending and mirrored to the run-state
// store, and keeps review.json beside it before anything is applied, then
// hosts, creates the run's sources repository, attaches every worker pool
// cloud and holds the running vCPUs to the bound with CheckRunning. Cancelling its context interrupts every
// Terraform command it started, and it returns the journal on every path
// that wrote one, so the caller's teardown reads back what was started.
//
// RunSuite runs a whole cloud hosting environment on one deployment: the
// capability profiles its managed cloud platform lists, or those the run
// selects, in file order, after one Preflight, Up and Attach, each in
// profiles/<name>/ through acceptancerun's Lab.Profile, its go test given
// the run's environment, whose LAB_GITHUB_APP_ID,
// LAB_GITHUB_APP_PRIVATE_KEY and LAB_GITHUB_ADMIN_TOKEN reach the sources
// repository the manifest names, and, when azure is a worker pool
// cloud, the azure provider's AZURE_FEDERATED_TOKEN_FILE, which a grant
// step signs in to Entra ID with; every worker pool cloud's credentials
// are renewed while the capability profiles run. Then one Down. Each capability profile reads the
// manifest under its own name, the shared one for the first and a copy in
// its directory for the others, so the acceptance harness runs each on
// its own target. After one on the deployed target, the Onboarder lists
// the spaces below the run space with the accountAdmin key, and any whose
// name starts acc-, a gherkin feature scenario's prefix, fails it.
// A capability profile starts only before the journal's expiry less its
// cleanup bound and is cancelled at that moment; one that fails keeps the
// deployment's diagnostics in its evidence, and beside its result
// RefusalsFile, the refusals of its clouds and providers without an
// identifier, and stops the later ones only
// when the health gate after it fails: Dex through the tunnel, the
// deployment's readiness within HealthReadyBound, and the running vCPUs,
// which are checked after every capability profile.
//
// With Settings.Coverage, preflight refuses a hosting cloud whose provider
// returns provider.ErrCoverageNotWired and a run without both -cover
// references of Settings.CoverImages; Up deploys those images in place of
// the server and worker controller images and passes CoverageVariable to
// every root that declares it; and after each capability profile's tests
// the provider flushes and fetches the server's coverage, each worker
// controller Pod is archived in turn through kubectl exec in its coverage
// sidecar, the next only once the controller restarted and its
// Deployment is Available again, and go tool covdata merge joins them
// into
// cover-<hosting-environment>-<capability-profile>. Coverage that cannot
// be collected fails that capability profile.
//
// With Settings.FIPS, which RunSuite sets from --fips, Up passes
// FIPSVariable as FIPSMode to the hosting and worker pool deployment
// roots, and after the capability profiles the server's start lines,
// through the provider's ServerLog, and each worker controller Pod's,
// through kubectl logs, are held to that mode and to the module the
// profiles' test binary recorded; FIPSFile lists them. Terraform, kubectl
// and the clouds' CLIs start without GOFIPS140 or GODEBUG's fips140
// (stages.WithoutFIPS).
//
// Controls proves all of it on the fake provider for each hosting
// environment with a managed cloud platform: the fixture roots in place
// of the cloud roots, applied by real Terraform into a fake cloud
// directory per worker pool cloud; a directory run-state store; the real
// runner services root with Dex behind a loopback tunnel; and onboarding,
// kubectl, each cluster's API, the GitHub API and gitlab.com's group API as
// loopback stand-ins.
// It requires, in order, a passing preflight that a leased App fails
// before anything is provisioned, an Up and Attach whose manifest
// verifies, a foreign journal refused before anything is destroyed, a
// failed Up whose teardown leaves nothing, a fresh process that resumes
// from the store alone and tears down, and a resource left under the
// owner's label that fails a further teardown, which names it, and a
// whole coverage run of the hosting environment's capability profiles,
// the first failing under a stand-in go test, that records it failed and
// the others passed, FederationProfile among them, which applies the
// fixture relying-party roots and proves its whole grid,
// records an empty leftovers.json for each on the deployed target,
// collects each one's coverage from the fake cloud and the kubectl
// stand-in, and tears down once. Whatever happens it tears
// down every deployment it brought up and writes controls.json.
//
// startIdentityProvider starts that Dex. The cloud deployment fetches its
// issuer's discovery document itself, so the issuer is the public URL of
// the run's quick tunnel, which is known only once the tunnel opens. It
// therefore starts a loopback front that answers 503, opens the tunnel to
// the front, proves with tunnel.Reach that it carries a request there,
// opening another up to TunnelAttempts when it does not, applies the runner's services root with Dex alone and that
// URL as Dex's issuer, points the front at Dex's HTTPS port, verified
// against the run's CA, and waits up to DiscoveryBound for the issuer's
// discovery document to name the issuer through the tunnel. The
// IdentityProvider it returns reads that document again on Healthy, since
// a tunnel that restarts has another URL and the deployment trusts one
// issuer, and Stop stops the tunnel and the front; the run's teardown
// destroys the services root.
//
// host brings up the hosting deployment and onboards it. It generates the
// run's credentials into secrets.json, hashing the break-glass password
// with PBKDF2 and the test user's with bcrypt in process, and adds every
// secret to the run's redactor; starts that Dex with the deployment's
// callback as its redirect URI; and journals the services root's issuer
// and status under the hosting environment. It applies the
// hosting-deployment root with the inputs' hosting object, the run's
// ownership, the pinned server image, the domain derived from the owner
// and the operator key's SHA-256, never a secret; holds the platform
// output to schema 1, the run's owner and hosting environment and a
// public URL that is exactly https:// and that domain; and journals it
// and the root's inventory. It then waits up to the readiness bound for
// the deployment's and Dex's discovery documents, reached as the internet
// reaches them, and onboards the run through the Onboarder, the onboard
// package unless replaced, with a private-workers grant of the capacity
// of every pool the run attaches, as the cloud inputs give it,
// journalling each partial record so a failed onboarding
// is offboarded, and publishes the onboarding evidence. Attach names the
// grant in the manifest's platform section and each cloud's kubeconfig in
// its workers entry. On a failure after Dex started, what it
// returns still carries Dex for the caller's teardown.
//
// sources applies the run-sources root, the private GitHub repository of
// the GitHub organization the run's gherkin feature scenarios push their
// source files to, once the hosting deployment is ready and before any worker pool cloud,
// with the run's ownership as its only variable and the organization's
// login and admin token, LAB_GITHUB_ORGANIZATION and
// LAB_GITHUB_ADMIN_TOKEN, in TF_VAR_organization and TF_VAR_token of that
// stage's environment alone, so neither reaches a variables file or
// another root. It holds the sources output to the organization and the
// name journal.SourcesRepository derives from the owner, and journals it
// and its inventory under the hosting environment.
//
// attachPools attaches every worker pool cloud of the hosting environment
// to the deployment, at most the bounds' parallelism at once; a cloud
// that fails stops alone. For each, provision applies the worker cluster
// root with the inputs' cluster object, the run's ownership, the cloud's
// provider and identifiers and, in create mode, the name derived from the
// owner; holds the cluster output to exactly its keys, schema 1 of kind
// worker-cluster, the run's owner, hosting environment and provider, the
// ID the provider derives from the name, an https origin, a PEM CA and
// owned exactly in create mode; and journals the cluster, without its CA,
// and its inventory. It then completes a TLS handshake with the cluster's
// API that the output's CA alone verifies, within ClusterReachBound, or
// fails with ErrUntrustedCluster and attaches nothing; writes the
// cluster's kubeconfig; and, when the inputs ask for a setup, server-side
// applies through kubectl the namespace, unless the inputs delegate it,
// labelled with the ownership labels, the management Secret holding the
// onboarded worker-pool controller key, and each pool's Secret: a Managed
// pool's P-256 key generated in process, or an Existing or Public pool's
// credentials from its private file. The setup is journalled as creating
// before its first object and created after its last. On a cloud that
// is a provider.PoolNodeWaiter it then waits, within PoolNodeBound, for a
// Ready node of the pool the deployment names. Last, it applies
// the worker pool deployment root with the inputs' deployment object, the
// cluster output as cluster_stage, the deployment's public URL as the
// server the controller dials, the release's module revision and
// artifacts, and each Managed pool's onboarded account and run space, and,
// when the three clouds' inputs complete it, the cloud's launcher
// variable, the launchers' identity; holds the hosting output to the run,
// the cluster stage, the release and the requested pools; reads the
// launcher_identity output, null exactly when no launcher was given and
// otherwise the provider, issuer, subject and AWS principal of the
// cloud's launchers; and journals the inventory and the hosting record.
//
// Attach builds the deployment manifest from the run and its journal: the
// services section the run's Dex-only services root reported, with Dex's
// issuer the journalled tunnel URL; one workers entry for each worker
// pool cloud of the capability profile, named by the cloud ID, from the
// journalled cluster and the hosting record provision keeps (namespace,
// its UID, the pool names and the launchers' identity, when they hold
// one); and the platform section with the
// onboarded organization, account and run space and the key files in the
// run directory's onboarding directory. It returns the manifest only once
// verifyManifest holds it to the journal: the journal's owner, one workers
// entry for each journalled cloud naming its cluster, the journalled
// public URL, and key files that exist and that only their owner can
// read, and the journalled sources repository as the sources section. The
// services section is the one this process started, so Attach fails in
// another process.
//
// federate applies, when the run selects FederationProfile, as an empty
// selection does, the credential-federation root of each run deploys
// into cloud Settings.RunDeploysIntoClouds narrows to, or of every one
// the capability profile's file declares, as a stage of that cloud once
// every worker pool cloud attached and CheckRunning passed. Every root
// takes the ownership, the deployment's public URL as issuer, the
// issuer's host and the account's slug as audience, and the run space;
// the target provider's provider.RelyingPartyRoot adds its identifier
// variables; aws adds the account slug, the server's principal, each
// attached pool's launcher principal and, when the inputs name them, the
// CI role's scope and the landing zone role; gcp adds what each attached
// pool's launchers present. It holds each relying_parties output to its
// cloud and journals it and the stage's inventory under the cloud, and
// the federation section under the hosting cloud. Attach writes them
// into the manifest's relyingParties and federation sections, which
// every capability profile's copy carries.
//
// After the FederationProfile's tests, federationEvidence reads the
// steps' admissions.json from the directory
// INFRAWEAVE_TEST_FEDERATION_EVIDENCE names, writes combinations.json,
// one record per combination of the run's grid, proven or missing, and
// fails the capability profile naming each missing one; then it waits up
// to AuditBound for each proven aws or gcp combination's audit record,
// printing each round how many are pending and ending early once only
// audit logs that cannot be read hold any, and writes audit.json, a
// combination still without one being audit pending, a note of the
// result that fails nothing. The principals the
// server creates for integrations are no stage's: the gherkin feature
// scenarios' After hooks delete the integrations, the product deletes
// their principals, and the reaper's principal sweep removes those of a
// run that died first, so teardown destroys none.
//
// VCSProfile runs no Go test of its own: each version control provider
// the run reaches, every one its file's version-control-provider
// dimension declares or the ones Settings.VersionControlProviders narrows
// to, runs in turn through VersionControlProviders, one phase of the
// profile's result named for the provider, every one even after another
// failed. Each provider's root is a stage of the run journalled under the
// provider's name, applied and destroyed through the run's engine with the
// provider's environment; the provider's own cleanup destroys it before the
// next provider starts, and a teardown destroys whatever one left before
// the workers and the hosting deployment. Its state stays on the local
// backend on every store, which keeps a copy, since the gherkin feature
// scenarios apply the root again from its data directory. Preflight
// refuses a provider the run reaches without its root, one that runs as a
// container on the runner and one lacking a variable, naming each.
//
// Verify checks a finished run in its directory without changing it, in
// order: acceptance.json is the journal's, each cloud's provider reports
// its worker cluster ready, and the deployment and Dex answer their
// discovery documents within ReadyBound. It writes verify.json and stops
// at the first control that fails with ErrControl.
//
// Down tears a run down from its directory, and DownWith with
// DownOptions: Resumed for a directory Resume rebuilt, which skips
// offboarding, and AbandonSetup, which destroys a cluster whose setup
// removal cannot be verified. Every wait shares one deadline, the
// journal's cleanup bound or the hosting environment's, and every
// provider's credentials are renewed until it ends. It refuses a
// journal of another owner, then every destroy unless every stage's
// variables and state name the journal's owner, before it mirrors the
// journal to RunState. It parks the App webhook of every app-hook-*.json
// lease journal in the run directory through the hosted github
// provider's Restore, so a gherkin feature scenario that died holding the lease leaves
// it parked, then destroys the stages of roles added after the four a
// run applies, the credential-federation and run-sources stages among
// them, last applied first; then each worker pool cloud's pool
// deployment; then the WorkerPools of each namespace the setup owns,
// deleted while their controller runs and awaited within ten minutes,
// each one's Terminating condition reported, a Helm release the pool
// deployment's destroy left named; then, side by side, for each worker
// pool cloud the setup, verified gone through kubectl, a WorkerPool still
// held losing its cleanup finalizer only once the hosting deployment is
// destroyed, as cleanup.json records, and the cluster, which is kept when the
// setup's removal cannot be verified and, on a cloud whose provider is a
// provider.NodePoolDrainer, goes only once the node pools of the clusters
// labelled with the owner are drained within the cluster stage's bound,
// before it reads the cloud back, and
// the offboarding and the hosting deployment's destroy; then it reads the
// hosting cloud back. The worker pool clouds go at most the bounds'
// parallelism at once, and each destroy within its role's sized bound or
// the time left. A stage pending without state, on a remote backend
// without its state object too, is never applied, and one whose state
// lists nothing is empty and is not destroyed. Every stage the journal
// names that a failure before it left without an outcome is then read
// back and recorded, kept when its state still holds resources, which
// fails its cloud naming the stage. A readback
// polls every ReadbackInterval until the owner search, an owned cluster
// and every unlabelled inventory entry are absent; an answer the cloud
// cannot give is unknown at once and never a pass, and inventory the run
// does not own is borrowed and never counted. What the run owns outside
// the clouds is read back through Externals, githubRepository unless
// replaced, together with the run's source repository by name; an entry
// of such a kind is seen present before its stage is destroyed, and an
// owned kind nothing reads fails the cleanup. Last it stops the
// identity provider this process started and removes the runner's
// services. Only a passed cleanup removes the private files and the run
// state. It always writes cleanup.json and fails with ErrCleanup when
// anything remains or cannot be read.
//
// Diagnostics retains a failed run's evidence in the run directory's evidence
// directory, redacted: the journal, review, manifest and cleanup record; each
// started stage's Terraform log and, once applied, its outputs; each worker
// pool cloud's Kubernetes diagnostics and a terminating namespace's
// blockers; the runner services' log and the tunnel session's result. Every
// piece goes through one redactor: the journal's identifiers, each cloud's
// required identifiers, the run's secrets and what derives from them, the
// environment's credentials and role, the providers' token files, the
// run-state role, and forms found by shape (e-mail addresses, tokens, URL
// credentials, subscription paths, account ARNs and project numbers). A name
// in neverPublished is refused. Each piece is tried whatever failed before it,
// and the errors are returned together.
//
// Preflight is the managed cloud platform's preflight: Review runs every
// check of a run before anything billable is applied and reports every
// problem at once, never skipping a cloud. It checks that the hosting
// environment's environment.yaml has a managed cloud platform and its
// cloud a provider; every root's committed versions.tf and
// .terraform.lock.hcl below Root; the Terraform release test/deps pins
// and each provider's tools on the PATH; the release pins; each worker
// pool cloud's inputs, then its credentials, then its vCPU quota against
// the bounds and, where its provider reads them, the quota of each node
// size's family, then its cluster, absent in create mode and ready in
// existing mode; the run state store; the DNS zone of the hosting cloud's
// inputs, delegated when every PublicNameServers resolver, a public
// DNS-over-HTTPS API, answers name servers for it; and every prerequisite outside the clouds the selected
// capability profiles require. A provider that cannot answer is a
// problem, never a pass. Preflight writes the review, redacted, as
// review.json, prints each problem and fails with ErrPreflight.
//
// CheckBounds holds what a run requests to its hosting environment's
// bounds: the TTL covers the provision, readiness and cleanup bounds and
// the CI job lasts at least the TTL, a timeout a workflow job must state;
// each cloud's declared vCPUs and pool capacity stay within theirs.
// Preflight records the request and its problems beside the bounds, and
// Concurrent, what every cloud hosting environment holds when they run at
// once, as the review's concurrentTotal, which never fails it. Deadline is
// when a run expires and the last moment a capability profile may start;
// CheckRunning fails with ErrBounds when the instances a run owns on a
// cloud run more vCPUs than the bound.
//
// The prerequisites are GitHubApp, the hosting environment's own GitHub
// App: set up, installed on the run's GitHub organization for every repository,
// and with its webhook parked, compared by the hosted github provider's
// Parked; and GitLabToken, the gitlab.com group's token. Neither ever
// parks a webhook: a leased one is a person's to park. ServerCloudTrust
// and LauncherCloudIdentity read the run's inputs: the hosting
// environment's server row, and each worker pool cloud's launcher
// variable, which fail naming every key the inputs lack and the
// workers-identity output that supplies it.
//
// # Input and output
//
// Below the run directory it writes tunnel/, the quick tunnel's session,
// and services/, the services root's run: its journal, which records
// Dex's issuer, its PKI, its Terraform stage, readiness.json and dex.json,
// Dex's client secret and the test user's bcrypt hash, each readable by
// its owner alone. The front listens on a free loopback port; discovery
// is read over HTTPS through the tunnel.
//
// host writes secrets.json, the run's credentials, and onboarding/, the
// key of each tenant onboarding mints, both readable by their owner
// alone, and the hosting stage below the run directory. It records the
// platform output, its inventory, the onboarding record, Dex's issuer and
// the services root's status in the run's journal, and reaches the
// deployment's public URL and Dex's issuer over HTTPS with the system's
// roots.
//
// attachPools writes each worker pool cloud's stages and
// <cloud>/kubeconfig.json, readable by its owner alone, below the run
// directory, and reads the onboarded controller key from onboarding/. It
// reaches each cluster's API over TLS and runs kubectl through Kube, each
// Secret on standard input alone, so no key reaches a command line, the
// journal or a file. It records each cloud's cluster, inventory, setup
// and hosting in the journal.
//
// Attach reads the modes of the key files in the run directory's
// onboarding directory; Verify reads deployment.json and acceptance.json, reaches each cloud
// through its provider, and reaches the deployment and Dex over HTTPS,
// then writes verify.json.
//
// Down reads the run's journal, secrets.json, each stage's directory and
// <cloud>/kubeconfig.json, which it writes from the cluster stage's output
// when missing, and writes cleanup.json: each cloud's stages, setup and
// readback, the platform's offboarding, the externals and the runner;
// and evidence/leftovers.json, the stacks, contexts and integrations offboarding
// found left by gherkin feature scenarios, which fail the cleanup. It
// records the setup's removal and the offboarding in the journal,
// mirrors the journal to RunState, reaches each cloud through its
// provider and the GitHub API with LAB_GITHUB_ORGANIZATION and
// LAB_GITHUB_ADMIN_TOKEN, and deletes the run's private files and
// RunState's run only once everything passed.
//
// Diagnostics reads the journal, review.json, acceptance.json, cleanup.json,
// each started stage's terraform.log and applied stage's state through
// terraform output, <cloud>/kubeconfig.json through kubectl, the services
// directory's log and tunnel/result.json, and writes only below evidence/:
// deployment.json, review.json, acceptance.json with each key file named by its
// base name, cleanup.json, <stage directory>/terraform.log and outputs.json,
// <cloud>-kubernetes-<phase>.log, <cloud>/namespace-blockers.txt,
// services/terraform.log and tunnel/result.json without its session ID, each
// readable by its owner alone. It never publishes secrets.json, dex.json,
// onboarding/, kubeconfig.json, variables.tfvars.json, saved plans, state, the
// S3 backend file or a token file.
//
// Up reads review.json, the private inputs files, worker-artifacts.json
// and HEAD, and writes the journal and every stage below the run
// directory, mirroring the journal, each stage's variables and review.json
// to the run-state store below runs/<owner>/.
//
// RunSuite writes, in the run directory, the shared acceptance.json,
// each capability profile's directory below profiles/ with its own
// coverage/, evidence/, result.json and, for all but the first,
// acceptance.json, evidence/<name>/leftovers.json for each one on the
// deployed target, profiles.json listing them, and
// the run's result.json with one phase per capability profile; for the
// FederationProfile, combinations.json and audit.json in its directory,
// beside the admissions.json its steps write; for VCSProfile, a directory for
// each provider below its own, with the provider's records; and whatever Up and Down
// write. A coverage run adds, below each capability
// profile's coverage/, server/<host>/ and workers-<cloud>/<pod>/, and
// beside profiles/ one cover-<hosting-environment>-<capability-profile>/
// of merged coverage for each. A --fips run adds evidence/fips.json.
//
// Controls writes below its directory one directory per hosting
// environment, holding each deployment's run directory, the fake clouds,
// the run-state store and the inputs, and controls.json beside them. Its
// stand-ins listen on loopback alone, under a self-signed certificate it
// generates, and it reaches no cloud and reads no secret.
//
// Preflight reads the environment.yaml of the run's hosting environment,
// the private inputs files, worker-artifacts.json and, on a coverage run,
// the images.json files its Settings name,
// the checkout's HEAD through git, and the prerequisites' variables
// through Getenv: LAB_GITHUB_ORGANIZATION, LAB_GITHUB_ADMIN_TOKEN,
// LAB_GITHUB_APP_ID, LAB_GITHUB_APP_PRIVATE_KEY, LAB_GITHUB_HOOK_READY,
// LAB_GITHUB_HOOK_PARKED_URL, LAB_GITLAB_GROUP and LAB_GITLAB_TOKEN. It
// reaches each cloud through its provider, the GitHub API as the App, the
// GitLab API with the token and DNS for the zone, and writes review.json
// in the run directory. The review and every problem it prints carry no
// account identifier, organization login, group path or hook URL.
//
// # Dependencies
//
// internal/devtools/lab's localdockerservices for the services root,
// tunnel for the quick tunnel and the public DNS-over-HTTPS resolvers, pki for the run's CA, command for the
// runner of Terraform and Docker, evidence for private files and
// redaction, deployedserver for the run's Dex client and user and the
// server's callback, password for the in-process hashes, onboard for
// readiness and onboarding, stages for the hosting and worker stages, and
// kube for the worker clusters' kubeconfig and kubectl;
// inputs, provider, terraform, journal and acceptancerun for preflight's
// checks, hostedvcsproviders/github for the lease comparison, and
// test/lab/githubapp and test/lab/capabilityprofile for the App and the
// environment; test/lab/deployment for the manifest; runstate for the
// run-state store and hostedvcsproviders for the repository readback and
// the Stage a version control provider's root is;
// test/deps for Dex's image and Terraform's pins; provider/fake for the
// controls' clouds and its coverage fixture, and chi for their stand-in
// servers; internal/devtools/coverflush for the archives a worker
// controller Pod streams and internal/devtools/image for the coverage
// tool's name and the controls' images.json files; and go tool covdata
// through Lab.Go for the merge.
package managedcloudplatform
