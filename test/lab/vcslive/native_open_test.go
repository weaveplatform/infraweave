package vcslive

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUnitAPullRequestGitHubFailsToOpenIsOpenedOnce(t *testing.T) {
	const failed = "500"
	for name, tc := range map[string]struct {
		answers []string
		calls   string
		number  int
		status  string
	}{
		"it opens at the second attempt":  {[]string{failed, `[]`, `{"number":7}`}, "POST GET POST", 7, ""},
		"it was opened all the same":      {[]string{failed, `[{"number":7}]`}, "POST GET", 7, ""},
		"the list fails too":              {[]string{failed, failed, `[{"number":7}]`}, "POST GET GET", 7, ""},
		"it is refused":                   {[]string{"422"}, "POST", 0, "status422"},
		"it is refused after the failure": {[]string{failed, `[]`, "422"}, "POST GET POST", 0, "status422"},
		"GitHub keeps failing":            {slices.Repeat([]string{failed}, 20), "POST GET GET GET GET GET", 0, "status500"},
	} {
		t.Run(name, func(t *testing.T) {
			var calls []string
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if q := r.URL.Query(); r.Method == http.MethodGet && (q.Get("head") != "group:lab-proof" || q.Get("base") != "main" || q.Get("state") != "open") {
					t.Errorf("the open requests are asked for with %v", q)
				}
				answer := tc.answers[len(calls)]
				calls = append(calls, r.Method)
				switch answer {
				case failed:
					w.WriteHeader(http.StatusInternalServerError)
				case "422":
					w.WriteHeader(http.StatusUnprocessableEntity)
				default:
					_, _ = io.WriteString(w, answer)
				}
			}))
			defer s.Close()
			n := &Native{
				Provider:   "github",
				Host:       s.URL,
				Namespace:  "group",
				Repository: "repository",
				client:     s.Client(),
				wait:       func(context.Context, time.Duration) error { return nil },
			}
			got, err := n.OpenPullRequest(t.Context(), "lab-proof")
			if got != tc.number || (err == nil) != (tc.status == "") || err != nil && !strings.Contains(err.Error(), tc.status) || strings.Join(calls, " ") != tc.calls {
				t.Errorf("OpenPullRequest = %d, %v after %v", got, err, calls)
			}
		})
	}
}
