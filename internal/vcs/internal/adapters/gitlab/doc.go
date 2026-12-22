// Package gitlab is the GitLab provider: Provider implements port.Source,
// port.Browse, port.Tester, port.Minter, port.Lender and port.Webhooks over GitLab's
// REST API for GitLab.com and self-managed GitLab, acting with the
// integration's access token. A repository is a project, named by its
// namespace's full path, a subgroup's included, and its own path. A Test
// reads the token's user and scopes and checks the api scope, and the
// Maintainer role on every project the token reaches, which mints a run's
// project access token. Mint mints that token on the run's project,
// read_repository alone at Reporter, expiring at the start of the
// expiry's day in UTC, on every self-managed instance and on a GitLab.com
// namespace on a paid plan; on a GitLab.com namespace on Free, which
// grants none, it mints nothing and is ErrFreeTier. It tells the two
// apart by the instance's metadata plan, which GitLab.com leaves null,
// and the top-level namespace's plan. Revoke revokes a minted token; and
// Lend lends a run the integration's own token, each authenticating to
// git as Username.
//
// ref: decision 0012
//
// # Input and output
//
// It sends HTTPS requests to the integration's API host, the API of
// GitLab.com when it names none, each call bounded by Timeout and never
// retried. A project, ref or path the host lacks, or that the token's
// user is no member of, is port.ErrNotFound; a rate limit is a
// *port.RateLimited carrying its reset time; a missing or refused token
// is ErrCredential; a host that fails or does not answer is
// kernel.ErrUnavailable; a token GitLab refuses a project access token to
// is ErrCannotMint, and a project under a GitLab.com namespace on Free is
// ErrFreeTier, both port.ErrCannotMint, for which the run is lent the
// integration's token; a revoke of a token GitLab no longer finds is nil;
// and a file over port.MaxFileSize is port.ErrTooLarge, read no further
// than the byte past the limit. A Test turns a host's failure into a
// failed check rather than an error.
//
// Webhook verification compares every allowed token in constant time and
// retains a body HMAC, never the token header. Parse uses only the payload:
// pushes, tags, merge request actions and merge request notes become neutral
// events. Unsupported kinds/actions are filtered; malformed consumed payloads
// fail durably. Fully approved/unapproved notifications re-evaluate policy as
// edited actions. Missing approval/mergeability facts stay false, without a
// provider query; note bodies remain uninterpreted policy data.
// AuthorLogin separately resolves a missing creator's immutable user ID during
// VCS preparation, before the completion transaction, without refreshing the
// delivered request or its head. It uses the same bounded, allowlisted client.
//
// # Dependencies
//
// It imports GitLab's client-go, x/time/rate to switch off the client's
// own pacing, internal/kernel, the domain's api and port packages, and
// calllog, which logs each call that fails or is slow to the logger in
// Options. The domain's assembly constructs it.
package gitlab
