package bitbucketdc

import (
	"errors"
	"net/http"
	"net/url"
	"path"
	"sync"
)

// ErrRoute is a request to a route the client does not call, which it
// refuses to send.
var ErrRoute = errors.New("bitbucketdc: route not in the allowlist")

// Route is a request the client sends: its method and its path on the
// integration's host, below any context path such as /bitbucket, in
// http.ServeMux's pattern syntax, where {name...} matches the rest of the
// path.
type Route struct {
	Method string
	Path   string
}

// Routes are every route the client calls, and the allowlist a VCS agent
// compiles for Bitbucket Data Center, so the two cannot drift.
//
// ref: decision 0012 § "VCS agent"
var Routes = []Route{
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/commits/{commitId}/builds"},
	{http.MethodPost, API + "/projects/{projectKey}/repos/{repositorySlug}/commits/{commitId}/builds"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/pull-requests/{request}"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/pull-requests/{request}/activities"},
	{http.MethodPost, API + "/projects/{projectKey}/repos/{repositorySlug}/pull-requests/{request}/comments"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/pull-requests/{request}/comments/{comment}"},
	{http.MethodPut, API + "/projects/{projectKey}/repos/{repositorySlug}/pull-requests/{request}/comments/{comment}"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/webhooks"},
	{http.MethodGet, API + "/profile/recent/repos"},
	{http.MethodGet, API + "/repos"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/branches"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/branches/default"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/files"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/diff/{path...}"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/commits/{commitId}/merge-base"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/tags/{name...}"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/commits/{commitId}"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/commits"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/raw/{path...}"},
	{http.MethodGet, API + "/projects/{projectKey}/repos/{repositorySlug}/compare/changes"},
	{http.MethodPut, Tokens + "/projects/{projectKey}/repos/{repositorySlug}"},
	{http.MethodDelete, Tokens + "/projects/{projectKey}/repos/{repositorySlug}/{tokenId}"},
}

// routes matches a request against Routes.
var routes = sync.OnceValue(func() *http.ServeMux {
	m := http.NewServeMux()
	for _, r := range Routes {
		m.HandleFunc(r.Method+" "+r.Path, func(http.ResponseWriter, *http.Request) {})
	}
	return m
})

// Allowed reports whether a request of method to escaped, an escaped
// path below the host's context path, is one of Routes. A path that is not in
// its clean form, such as one with a dot segment, is refused rather than
// matched after cleaning.
func Allowed(method, escaped string) bool {
	return route(method, escaped) != ""
}

// route is the pattern of the one of Routes a request of method to escaped
// matches, or "" when Allowed refuses it.
func route(method, escaped string) string {
	u, err := url.Parse(escaped)
	if err != nil || u.Scheme != "" || u.Host != "" || u.RawQuery != "" ||
		u.Path == "" || path.Clean(u.Path) != u.Path {
		return ""
	}
	_, pattern := routes().Handler(&http.Request{Method: method, URL: u})
	return pattern
}
