// Package source writes a run's workspace on the launcher's host, before
// the run's container starts: Fetch its source, and Restore the workspace
// its planning saved. The checkout is under source/; mounted files and
// infraweave's own files live beside it at the workspace's top level.
// Every source is an archive, which holds no credential: the run's
// commit as the server fetched it, with a .git that names no remote, or
// a local preview's tar.gz. It is downloaded from its pre-signed URL, at most 2 GiB,
// and extracted through an os.Root of the checkout, at most 8 GiB,
// refusing an entry or a link that leaves the checkout and any device
// or pipe. A saved workspace is downloaded from the pre-signed URL the
// worker API answered, at most 2 GiB, opened with the pool's private key
// and extracted the same way by internal/agent/workspace. The
// specification's project root must then be a directory of the
// checkout. The whole workspace is handed to the run's user: owned by
// UID and GID 1983 where the launcher may change owners, else open to
// every user. A
// store's 400 or 403 to either download is marked client.ErrSigned, the
// store's refusal of the URL's signature, for the caller to fetch again
// from a URL signed afresh.
//
// ref: decision 0008 § "The run specification and its secrets"
// ref: decision 0012 § "Source access for runs"
//
// # Input and output
//
// It reads an archive or a saved workspace through the caller's HTTP
// client and writes the workspace directory it is given. Each error
// names the step and the source's host, never a signed URL.
//
// # Dependencies
//
// It imports internal/agent/client, wire and workspace.
// internal/agent/launcher calls it while it prepares a run.
package source
