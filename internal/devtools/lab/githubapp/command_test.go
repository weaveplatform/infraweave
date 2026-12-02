package githubapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/vcs/labrepo"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func syntheticKey(t *testing.T) []byte {
	t.Helper()
	encoded, err := repofiles.Read(t, "internal/devtools/lab/githubapp/testdata/synthetic-app-key.pem")
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func readyEnv(t *testing.T) map[string]string {
	t.Helper()
	encoded := syntheticKey(t)
	key, err := DeriveAppKey("42", encoded)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		labrepo.EnvUser: "42", labrepo.EnvToken: string(encoded),
		EnvAppID: "42", EnvAppKey: string(encoded), EnvReady: key.Readiness, EnvParkedURL: parkedHook.URL,
	}
}

func execute(t *testing.T, env map[string]string, hooks Hooks, args ...string) (string, string, error) {
	t.Helper()
	load := func(c *cobra.Command) (Settings, error) {
		var s Settings
		if f := c.Flags().Lookup("secret-file"); f != nil {
			s.SecretFile = f.Value.String()
		}
		if f := c.Flags().Lookup("journal-directory"); f != nil {
			s.JournalDirectory = f.Value.String()
		}
		return s, nil
	}
	cmd := NewCommand(load, func(name string) string { return env[name] }, hooks)
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

func noHooks(t *testing.T) Hooks {
	return func(string, []byte) (AppHooks, error) {
		t.Error("a command reached GitHub")
		return nil, errors.New("unexpected")
	}
}

func TestUnitAppSecretWritesThePrivateFileAndPrintsTheReadiness(t *testing.T) {
	env := readyEnv(t)
	path := filepath.Join(t.TempDir(), "secret")
	out, _, err := execute(t, env, noHooks(t), "secret", "--secret-file", path)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := DeriveAppKey("42", []byte(env[EnvAppKey]))
	want := "Public key fingerprint: " + key.Fingerprint + "\nSetup readiness: " + key.Readiness +
		"\nThe derived secret is only in the requested private file. Configure the dedicated App manually, then record readiness.\n"
	if out != want {
		t.Errorf("app secret printed %q; want %q", out, want)
	}
	data, err := repofiles.Read(t, path)
	if err != nil || string(data) != key.Secret()+"\n" {
		t.Error("the secret file does not hold the derived secret")
	}
	if _, _, err := execute(t, env, noHooks(t), "secret"); !errors.Is(err, ErrHook) || !strings.Contains(err.Error(), "--secret-file") {
		t.Errorf("app secret without --secret-file = %v", err)
	}
	env[labrepo.EnvToken] = "not a key " + env[labrepo.EnvToken]
	if _, _, err := execute(t, env, noHooks(t), "secret", "--secret-file", filepath.Join(t.TempDir(), "s")); !errors.Is(err, ErrAppKey) {
		t.Errorf("app secret of a bad key = %v", err)
	}
}

func TestUnitAppCheckNamesTheVariableAtFault(t *testing.T) {
	if _, _, err := execute(t, readyEnv(t), noHooks(t), "check"); err != nil {
		t.Fatalf("a ready App failed its check: %v", err)
	}
	for name, change := range map[string]func(map[string]string){
		EnvAppID:     func(e map[string]string) { delete(e, EnvAppID) },
		EnvAppKey:    func(e map[string]string) { e[EnvAppKey] = "" },
		EnvReady:     func(e map[string]string) { delete(e, EnvReady) },
		EnvParkedURL: func(e map[string]string) { delete(e, EnvParkedURL) },
	} {
		env := readyEnv(t)
		change(env)
		_, _, err := execute(t, env, noHooks(t), "check")
		if !errors.Is(err, ErrNotReady) || err.Error() != ErrNotReady.Error()+": "+name+" is not set" {
			t.Errorf("without %s: %v", name, err)
		}
	}
	for want, change := range map[string]func(map[string]string){
		"not a valid App key":      func(e map[string]string) { e[EnvAppID] = "0" },
		"the App's setup is stale": func(e map[string]string) { e[EnvReady] = "v1:stale" },
		EnvParkedURL + " is not an https URL": func(e map[string]string) {
			e[EnvParkedURL] = "http://parked.example.com/hook"
		},
	} {
		env := readyEnv(t)
		change(env)
		_, _, err := execute(t, env, noHooks(t), "check")
		if !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), want) {
			t.Errorf("check = %v; want it to name %q", err, want)
		}
		for _, value := range []string{env[EnvAppKey], "BEGIN", env[EnvReady], env[EnvParkedURL]} {
			if value != "" && strings.Contains(err.Error(), value) {
				t.Errorf("check printed a variable's value: %v", err)
			}
		}
	}
}

