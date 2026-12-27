package githubapi

import (
	"net/http"
	"os"
	"time"
)

// host is the one host the token is for.
const host = "api.github.com"

// Client is an HTTP client that authenticates its requests to GitHub's REST
// API with GH_TOKEN.
func Client(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: transport{token: os.Getenv("GH_TOKEN"), next: http.DefaultTransport},
	}
}

type transport struct {
	token string
	next  http.RoundTripper
}

func (t transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.token != "" && req.URL.Scheme == "https" && req.URL.Host == host {
		req = req.Clone(req.Context())
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	return t.next.RoundTrip(req) //nolint:wrapcheck // http.Client names the request
}
