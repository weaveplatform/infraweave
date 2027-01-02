package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/internal/vcs/adapters/labrepo"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

func syntheticKey(t *testing.T) []byte {
	t.Helper()
	encoded, err := repofiles.Read(t, "test/lab/githubapp/testdata/synthetic-app-key.pem")
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

const (
	parkedURL     = "https://parked.example.com/hook"
	temporaryHook = "https://temporary.example.com/webhooks/vcs/github_enterprise/integration"
)

var parkedHook = githubapp.HookConfig{URL: parkedURL, ContentType: "form", InsecureSSL: "0"}

// hookFixture is the App's hook configuration as GitHub would hold it.
type hookFixture struct {
	current  githubapp.HookConfig
	identity string
}

func (f *hookFixture) Identity() string { return f.identity }

func (f *hookFixture) Get(context.Context) (githubapp.HookConfig, error) { return f.current, nil }

func (f *hookFixture) Patch(_ context.Context, v githubapp.HookConfig) error {
	f.current = v
	return nil
}

func readyEnv(t *testing.T) map[string]string {
	t.Helper()
	encoded := syntheticKey(t)
	key, err := githubapp.DeriveAppKey("42", encoded)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		labrepo.EnvUser: "42", labrepo.EnvToken: string(encoded),
		githubapp.EnvAppID: "42", githubapp.EnvAppKey: string(encoded), githubapp.EnvReady: key.Readiness, githubapp.EnvParkedURL: parkedURL,
	}
}

