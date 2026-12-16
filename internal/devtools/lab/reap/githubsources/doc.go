// Package githubsources is the reap.Sweeper of the per-run source
// repositories in the test GitHub organization: Leftovers lists every
// repository named infraweave-lab-<owner>-sources, whose name is its owner
// marker since a repository carries no label; Delete removes one after
// checking its name again; Present reads one back. It is the only package
// under reap that names GitHub.
//
// New reads the organization and the administrator's token from the
// environment variables the hosted version control provider package names,
// and fails naming the variable that is unset. The token goes in the
// Authorization header and nowhere else: no error carries it, and an error
// carries no response body.
//
// # Input and output
//
// The package calls GitHub's REST API over HTTPS through the client it is
// given, with the retries hostedvcsproviders.Call makes on a server error.
// It reads and writes no file.
//
// # Dependencies
//
// internal/devtools/lab/reap for the Sweeper interface,
// internal/devtools/lab/hostedvcsproviders for the API calls and
// internal/devtools/lab/hostedvcsproviders/github for the variables' names,
// and internal/devtools/lab/journal for the repository name and its owner.
package githubsources
