package bitbucketcloud

import (
	"errors"
	"net/http"
	"net/url"
	"path"
	"sync"
)

// ErrRoute is a request to a route the client does not call, which it
// refuses to send.
var ErrRoute = errors.New("bitbucketcloud: route not in the allowlist")

// Route is a request the client sends: its method and its path under the
// API's base, in http.ServeMux's pattern syntax, where {name...} matches
// the rest of the path.
type Route struct {
	Method string
	Path   string
}

// Routes are every route the client calls, and the allowlist a VCS agent
// compiles for Bitbucket Cloud, so the two cannot drift.
//
// ref: decision 0012 § "VCS agent"
var Routes = []Route{
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/commits"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/merge-base/{revspec}"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/commit/{commit}/statuses/build/{key}"},
	{http.MethodPost, "/repositories/{workspace}/{repo_slug}/commit/{commit}/statuses/build"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/pullrequests/{request}"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/pullrequests/{request}/comments"},
	{http.MethodPost, "/repositories/{workspace}/{repo_slug}/pullrequests/{request}/comments"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/pullrequests/{request}/comments/{comment}"},
	{http.MethodPut, "/repositories/{workspace}/{repo_slug}/pullrequests/{request}/comments/{comment}"},
	{http.MethodGet, "/user"},
	{http.MethodGet, "/user/workspaces"},
	{http.MethodGet, "/repositories/{workspace}"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/hooks"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/refs/branches"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/refs/branches/{name...}"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/refs/tags"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/refs/tags/{name...}"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/commit/{commit}"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/src/{commit}/{path...}"},
	{http.MethodGet, "/repositories/{workspace}/{repo_slug}/diffstat/{spec}"},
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
// path under the API's base, is one of Routes. A path that is not in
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
