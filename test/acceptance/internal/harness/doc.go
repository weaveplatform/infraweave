// Package harness runs the acceptance suite's scenarios: Features runs the
// Gherkin features with godog, giving every scenario a World that each
// area's steps share, on the process target, and refuses a deployment
// manifest; E2EFeatures borrows the deployment an infraweave-lab run's
// manifest names and runs them on the Target its suite file names
// (LabTarget), failing rather than skipping without one; RunFeatures runs
// them against any Target. Process starts the
// build's infraweave on each scenario's database and seeds its tenants
// there; a Deployed target gives every server step one server at its
// public HTTPS URL and the tenants onboarding created, prefixes every name
// a scenario creates ({prefix}, beside the space it creates in, {space}:
// the run space the manifest names or the account's top space, and each
// tenant's key ID {<tenant>.key}), deletes what the scenario created
// through the API and reads each back as not found. Steps registered with
// ProcessOnly need the process target; on a deployed target the run
// refuses a selected scenario using one, naming the step, before any
// scenario starts, and the World refuses the database, a server's
// settings, other modes, the admin listener and the browser.
// StartServerImage builds the server image and runs it on a PostgreSQL of
// its own behind an HTTPS front, a Deployed target on Docker alone. MainWithBuild builds cmd/infraweave and
// cmd/infraweavectl with coverage once per test binary. A World holds the
// scenario's servers (StartServer, Launch, TwoReplicas), its database and
// object storage, an @objectstore scenario's in a RustFS bucket of its
// own, its named tokens, IDs and pool keys, the answers it was sent
// (Send, Do, SendAs, Last), the artifacts it records as a runner does
// (RecordArtifact), its browser (Jar) and the settings sections
// every server it starts reads, with the Fakes its tags start merged in.
// Tenants are the accounts seeded through SQL with their API keys;
// Partitions are CI's slices of the features, and Selection narrows one by
// the feature paths EnvFeatures lists and the tag expression EnvTags
// names, which GodogTags translates into godog's filter syntax, failing a
// narrowing that selects no scenario;
// captures.go loads and replays the capture fixtures. Launchers are what a @docker scenario
// runs in Docker: the minimal runner image, the Linux builds of the
// launcher's runner, the runner images of deploy/images (Build), and a
// tool's process (RunTool) in a container of one; RunnerContract holds a
// runner image to deploy/images/contract.sh. A Relay is the worker API and
// state backend as those containers reach them, recording each call and
// holding reports, UNLOCK calls or state writes on demand. An IssuerFront
// is the scenario's OIDC federation issuer as relying parties in
// containers reach it: an HTTPS reverse proxy to its servers, under a
// certificate authority of its own, at the host's name in a container,
// bound where ContainerListenHost says before the servers start so they
// can name it. Stress is what EnvStress
// puts a run under: an @objectstore scenario's StoreRelay holds each
// object store request for a latency and refuses a share of signed
// uploads and of the launcher's signed reads as a skewed store does,
// counting both into out/store-refusals.json, and each run container is
// capped at a CPU count. The kubernetes-lab partition runs at most one
// scenario per CPU of the lab cluster's node, whose Pods every scenario
// shares; BootstrapImage imports the bootstrap image into that node and
// NodeImage pulls a runner image there before a scenario's controllers
// start. A failed scenario leaves its evidence in out/<scenario>/. With
// EnvFeatureCoverage set, every process a scenario starts writes coverage
// to its feature's directory (FeatureCover) and every process several
// features share to SharedCoverDir, and a godog formatter records the
// package of each step definition a feature's steps match (StepPackage)
// in FeatureStepsFile.
//
// ref: decision 0016
//
// # Input and output
//
// It reads the features and the variables Env* name, builds and runs
// infraweave as subprocesses (serve modes, migrate) whose JSON logs give
// their listeners, builds the runner images from deploy/images with the
// Docker daemon's builder, serves the pinned tool releases to launchers
// as a tool mirror, and a scenario's tampered mirror one build altered,
// reaches their listeners over loopback HTTP, fronts them over HTTPS on
// the Docker bridge network's gateway or loopback for a relying party's
// container, queries
// the scenario's database, and writes godog's cucumber report, the
// subprocesses' coverage, a recorded run's step packages per feature, a failed scenario's evidence and a stressed
// run's store refusals. It reads the lab node's CPU limit from Docker
// and runs the node's container runtime to import and pull images. Under a CPU
// stress it watches the daemon's container events and updates each run
// container's CPU limit. On a deployed target it reads the deployment
// manifest and the tenants' key files it names, and reaches the server
// over HTTPS alone, verified against the system roots and the run's
// certificate authority. StartServerImage builds deploy/infraweave-image's
// server image with the daemon's builder and runs it, its PostgreSQL and
// their network, which Close removes.
//
// # Dependencies
//
// godog runs the features and test/deps starts the containers a
// scenario's tags name. test/buildinputs stats the files the infraweave
// build reads, so Go's test cache keys a test that runs it on them. pkg/sdk is every request's client, and
// platform/crypt/kek the Vault KEK settings a rewrap leaves. It imports no
// step package; each area registers itself through the function Features
// is given. Suite.T is the test that runs the features; the harness and
// the steps read files through test/repofiles under it, and LoadCaptures
// and Leaks read the captures under their caller's test.
package harness
