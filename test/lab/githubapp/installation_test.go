package githubapp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func TestUnitAnInstallationTokenIsNarrowedToTheRunsRepositoryAndKeptWhileItLasts(t *testing.T) {
	type request struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	var minted []request
	expires := time.Now().Add(time.Hour)
	r := chi.NewRouter()
	r.Get("/orgs/{org}/installation", func(w http.ResponseWriter, req *http.Request) {
		if chi.URLParam(req, "org") != "lab" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 7})
	})
	r.Post("/app/installations/7/access_tokens", func(w http.ResponseWriter, req *http.Request) {
		if !strings.HasPrefix(req.Header.Get("Authorization"), "Bearer ") {
			t.Error("the token request carried no App JWT")
		}
		var asked request
		if err := json.NewDecoder(req.Body).Decode(&asked); err != nil {
			t.Error(err)
		}
		if asked.Repositories[0] == "refused" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "The permissions requested are not granted to this installation.", "errors": []map[string]string{
				{"resource": "Installation", "field": "permissions", "code": "invalid", "message": "contents"},
			}})
			return
		}
		minted = append(minted, asked)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "installation-token", "expires_at": expires})
	})
	srv := httptest.NewServer(r)
	defer srv.Close()
	token, err := InstallationTokensAt("42", syntheticKey(t), "lab", "run", srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	read := func() {
		t.Helper()
		if got, err := token(t.Context()); err != nil || got != "installation-token" {
			t.Fatalf("token = %q, %v", got, err)
		}
	}
	read()
	read()
	if len(minted) != 1 || len(minted[0].Repositories) != 1 || minted[0].Repositories[0] != "run" ||
		len(minted[0].Permissions) != 3 || minted[0].Permissions["contents"] != "read" ||
		minted[0].Permissions["checks"] != "read" || minted[0].Permissions["pull_requests"] != "write" {
		t.Fatalf("minted %+v, want one token for the run's repository alone", minted)
	}

	// A token about to expire is replaced.
	expires = time.Now().Add(time.Second)
	short, err := InstallationTokensAt("42", syntheticKey(t), "lab", "run", srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	token, minted = short, nil
	read()
	read()
	if len(minted) != 2 {
		t.Errorf("%d tokens minted for two reads of an expiring one, want 2", len(minted))
	}

	// GitHub's own message says which permission or installation is missing.
	refused, _ := InstallationTokensAt("42", syntheticKey(t), "lab", "refused", srv.URL+"/")
	if _, err := refused(t.Context()); !errors.Is(err, ErrInstallation) ||
		!strings.Contains(err.Error(), "422: The permissions requested are not granted to this installation. [Installation permissions invalid contents]") {
		t.Errorf("a refused token = %v", err)
	}
	elsewhere, _ := InstallationTokensAt("42", syntheticKey(t), "elsewhere", "run", srv.URL+"/")
	if _, err := elsewhere(t.Context()); !errors.Is(err, ErrInstallation) {
		t.Errorf("an organization without the App = %v", err)
	}
	if _, err := InstallationTokens("42", []byte("no key"), "lab", "run"); !errors.Is(err, ErrAppKey) {
		t.Errorf("no key = %v", err)
	}
}
