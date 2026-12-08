// Package ciidentity reads GitHub Actions' OpenID Connect token endpoint,
// from which a cloud run's credentials are renewed. FromEnviron finds the
// endpoint a job with permissions: id-token: write carries, and returns
// ErrNoTokenEndpoint anywhere else; Token asks it for a token of one
// audience; WriteFile replaces a token file atomically, readable by its
// owner alone, for a cloud SDK that reads its web identity token from a
// file.
//
// # Input and output
//
// Token sends one bounded GET to the endpoint and returns the token's
// value; an error names the answer's status and never its body or the
// request token. WriteFile writes the file it is given. Nothing else here
// does I/O.
//
// # Dependencies
//
// The standard library alone.
package ciidentity