func TestUnitAppRestoreResumesEveryJournal(t *testing.T) {
	env := readyEnv(t)
	dir := t.TempDir()
	if _, _, err := execute(t, env, noHooks(t), "restore", "--journal-directory", dir); err != nil {
		t.Fatalf("restore of no journal = %v", err)
	}
	f := &hookFixture{current: parkedHook}
	if _, err := LeaseHook(t.Context(), f, readyKey(), readyKey().Readiness, parkedHook, temporaryHook, filepath.Join(dir, "app-hook-1.json")); err != nil {
		t.Fatal(err)
	}
	var gotID string
	hooks := func(appID string, key []byte) (AppHooks, error) {
		gotID = appID
		if string(key) != env[labrepo.EnvToken] {
			t.Error("restore did not use the App key")
		}
		return f, nil
	}
	if _, _, err := execute(t, env, hooks, "restore", "--journal-directory", dir); err != nil {
		t.Fatal(err)
	}
	if gotID != "42" || f.current != parkedHook {
		t.Errorf("restore used App %q and left %+v", gotID, f.current)
	}
	if _, err := os.Stat(filepath.Join(dir, "app-hook-1.json")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a restored journal remains")
	}
	if _, _, err := execute(t, env, noHooks(t), "restore"); !errors.Is(err, ErrHook) || !strings.Contains(err.Error(), "--journal-directory") {
		t.Errorf("restore without --journal-directory = %v", err)
	}
	if err := RestoreAll(t.Context(), "[", noHooks(t), "42", nil); !errors.Is(err, ErrHook) {
		t.Errorf("RestoreAll of a bad pattern = %v", err)
	}
}

func TestUnitAppRestoreScrubsCredentialsFromItsError(t *testing.T) {
	env := readyEnv(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app-hook-1.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	key, _ := DeriveAppKey("42", []byte(env[EnvAppKey]))
	hooks := func(string, []byte) (AppHooks, error) {
		return nil, errors.New("refused " + env[labrepo.EnvToken] + " " + key.Secret())
	}
	_, _, err := execute(t, env, hooks, "restore", "--journal-directory", dir)
	if err == nil || strings.Contains(err.Error(), "PRIVATE KEY") || strings.Contains(err.Error(), key.Secret()) ||
		!strings.Contains(err.Error(), "[redacted webhook secret]") {
		t.Errorf("restore printed %v", err)
	}
}

func TestUnitAppCommandsStopOnALoadFailure(t *testing.T) {
	want := errors.New("config")
	for _, sub := range []string{"secret", "check", "restore"} {
		cmd := NewCommand(func(*cobra.Command) (Settings, error) { return Settings{}, want }, os.Getenv, noHooks(t))
		cmd.SetArgs([]string{sub})
		if err := cmd.Execute(); !errors.Is(err, want) {
			t.Errorf("%s = %v", sub, err)
		}
	}
	if _, _, err := execute(t, nil, noHooks(t)); err != nil {
		t.Errorf("app alone = %v", err)
	}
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
	client, err := newAppHooks("42", syntheticKey(t), srv.URL+"/")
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
