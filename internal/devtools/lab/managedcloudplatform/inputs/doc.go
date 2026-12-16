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
// than cloud, cluster, deployment and setup, plus hosting on the hosting
// cloud alone, whose identifiers the provider's keys refuse, or that sets
// a variable the tool sets: the ownership, credentials, images, domain
// and release pins of the run. A created cluster's name and the hosting
// deployment's domain derive from the run's owner, so the file names
// neither. ReadSetup reads the pools' credentials files the setup names.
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
// checkout through acceptancerun.Lab. It writes nothing and touches no
// network.
//
// # Dependencies
//
// internal/devtools/lab's provider for the identifier keys, journal for
// the owner's short ID, evidence for private credential files, and
// acceptancerun for the checkout's revision; internal/devtools/image for
// images.json.
package inputs
