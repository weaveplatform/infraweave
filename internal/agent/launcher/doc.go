// Package launcher is infraweave launcher's loop: it registers a worker
// of a private pool, polls the worker API for runs, and executes each in
// a container through an executor.Executor, one at a time.
//
// New reads the pool token and the pool's private key and checks that the
// key is the P-256 key the token's certificate certifies. Run registers
// with an ES256 JWS carrying the certificate in x5c and a fresh jti,
// resuming the worker the cache directory names, then polls, holding each
// poll for launcher.poll_timeout. A poll reports whether a run is
// executing, the drain flag it last learned, and the exit of a container
// that ended since the last poll; a container that ends cuts a held poll
// short. An assignment is prepared: the launcher first admits its run
// token through internal/agent/signedrun, as the server-signed token of
// the assigned run under the run token keys its worker session reads, and
// a token that fails, or keys it cannot read, fails the run in its
// preparing state before anything below; it then fetches the run's
// specification with the run token, opens its sealed part with the pool's
// private key, resolves the run's image and refuses one a public pool does
// not admit, evaluates any startup-compiled local initialization policy over
// its minimal version-1 snapshot, whose exec calls run through
// internal/agent/initcommand in fresh helpers of that image which the
// executor starts and removes, never on the launcher's host, assumes the
// AWS roles the specification's cloudAssumptions name through its Cloud,
// by default internal/agent/cloudauth, with the launcher's own AWS
// identity, launcher.cloud.aws's role assumed with the Google Cloud
// host's service account when its identity is gcp, or the phase's OIDC
// federation token, and adds their
// credentials to the run's environment as write-only variables, which the
// runner masks, except a name the environment already sets; a role it
// cannot assume fails the run, naming the integration. It makes the
// Entra exchange the specification's azureExchange names through its
// Azure, by default cloudauth's Exchanger over the host's
// internal/agent/workeridentity sources, and adds the worker's identity
// token as ARM_OIDC_TOKEN the same way; an exchange Entra refuses fails
// the run, naming the integration and Entra's code. It makes the
// Google Cloud exchange the specification's gcpExchange names through its
// GCP, by default cloudauth's GCPExchanger over the same sources at
// launcher.cloud.gcp's endpoints, and adds the access token as
// GOOGLE_OAUTH_ACCESS_TOKEN the same way; a refused exchange or
// impersonation fails the run, naming the integration and the stage. It then fetches
// the release of the tool the specification names,
// and for a Terragrunt stack's run the Terragrunt release that drives it,
// through internal/agent/tools, each unless its download is false, and
// writes
// <cache_dir>/workspaces/<run> through internal/agent/source: a run
// preparing its first phase downloads its source archive, which needs no
// credential, and one that applies or replans after its plan's
// confirmation gets the workspace its planning saved, whose pre-signed
// URL the worker API answers as a redirect the launcher does not follow,
// opened with the pool's private key. A source or saved workspace whose
// signed URL the store refuses is fetched again into a fresh directory,
// from the specification or the workspace's location asked for again,
// after a backoff that doubles from 1 to 30 seconds, for ten minutes; any
// other refusal fails the run at once. It starts the container with the
// workspace at /mnt/workspace, each binary mounted read-only at
// /bin/<tool>, such as /bin/terraform and /bin/terragrunt, and the
// handoff, which carries the pool's public key, so
// the opened secrets reach the runner without touching the host's disk.
// Its Inputs resolve each assignment's phase-scoped inputs afresh: Host,
// the standalone launcher's, passes the variables of its own environment
// launcher.whitelist_envs names, sensitive where launcher.mask_envs names
// them, mounts launcher.docker.extra_mounts read-only, and reads the host
// files of its ro_extra_mounts and wo_extra_mounts; a controller's slot
// resolves its WorkerPool's. The handoff carries the variables and scoped
// files, the container mounts the rest read-only and gets an empty
// directory for each scoped file's directory, and inputs that cannot be read, or
// whose names or targets conflict, fail the preparation before any
// container starts. The container is labelled with its stack's vendor
// and the tool its runner calls, and the launcher logs both, the tool's
// release and whether it is the verified release or the image's own, and
// the executor's runtime. A
// preparation that fails, including an apply with no workspace saved and
// a release whose signature or checksum does not verify, reports the run
// failed in its preparing state, with the error as its note, and removes
// the workspace. The workspace is removed when the run
// ends, is discarded, or is lost, before its container, which hands it
// back first when a killed runner left it closed.
// stop and kill reach the run's container, cycle exits once the launcher
// is idle, and a renewed session token replaces the old one.
//
// The launcher kills a run's container that runs longer than
// launcher.run_timeout from its start, or writes no output line for
// launcher.log_timeout, and reports its exit with the reason run-timeout
// or log-timeout; a kill the host refuses is tried again before the next
// poll. Each assignment carries the preparing deadline its claim issued:
// preparation, the container's start included, is cut off when it
// passes, failing the run with a note that names it, and the executor
// gets it as the job's PreparingDeadline. The server fails a run still
// preparing past it whatever the launcher does.
//
// A Store keeps the launcher's State, saved before each effect a restart
// must know of: the pool's worker; the run it executes, with the
// assignment's state, state version and preparing deadline, saved before
// the run is prepared; when its container started; a kill a signal asked
// for, saved before the container is killed; and the container's exit
// until the server took it. FileStore, the default, keeps it in the
// cache directory's worker.json, written through a rename. A restarted
// launcher resumes the worker, finds the run's container through the
// executor, keeps its run timeout from that start, starts its no-log
// timeout afresh, kills it again when a kill was saved, and reports its
// exit; a container that is gone is reported killed when a kill was
// saved and missing otherwise, and a container of another run is killed
// and removed. A store that cannot be read ends Run with an error, and
// an assignment it cannot save fails the run unprepared, so no container
// runs that a restart would not find. A refused session registers again: the same worker
// keeps its run, and a new one means the server lost the old worker and
// failed its run, whose container is removed. A refused registration,
// such as after a pool reset, ends Run with an error; other failures are
// retried with backoff up to 30 seconds. When Run's context ends, an idle
// launcher deregisters; a busy one keeps its worker for a restart.
// Registered reports a session, for /startupz, and Ready a session the
// server answered within three poll timeouts, for /readyz.
//
// A worker controller runs a launcher per slot: it calls the worker API
// at the pool resource's endpoint while the handoff gives the runner the
// token's, registers with the hosting owner and slot so registering again
// resumes the slot's worker, and retains its worker when Run ends idle,
// for the controller to deregister. Retire makes Run end once the
// launcher is idle, and Status answers the worker, whether it is
// drained, and the assignment it executes, with no token, for the
// controller's resources. The controller is the launcher's Store, keeping
// its State in the slot's Worker resource, where the replica that next
// leads finds it.
//
// ref: decision 0008 § "The launcher and the runner"
// ref: decision 0008 § "Runner images"
// ref: decision 0008 § "Timeouts and timers"
//
// # Input and output
//
// It calls the worker API, and AWS STS through its Cloud, and downloads
// tool releases, source archives and saved workspaces through the
// caller's HTTP client, or one trusting the system's roots and
// launcher.ca_file's, fetches Git sources from
// their providers over the same roots, reads launcher.ca_file, whose
// bundle each handoff carries to the runner, starts and waits on
// containers through the executor, reads and writes its State through
// its Store, by default worker.json in launcher.cache_dir, and the tool
// binaries and the runs' workspaces there, and the host files a run's
// scoped extra mounts name. It logs registration, each failed preparation
// with, for an identity token AWS or Google Cloud refused, the token's
// issuer and audience, each
// run's start and what its container executes, signals, drain changes, timeout kills and end, each line of the runner's output
// as "runner output", each workspace it cannot remove, each failed call
// with its retry, each specification the server fails to answer with its
// retry, and each signed URL the store refuses with its retry. It counts
// on its Meter its polls by how the server answered, its runs by how they
// ended, how long each took to start, whether it is busy and the resources
// its last poll carried.
//
// # Dependencies
//
// It imports internal/agent/client, cloudauth, config, executor, handoff,
// initcommand, initpolicy, phaseinputs, signedrun, source, tools, wire
// and workeridentity, kernel's hosting owner, platform/rego
// for the policy's commands, platform/seal to open
// specifications, go-jose to sign registrations, and the OpenTelemetry metrics API; no server package.
// internal/agent/cli runs it as infraweave launcher, and
// internal/agent/controller per slot.
package launcher
