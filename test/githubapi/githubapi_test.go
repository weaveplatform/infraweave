package githubapi

import (
	"net/http"
	"testing"
	"time"
)

type recorder struct{ authorization string }

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.authorization = req.Header.Get("Authorization")
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: req}, nil
}

// TestUnitClient checks that the token goes to GitHub's API over https and to
// nothing else, and that the caller's request is left as it was.
func TestUnitClient(t *testing.T) {
	for _, tc := range []struct{ name, token, url, want string }{
		{"the API", "t0", "https://api.github.com/repos/a/b/releases?page=5", "Bearer t0"},
		{"no token", "", "https://api.github.com/repos/a/b/releases", ""},
		{"plain http", "t0", "http://api.github.com/repos/a/b/releases", ""},
		{"another host", "t0", "https://get.opentofu.org/tofu/api.json", ""},
		{"a host that ends alike", "t0", "https://api.github.com.example.test/", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GH_TOKEN", tc.token)
			client := Client(time.Minute)
			sent, ok := client.Transport.(transport)
			if !ok || client.Timeout != time.Minute {
				t.Fatalf("client = %+v", client)
			}
			seen := &recorder{}
			sent.next = seen
			client.Transport = sent
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tc.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if seen.authorization != tc.want {
				t.Errorf("Authorization = %q, want %q", seen.authorization, tc.want)
			}
			if req.Header.Get("Authorization") != "" {
				t.Error("the caller's request was changed")
			}
		})
	}
}
