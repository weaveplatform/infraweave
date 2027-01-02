package githubapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func syntheticKey(t *testing.T) []byte {
	t.Helper()
	encoded, err := repofiles.Read(t, "test/lab/githubapp/testdata/synthetic-app-key.pem")
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestUnitAppHooksClientReadsAndPatchesTheAppHook(t *testing.T) {
	stored := parkedHook
	var auth []string
	r := chi.NewRouter()
	r.Get("/app/hook/config", func(w http.ResponseWriter, req *http.Request) {
		auth = append(auth, req.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"url": stored.URL, "content_type": stored.ContentType, "insecure_ssl": stored.InsecureSSL})
	})
	r.Patch("/app/hook/config", func(w http.ResponseWriter, req *http.Request) {
		auth = append(auth, req.Header.Get("Authorization"))
		if err := json.NewDecoder(req.Body).Decode(&stored); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(stored)
	})
	srv := httptest.NewServer(r)
	defer srv.Close()
	client, err := NewAppHooksAt("42", syntheticKey(t), srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	key, _ := DeriveAppKey("42", syntheticKey(t))
	if client.Identity() != key.Readiness {
		t.Errorf("Identity = %q", client.Identity())
	}
	got, err := client.Get(t.Context())
	if err != nil || got != parkedHook {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	next := HookConfig{URL: temporaryHook, ContentType: "json", InsecureSSL: "0"}
	if err := client.Patch(t.Context(), next); err != nil || stored != next {
		t.Fatalf("Patch = %v; stored %+v", err, stored)
	}
	for _, a := range auth {
		if !strings.HasPrefix(a, "Bearer ") {
			t.Errorf("a request carried no App JWT: %q", a)
		}
	}
	srv.Close()
	if _, err := client.Get(context.Background()); !errors.Is(err, ErrHook) {
		t.Errorf("Get of a closed server = %v", err)
	}
	if err := client.Patch(context.Background(), next); !errors.Is(err, ErrHook) {
		t.Errorf("Patch of a closed server = %v", err)
	}
	for _, id := range []string{"0", "x"} {
		if _, err := NewAppHooks(id, syntheticKey(t)); !errors.Is(err, ErrAppKey) {
			t.Errorf("NewAppHooks(%q) = %v", id, err)
		}
	}
	if _, err := NewAppHooks("42", syntheticKey(t)); err != nil {
		t.Errorf("NewAppHooks = %v", err)
	}
}

func TestUnitInstallationReadsTheOrganizationsInstallation(t *testing.T) {
	var auth []string
	r := chi.NewRouter()
	r.Get("/orgs/{org}/installation", func(w http.ResponseWriter, req *http.Request) {
		auth = append(auth, req.Header.Get("Authorization"))
		switch chi.URLParam(req, "org") {
		case "lab":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "repository_selection": "selected"})
		case "elsewhere":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	srv := httptest.NewServer(r)
	defer srv.Close()
	hooks, err := NewAppHooksAt("42", syntheticKey(t), srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	client := hooks.(Installations) //nolint:forcetypeassert // the App client reads installations
	if found, selection, err := client.Installation(t.Context(), "lab"); err != nil || !found || selection != "selected" {
		t.Errorf("Installation(lab) = %v, %q, %v", found, selection, err)
	}
	if found, _, err := client.Installation(t.Context(), "elsewhere"); err != nil || found {
		t.Errorf("Installation(elsewhere) = %v, %v; want not installed", found, err)
	}
	if _, _, err := client.Installation(t.Context(), "broken"); !errors.Is(err, ErrInstallation) {
		t.Errorf("Installation(broken) = %v; want ErrInstallation", err)
	}
	for _, a := range auth {
		if !strings.HasPrefix(a, "Bearer ") {
			t.Errorf("a request carried no App JWT: %q", a)
		}
	}
}