func execute(t *testing.T, env map[string]string, hooks githubapp.Hooks, args ...string) (string, string, error) {
	t.Helper()
	load := func(c *cobra.Command) (Settings, error) {
		var s Settings
		if f := c.Flags().Lookup("secret-file"); f != nil {
			s.SecretFile = f.Value.String()
		}
		if f := c.Flags().Lookup("journal-directory"); f != nil {
			s.JournalDirectory = f.Value.String()
		}
		if f := c.Flags().Lookup("parked"); f != nil {
			s.Parked = f.Value.String() == "true"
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

func noHooks(t *testing.T) githubapp.Hooks {
	return func(string, []byte) (githubapp.AppHooks, error) {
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
	key, _ := githubapp.DeriveAppKey("42", []byte(env[githubapp.EnvAppKey]))
	want := "Public key fingerprint: " + key.Fingerprint + "\nSetup readiness: " + key.Readiness +
		"\nThe derived secret is only in the requested private file. Configure the dedicated App manually, then record readiness.\n"
	if out != want {
		t.Errorf("app secret printed %q; want %q", out, want)
	}
	data, err := repofiles.Read(t, path)
	if err != nil || string(data) != key.Secret()+"\n" {
		t.Error("the secret file does not hold the derived secret")
	}
	if _, _, err := execute(t, env, noHooks(t), "secret"); !errors.Is(err, githubapp.ErrHook) || !strings.Contains(err.Error(), "--secret-file") {
		t.Errorf("app secret without --secret-file = %v", err)
	}
	env[labrepo.EnvToken] = "not a key " + env[labrepo.EnvToken]
	if _, _, err := execute(t, env, noHooks(t), "secret", "--secret-file", filepath.Join(t.TempDir(), "s")); !errors.Is(err, githubapp.ErrAppKey) {
		t.Errorf("app secret of a bad key = %v", err)
	}
}

func TestUnitAppCheckNamesTheVariableAtFault(t *testing.T) {
	if _, _, err := execute(t, readyEnv(t), noHooks(t), "check"); err != nil {
		t.Fatalf("a ready App failed its check: %v", err)
	}
	for name, change := range map[string]func(map[string]string){
		githubapp.EnvAppID:     func(e map[string]string) { delete(e, githubapp.EnvAppID) },
		githubapp.EnvAppKey:    func(e map[string]string) { e[githubapp.EnvAppKey] = "" },
		githubapp.EnvReady:     func(e map[string]string) { delete(e, githubapp.EnvReady) },
		githubapp.EnvParkedURL: func(e map[string]string) { delete(e, githubapp.EnvParkedURL) },
	} {
		env := readyEnv(t)
		change(env)
		_, _, err := execute(t, env, noHooks(t), "check")
		if !errors.Is(err, githubapp.ErrNotReady) || err.Error() != githubapp.ErrNotReady.Error()+": "+name+" is not set" {
			t.Errorf("without %s: %v", name, err)
		}
	}
	for want, change := range map[string]func(map[string]string){
		"not a valid App key":      func(e map[string]string) { e[githubapp.EnvAppID] = "0" },
		"the App's setup is stale": func(e map[string]string) { e[githubapp.EnvReady] = "v1:stale" },
		githubapp.EnvParkedURL + " is not an https URL": func(e map[string]string) {
			e[githubapp.EnvParkedURL] = "http://parked.example.com/hook"
		},
	} {
		env := readyEnv(t)
		change(env)
		_, _, err := execute(t, env, noHooks(t), "check")
		if !errors.Is(err, githubapp.ErrNotReady) || !strings.Contains(err.Error(), want) {
			t.Errorf("check = %v; want it to name %q", err, want)
		}
		for _, value := range []string{env[githubapp.EnvAppKey], "BEGIN", env[githubapp.EnvReady], env[githubapp.EnvParkedURL]} {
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
	key, err := githubapp.DeriveAppKey("42", syntheticKey(t))
	if err != nil {
		t.Fatal(err)
	}
	f := &hookFixture{current: parkedHook, identity: key.Readiness}
	if _, err := githubapp.LeaseHook(t.Context(), f, key, key.Readiness, parkedHook, temporaryHook, filepath.Join(dir, "app-hook-1.json")); err != nil {
		t.Fatal(err)
	}
	var gotID string
	hooks := func(appID string, key []byte) (githubapp.AppHooks, error) {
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
	if _, _, err := execute(t, env, noHooks(t), "restore"); !errors.Is(err, githubapp.ErrHook) || !strings.Contains(err.Error(), "--journal-directory") {
		t.Errorf("restore without --journal-directory = %v", err)
	}
	if err := githubapp.RestoreAll(t.Context(), "[", noHooks(t), "42", nil); !errors.Is(err, githubapp.ErrHook) {
		t.Errorf("githubapp.RestoreAll of a bad pattern = %v", err)
	}
}

func TestUnitAppRestoreScrubsCredentialsFromItsError(t *testing.T) {
	env := readyEnv(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app-hook-1.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	key, _ := githubapp.DeriveAppKey("42", []byte(env[githubapp.EnvAppKey]))
	hooks := func(string, []byte) (githubapp.AppHooks, error) {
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

func TestUnitRestoreParkedParksTheHookWithoutAJournal(t *testing.T) {
	f := &hookFixture{current: githubapp.HookConfig{URL: temporaryHook, ContentType: "json", InsecureSSL: "0"}}
	var appID string
	hooks := func(id string, _ []byte) (githubapp.AppHooks, error) { appID = id; return f, nil }
	if _, _, err := execute(t, readyEnv(t), hooks, "restore", "--parked"); err != nil {
		t.Fatal(err)
	}
	want, _ := githubapp.ParkingConfig(parkedURL)
	if f.current != want || appID != "42" {
		t.Errorf("the hook is %+v after parking App %q; want %+v", f.current, appID, want)
	}
	env := readyEnv(t)
	env[githubapp.EnvParkedURL] = "http://parked.example.com/hook"
	if _, _, err := execute(t, env, noHooks(t), "restore", "--parked"); err == nil || !strings.Contains(err.Error(), githubapp.EnvParkedURL) {
		t.Errorf("an http parked URL = %v", err)
	}
	failing := func(string, []byte) (githubapp.AppHooks, error) { return nil, errors.New("no client") }
	if _, _, err := execute(t, readyEnv(t), failing, "restore", "--parked"); err == nil {
		t.Error("a failed hook client parked")
	}
}

func TestUnitRestoreRequiresExactlyOneOfJournalDirectoryAndParked(t *testing.T) {
	for _, args := range [][]string{{"restore"}, {"restore", "--parked", "--journal-directory", t.TempDir()}} {
		_, _, err := execute(t, readyEnv(t), noHooks(t), args...)
		if !errors.Is(err, githubapp.ErrHook) || !strings.Contains(err.Error(), "--journal-directory") || !strings.Contains(err.Error(), "--parked") {
			t.Errorf("%v = %v; want both flags named", args, err)
		}
	}
}

func TestUnitRestoreParkedNamesTheUnsetVariable(t *testing.T) {
	for _, name := range []string{githubapp.EnvAppID, githubapp.EnvAppKey, githubapp.EnvParkedURL} {
		env := readyEnv(t)
		delete(env, name)
		_, _, err := execute(t, env, noHooks(t), "restore", "--parked")
		if !errors.Is(err, githubapp.ErrHook) || !strings.Contains(err.Error(), name+" is not set") {
			t.Errorf("without %s: %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "BEGIN") {
			t.Errorf("without %s the error carries a key: %v", name, err)
		}
	}
}
