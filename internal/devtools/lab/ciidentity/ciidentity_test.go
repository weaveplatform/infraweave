package ciidentity_test

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const requestToken = "request-token-0123456789"

// endpoint serves GitHub's token endpoint: a bearer request token and a
// JSON answer whose value is the token minted for the audience asked.
func endpoint(t *testing.T, status int, body string) (*httptest.Server, *[]string) {
	t.Helper()
	var audiences []string
	r := chi.NewRouter()
	r.Get("/token", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "bearer "+requestToken || req.URL.Query().Get("api-version") != "2.0" {
			http.Error(w, "unauthorized "+requestToken, http.StatusUnauthorized)
			return
		}
		audiences = append(audiences, req.URL.Query().Get("audience"))
		w.WriteHeader(status)
		_, _ = w.Write([]byte(strings.ReplaceAll(body, "AUDIENCE", req.URL.Query().Get("audience"))))
	})
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	return s, &audiences
}

func TestUnitTokenIsFetchedForTheAudienceWithTheRequestToken(t *testing.T) {
	s, audiences := endpoint(t, http.StatusOK, `{"count":1,"value":"minted-for-AUDIENCE"}`)
	src := ciidentity.Source{URL: s.URL + "/token?api-version=2.0", RequestToken: requestToken}
	got, err := src.Token(t.Context(), "api://Federation Exchange&x")
	if err != nil || got != "minted-for-api://Federation Exchange&x" {
		t.Fatalf("Token = %q, %v", got, err)
	}
	if len(*audiences) != 1 || (*audiences)[0] != "api://Federation Exchange&x" {
		t.Errorf("audiences = %q", *audiences)
	}
	src.Client = s.Client()
	if got, err := src.Token(t.Context(), "sts"); err != nil || got != "minted-for-sts" {
		t.Errorf("Token with the server's client = %q, %v", got, err)
	}
}

func TestUnitTokenFailureCarriesNoToken(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		token  string
		want   string
	}{
		{"a refused request token", http.StatusOK, `{"value":"x"}`, "wrong-" + requestToken, "401 Unauthorized"},
		{"a server error", http.StatusBadGateway, "upstream echoed " + requestToken, requestToken, "502 Bad Gateway"},
		{"an answer without a value", http.StatusOK, `{"value":""}`, requestToken, "the answer holds no value"},
		{"an answer that is not JSON", http.StatusOK, requestToken, requestToken, "the answer holds no value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := endpoint(t, tt.status, tt.body)
			_, err := ciidentity.Source{URL: s.URL + "/token?api-version=2.0", RequestToken: tt.token}.Token(t.Context(), "sts")
			if !errors.Is(err, ciidentity.ErrToken) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Token = %v, want %q", err, tt.want)
			}
			if strings.Contains(err.Error(), requestToken) {
				t.Errorf("Token = %v carries the request token", err)
			}
		})
	}
	t.Run("an unreachable endpoint", func(t *testing.T) {
		s, _ := endpoint(t, http.StatusOK, "")
		s.Close()
		_, err := ciidentity.Source{URL: s.URL + "/token?secret=" + requestToken, RequestToken: requestToken}.Token(t.Context(), "sts")
		if !errors.Is(err, ciidentity.ErrToken) || strings.Contains(err.Error(), requestToken) {
			t.Errorf("Token = %v", err)
		}
	})
	t.Run("an invalid endpoint URL", func(t *testing.T) {
		_, err := ciidentity.Source{URL: "http://\x7f/" + requestToken, RequestToken: requestToken}.Token(t.Context(), "sts")
		if !errors.Is(err, ciidentity.ErrToken) || strings.Contains(err.Error(), requestToken) {
			t.Errorf("Token = %v", err)
		}
	})
}

func TestUnitWriteFileReplacesAtomicallyAndPrivately(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "token")
	for _, token := range []string{"first-token", "second"} {
		if err := ciidentity.WriteFile(path, token); err != nil {
			t.Fatal(err)
		}
		got, err := repofiles.Read(t, path)
		if err != nil || string(got) != token {
			t.Fatalf("read back %q, %v; want %q", got, err, token)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	entries, err := fs.ReadDir(repofiles.FS(t, dir), ".")
	if err != nil || len(entries) != 1 {
		t.Errorf("the directory holds %v, %v; want the token file alone", entries, err)
	}
	t.Run("a missing directory", func(t *testing.T) {
		if err := ciidentity.WriteFile(filepath.Join(dir, "missing", "token"), "x"); err == nil {
			t.Error("WriteFile into a missing directory succeeded")
		}
	})
	t.Run("a directory in the way leaves no temporary file", func(t *testing.T) {
		in := filepath.Join(dir, "in-the-way")
		if err := os.MkdirAll(filepath.Join(in, "child"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := ciidentity.WriteFile(in, "x"); err == nil {
			t.Error("WriteFile over a directory succeeded")
		}
		entries, _ := fs.ReadDir(repofiles.FS(t, dir), ".")
		if len(entries) != 2 {
			t.Errorf("the directory holds %v, want the token file and the directory", entries)
		}
	})
}

func TestUnitFromEnvironNamesBothVariablesWhenEitherIsMissing(t *testing.T) {
	full := []string{"PATH=/bin", "ACTIONS_ID_TOKEN_REQUEST_URL=https://token.example/x?a=1", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=" + requestToken}
	s, err := ciidentity.FromEnviron(full)
	if err != nil || s.URL != "https://token.example/x?a=1" || s.RequestToken != requestToken {
		t.Fatalf("FromEnviron = %+v, %v", s, err)
	}
	for _, environ := range [][]string{nil, full[:2], {full[0], full[2]}, {"ACTIONS_ID_TOKEN_REQUEST_URL=", full[2]}} {
		_, err := ciidentity.FromEnviron(environ)
		if !errors.Is(err, ciidentity.ErrNoTokenEndpoint) {
			t.Fatalf("FromEnviron(%q) = %v", environ, err)
		}
		for _, want := range []string{"ACTIONS_ID_TOKEN_REQUEST_URL", "ACTIONS_ID_TOKEN_REQUEST_TOKEN", "permissions: id-token: write"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("FromEnviron = %v, want it to name %s", err, want)
			}
		}
	}
}
