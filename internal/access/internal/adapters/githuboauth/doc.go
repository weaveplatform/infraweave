// Package githuboauth is the access domain's GitHub adapter for sign-in
// through a GitHub OAuth provider: GitHub is sso.GitHub. Exchange redeems
// a sign-in's code with golang.org/x/oauth2 at the endpoints
// sso.GitHubEndpointsOf builds from the provider's base URL, so GitHub
// Enterprise Server works as github.com does, and keeps only the access
// token; User reads the user, its primary verified e-mail, its teams and
// its membership of the provider's GitHub organization with go-github.
// GitHub refusing the code or the token is sso.ErrToken; GitHub failing,
// timing out, rate limiting or answering a body that is not its API's is
// sso.ErrProvider. A membership GitHub does not know, its 404, is none.
//
// ref: decision 0006 § "Human login"
//
// # Input and output
//
// HTTPS POSTs of a code to a GitHub server's /login/oauth/access_token,
// and HTTPS GETs of its REST API's /user, /user/emails, /user/teams and
// /orgs/{org}/memberships/{user}, through the client New is given, reading
// at most MaxBody of each answer. It writes nothing and logs nothing;
// errors name the read that failed, never the token.
//
// # Dependencies
//
// It imports github.com/google/go-github, golang.org/x/oauth2 and the
// access domain's sso package. Only the access domain's assembly imports
// it.
package githuboauth
