// Package inputs reads what a managed cloud platform run starts from: each
// cloud's private inputs file and the run's release pins.
//
// ParseArguments maps the <cloud>=<absolute path> arguments to their files,
// one per cloud a run needs. Read checks one cloud's inputs file and
// returns a Cloud: the provider's identifiers, the worker cluster root's,
// the worker pool deployment root's and, on the hosting environment's own
// cloud, the hosting deployment root's variables, the pools and the
// optional Kubernetes setup. It refuses a file that others may read, that
// is larger than InputLimit, that holds a private key, that has other keys
// than cloud, cluster, deployment, setup, serverIdentity, serverTrust,
// launcherIdentity, grantPrincipal and hosting, which the hosting cloud's
// file requires and another cloud's may carry, checked and unused, whose
// identifiers the provider's keys refuse, or that sets a variable the tool
// sets: the ownership, credentials, images, domain, server and launcher
// identities and release pins of the run. A created cluster's name and the
// hosting deployment's domain derive from the run's owner, so the file
// names neither.
// ReadSetup reads the pools' credentials files the setup names.
//
// serverIdentity and serverTrust are what the cloud's workers-identity
// root outputs as server_inputs, which the maintainer pastes into the
// file: on aws, serverIdentity's roleName and roleArn and serverTrust's
// roleArns.azure, roleArns.gcp and webIdentityIssuer; on azure,
// serverIdentity's id, clientId and principalId and serverTrust's
// tenantId and operatorApplicationClientId; on gcp, serverIdentity's
// serviceAccount and serverTrust's project, integrationProject,
// installationServiceAccount, serverProviders.aws and
// serverProviders.azure. A field may be null, which is absent; a present
// one is held to its form, and any other field is refused. Clouds holds a
// run's inputs by cloud: Server composes from the three clouds the hosting
// root's task_role_name, identity_id and cloud_identity for a hosting
// environment, each that the inputs complete, and Missing names the keys
// they lack. ServerPrincipalARN is the AWS principal a hosting
// environment's server sessions come from, and ApplicationOwnerClientID
// the Entra principal that owns the applications its server creates: the
// operator application, which every hosting environment's server signs
// in as.
//
// launcherIdentity is what the cloud's workers-identity root outputs as
// launcher_inputs: on aws, the launcher role's roleName and roleArn and
// hostRoleArns.azure and hostRoleArns.gcp, the roles the azure and gcp
// launchers assume; on azure, the launcher identity's id, clientId and
// principalId; on gcp, the launcher service account's serviceAccount and
// uniqueId. Its fields are held as the server keys' are. Clouds.Launcher
// composes from the three clouds the launcher variable of a worker pool
// cloud's deployment root, empty unless the inputs complete it, and
// LauncherMissing names the keys it lacks.
//
// grantPrincipal is what azure's workers-identity root outputs as
// grant_inputs: the clientId of the Entra application a run's grant
// steps sign in as, which Clouds.GrantClientID answers. It is held as the
// server keys are, and only azure's inputs take it.
//
// ReadRelease reads the pins of one run: the checkout's HEAD, the
// published worker-artifacts.json and the server image, each pinned by
// digest, and reports every problem together.
// ReadCoverImages reads a coverage run's -cover server and worker
// references from the images.json files the server-image and
// worker-artifacts publications upload, naming a missing target and the
// publications to dispatch, and Release.WithCover puts them in place of
// the server image and the worker controller image.
//
// Errors name the file, the key and the rule, never a value, since a value
// can name an account and errors reach public evidence.
//
// # Input and output
//
// It reads the files it is given and runs git rev-parse HEAD in the
// checkout through acceptancerun's Lab.Revision. It writes nothing and touches no
// network.
//
// # Dependencies
//
// internal/devtools/lab's provider for the identifier keys, journal for
// the owner's short ID, evidence for private credential files, and
// acceptancerun for the checkout's revision; internal/devtools/image for
// images.json.
package inputs
