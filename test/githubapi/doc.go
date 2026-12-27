// Package githubapi gives tests and developer tools an HTTP client whose
// requests to GitHub's REST API carry the workflow's token.
//
// GitHub limits unauthenticated requests by IP address, and hosted runners
// share theirs, so a paged read without the token is refused at random.
//
// # Input and output
//
// Client reads GH_TOKEN and answers an http.Client. Requests to any other
// host, a redirect's target included, are sent without the token. Without
// GH_TOKEN every request is.
//
// # Dependencies
//
// The standard library alone.
package githubapi
