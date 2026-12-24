package vcslive

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Every provider answers a refused request in a form of its own, and each
// one's message and codes reach the failure.
func TestUnitARefusedNativeRequestKeepsTheProvidersMessageAndCodes(t *testing.T) {
	long := strings.Repeat("m", 2*messageLimit)
	for name, tc := range map[string]struct {
		body, want string
	}{
		"github": {
			`{"message":"Validation Failed","errors":[{"resource":"PullRequest","field":"head","code":"invalid"},` +
				`{"resource":"PullRequest","code":"custom","message":"No commits between main and x"}],"documentation_url":"https://docs.example.com"}`,
			"Validation Failed [PullRequest head invalid] [PullRequest custom No commits between main and x]",
		},
		"github's plain errors": {`{"message":"Bad","errors":["not all refs are readable"]}`, "Bad [not all refs are readable]"},
		"gitlab":                {`{"message":["Another open merge request already exists"]}`, "Another open merge request already exists"},
		"gitlab's fields":       {`{"message":{"source_branch":["is invalid"],"base":["x"]}}`, "base x source_branch is invalid"},
		"gitlab's oauth form":   {`{"error":"insufficient_scope","error_description":"needs api"}`, "insufficient_scope needs api"},
		"bitbucket-cloud":       {`{"type":"error","error":{"message":"Bad request","detail":"no changes"}}`, "Bad request no changes"},
		"bitbucket-data-center": {
			`{"errors":[{"context":null,"message":"no such branch","exceptionName":"com.example.NoSuchBranch"}]}`,
			"[no such branch com.example.NoSuchBranch]",
		},
		"azure-devops":     {`{"message":"TF401179: exists","typeKey":"GitPullRequestExistsException","errorCode":0}`, "TF401179: exists GitPullRequestExistsException"},
		"a credential":     {`{"message":"token native-secret\nrefused"}`, "token [token] refused"},
		"more than a line": {`{"message":"` + long + `"}`, long[:messageLimit]},
		"no message":       {`{"id":7}`, "the answer has no error message"},
		"no JSON":          {`<html>private page</html>`, "the answer is not the API's JSON"},
	} {
		t.Run(name, func(t *testing.T) {
			r := chi.NewRouter()
			r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
				w.WriteHeader(map[bool]int{true: http.StatusNotFound, false: http.StatusUnprocessableEntity}[req.URL.Path == "/absent"])
				_, _ = w.Write([]byte(tc.body))
			})
			srv := httptest.NewServer(r)
			t.Cleanup(srv.Close)
			n := &Native{Provider: "github", Host: srv.URL, token: "native-secret", client: srv.Client()}
			err := n.send(t.Context(), http.MethodGet, "/refused", nil, nil)
			if want := ErrNative.Error() + ": status422: " + tc.want; err == nil || err.Error() != want {
				t.Errorf("\n got %v\nwant %s", err, want)
			}
			err = n.send(t.Context(), http.MethodGet, "/absent", nil, nil)
			if want := ErrNative.Error() + ": status404: " + tc.want; !errors.Is(err, errStatusNotFound) || err.Error() != want {
				t.Errorf("\n got %v\nwant %s", err, want)
			}
		})
	}
}

// GitHub's GraphQL API answers 200 with its refusal in the body.
func TestUnitARefusedGraphQLQueryKeepsGitHubsTypeAndMessage(t *testing.T) {
	r := chi.NewRouter()
	r.Post("/graphql", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"node":null},"errors":[{"type":"NOT_FOUND","message":"Could not resolve to a node"}]}`))
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	n := &Native{Provider: "github", Host: srv.URL, token: "native-secret", client: srv.Client()}
	if _, err := n.Minimized(t.Context(), "node"); !errors.Is(err, ErrNative) || !strings.HasSuffix(err.Error(), ": NOT_FOUND: Could not resolve to a node") {
		t.Errorf("Minimized = %v", err)
	}
}
