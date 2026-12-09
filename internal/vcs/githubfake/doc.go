// Package githubfake is a GitHub API for tests: Fake holds GitHub Apps
// with their RSA keys, their installations on owners and the tokens those
// mint, narrowed to the repositories and permissions a request names,
// which TokenRequests records, and repositories kept in memory by go-git,
// so refs, annotated tags, file contents and the files two commits differ
// in behave as Git's do. Handler serves the routes the github provider
// calls under /api/v3, as GitHub Enterprise Server does; Start serves it
// over TLS and gives the certificate a client trusts, such as through
// vcs.ca_file. Fail and FailPath make it answer with a primary or
// secondary rate limit, a server error or no answer at all, so the
// provider's handling of each is tested without the real service, which
// the scheduled vcs-provider-integration job checks; FailNext answers one
// request alone with any of those faults, a body that is not JSON or a
// body that never arrives.
// Its OAuth routes sign in users of OAuth Apps as GitHub's web flow does:
// /login/oauth/authorize at the host root, in both layouts, signs in the
// user SignInNext names and sends the browser back with a code, and
// /login/oauth/access_token redeems the code once, given the App's client
// secret and the verifier of the PKCE S256 challenge; /user,
// /user/emails, /user/teams, /user/orgs and
// /orgs/{org}/memberships/{user} answer what AddUser, SetMembership and
// AddTeam hold to a token the token route or UserToken minted, and
// /applications/{client_id}/token checks a token for the OAuth App that
// issued it: the token route's tokens are their code's App's, and
// UserToken mints one of any App, or of none as a personal access token
// is. Handler serves them as GitHub Enterprise Server does, the reads
// and the check under /api/v3, and PublicHandler as github.com and
// api.github.com do, at the root.
// Sender posts signed App deliveries once and records each attempt's status;
// only an explicit Redeliver resends one. Payload builds documented webhook
// shapes with synthetic identities and example.com e-mail addresses.
//
// ref: decision 0012 § "Every provider is a peer"
//
// # Input and output
//
// It answers HTTP requests: /app routes need a JWT an App signed with
// RS256, its issuer the App's ID; repository routes need a token one of
// the App's installations minted, and answer 404 for a repository the
// installation, or the token's narrowed repositories, do not reach, and
// 403 to a token narrowed to permissions without contents. A token
// request naming a repository the installation lacks, or a permission
// above the App's, is refused with 422. The user reads need an OAuth
// token and answer 401 to any other; the token route refuses a wrong
// secret, an unknown or redeemed code and a verifier that is not the
// challenge's with 200 and GitHub's error, as GitHub does. The check of
// a token needs the App's client ID and secret as basic credentials and
// answers 401 to any other, 422 to a body naming no token, and 404 to a
// token the App did not issue. Seeding a repository panics on a
// go-git failure, which no test recovers from.
// The sender uses GitHub's event, delivery and SHA-256 signature headers. It
// follows no redirects and retries no failed response or transport operation.
//
// # Dependencies
//
// It imports chi, golang-jwt and the domain's gitmem, which holds its
// repositories. The github provider's tests and the acceptance suite
// construct it.
package githubfake
