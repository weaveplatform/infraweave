// Package calllog puts every outbound call of the version control
// provider adapters on the record when it is slow or fails, so a job
// stalled on a provider names the call in the server's log.
//
// # Input and output
//
// Name marks a request with its operation, the method and path template
// of the route a guard matched. Transport sends the request through the
// next round tripper and, when it fails (no response, a 429 or a 5xx) or
// takes longer than Slow, logs one Message line at warning level with the
// provider, the operation, the status, the duration and the error. It
// never logs the request's path, query or headers, so no credential
// reaches the log.
//
// # Dependencies
//
// It uses only the standard library. The GitHub, GitLab, Bitbucket Cloud,
// Bitbucket Data Center, Azure DevOps and raw Git adapters put a Transport
// over their network transport, with the logger the vcs domain's root hands them,
// and name each request: the provider APIs in their route guards, raw Git by
// its smart HTTP route with the repository's URL left out.
package calllog
