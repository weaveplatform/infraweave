package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"golang.org/x/crypto/bcrypt"

	"github.com/weaveplatform/infraweave/internal/devtools/lab"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/githubapp"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/internal/platform/private"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

type result struct {
	out string
	err error
}

func execute(cmd *cobra.Command, stdin string, args ...string) result {
	var out bytes.Buffer
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return result{out.String(), err}
}

func old(t *testing.T, stdin string, args ...string) result {
	t.Helper()
	return execute(newCommand(os.Getenv, noHooks(t), noTool(t)), stdin, args...)
}

func current(stdin string, args ...string) result {
	return execute(lab.NewRoot(), stdin, args...)
}

func noHooks(t *testing.T) githubapp.Hooks {
	return func(string, []byte) (githubapp.AppHooks, error) {
		t.Error("a command reached GitHub")
		return nil, errors.New("unexpected")
	}
}

func noTool(t *testing.T) tunnel.Tool {
	return func(context.Context, string) (string, func(context.Context) error, error) {
		t.Error("a command fetched cloudflared")
		return "", nil, errors.New("unexpected")
	}
}

func syntheticKey(t *testing.T) string {
	t.Helper()
	data, err := repofiles.Read(t, "internal/devtools/lab/githubapp/testdata/synthetic-app-key.pem")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestUnitHashPasswordAndPasswordHashPrintTheSameHashes(t *testing.T) {
	for _, tc := range []struct{ oldScheme, newScheme string }{{"break-glass", "pbkdf2"}, {"dex", "bcrypt"}} {
		was := old(t, "correct horse\n", "hash-password", "--scheme", tc.oldScheme)
		now := current("correct horse\n", "password", "hash", "--scheme", tc.newScheme)
		if was.err != nil || now.err != nil {
			t.Fatalf("%s: %v, %v", tc.newScheme, was.err, now.err)
		}
		wasHash, nowHash := strings.TrimSpace(was.out), strings.TrimSpace(now.out)
		if strings.Count(now.out, "\n") != 1 || len(wasHash) != len(nowHash) || strings.Count(wasHash, "$") != strings.Count(nowHash, "$") {
			t.Errorf("%s printed %q; hash-password printed %q", tc.newScheme, now.out, was.out)
		}
		if tc.newScheme == "bcrypt" {
			for _, h := range []string{wasHash, nowHash} {
				if err := bcrypt.CompareHashAndPassword([]byte(h), []byte("correct horse")); err != nil {
					t.Errorf("bcrypt hash %q does not verify", h)
				}
			}
		} else if !strings.HasPrefix(nowHash, "$pbkdf2-sha256$") || !strings.HasPrefix(wasHash, "$pbkdf2-sha256$") {
			t.Errorf("pbkdf2 hashes %q and %q", wasHash, nowHash)
		}
	}
	if r := old(t, "x\n", "hash-password", "--scheme", "pbkdf2"); !errors.Is(r.err, errScheme) {
		t.Errorf("hash-password --scheme pbkdf2 = %v", r.err)
	}
}

func TestUnitAppSetupAndAppSecretWriteTheSameFileAndOutput(t *testing.T) {
	t.Setenv("INFRAWEAVE_TEST_VCS_USER", "42")
	t.Setenv("INFRAWEAVE_TEST_VCS_TOKEN", syntheticKey(t))
	dir := t.TempDir()
	was := old(t, "", "app-setup", "--secret-file", filepath.Join(dir, "old"))
	now := current("", "app", "secret", "--secret-file", filepath.Join(dir, "new"))
	if was.err != nil || now.err != nil || was.out != now.out || !strings.Contains(now.out, "Setup readiness: v1:") {
		t.Fatalf("app-setup %q, %v; app secret %q, %v", was.out, was.err, now.out, now.err)
	}
	wasFile, err := repofiles.Read(t, filepath.Join(dir, "old"))
	if err != nil {
		t.Fatal(err)
	}
	nowFile, err := repofiles.Read(t, filepath.Join(dir, "new"))
	if err != nil || !bytes.Equal(wasFile, nowFile) {
		t.Errorf("the secret files differ: %v", err)
	}
}

func TestUnitAppReadinessAndAppCheckAgree(t *testing.T) {
	key := syntheticKey(t)
	derived, err := githubapp.DeriveAppKey("42", []byte(key))
	if err != nil {
		t.Fatal(err)
	}
	ready := map[string]string{
		"LAB_GITHUB_APP_ID": "42", "LAB_GITHUB_APP_PRIVATE_KEY": key,
		"INFRAWEAVE_LAB_GITHUB_READY": derived.Readiness, "INFRAWEAVE_LAB_GITHUB_PARKED_URL": "https://parked.example.com/hook",
	}
	for name, change := range map[string]func(map[string]string){
		"ready":       func(map[string]string) {},
		"no App ID":   func(e map[string]string) { e["LAB_GITHUB_APP_ID"] = "" },
		"no key":      func(e map[string]string) { e["LAB_GITHUB_APP_PRIVATE_KEY"] = "" },
		"bad key":     func(e map[string]string) { e["LAB_GITHUB_APP_PRIVATE_KEY"] = "not a key" },
		"no ready":    func(e map[string]string) { e["INFRAWEAVE_LAB_GITHUB_READY"] = "" },
		"stale ready": func(e map[string]string) { e["INFRAWEAVE_LAB_GITHUB_READY"] = "v1:stale" },
		"no parked":   func(e map[string]string) { e["INFRAWEAVE_LAB_GITHUB_PARKED_URL"] = "" },
		"bad parked":  func(e map[string]string) { e["INFRAWEAVE_LAB_GITHUB_PARKED_URL"] = "http://parked.example.com" },
	} {
		env := map[string]string{}
		for k, v := range ready {
			env[k] = v
		}
		change(env)
		for k, v := range env {
			t.Setenv(k, v)
		}
		was := old(t, "", "app-readiness")
		now := current("", "app", "check")
		if (was.err == nil) != (name == "ready") || (now.err == nil) != (was.err == nil) || was.out != "" || now.out != "" {
			t.Errorf("%s: app-readiness %v; app check %v", name, was.err, now.err)
		}
		if now.err != nil && strings.Contains(now.err.Error(), "PRIVATE KEY") {
			t.Errorf("%s: app check printed the key", name)
		}
	}
}

func TestUnitRestoreAppAndAppRestoreAgreeOnAnEmptyJournal(t *testing.T) {
	dir := t.TempDir()
	was := old(t, "", "restore-app", "--journal-directory", dir)
	now := execute(githubapp.NewCommand(func(c *cobra.Command) (githubapp.Settings, error) {
		d, err := c.Flags().GetString("journal-directory")
		return githubapp.Settings{JournalDirectory: d}, err
	}, os.Getenv, noHooks(t)), "", "restore", "--journal-directory", dir)
	if was.err != nil || now.err != nil || was.out != "" || now.out != "" {
		t.Errorf("restore-app %v; app restore %v", was.err, now.err)
	}
	if was, now := old(t, "", "restore-app"), current("", "app", "restore"); !errors.Is(was.err, githubapp.ErrHook) || !errors.Is(now.err, githubapp.ErrHook) {
		t.Errorf("without a directory: restore-app %v; app restore %v", was.err, now.err)
	}
}

func writeSession(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := private.Restrict(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnitTunnelURLAndTunnelURLPrintTheSameURL(t *testing.T) {
	id := strings.Repeat("d", 32)
	dir := t.TempDir()
	writeSession(t, dir, map[string]string{
		"session.json": `{"id":"` + id + `"}`,
		"ready.json":   `{"id":"` + id + `","url":"https://parity.trycloudflare.com"}`,
	})
	was := old(t, "", "tunnel-url", "--session-directory", dir)
	now := current("", "tunnel", "url", "--session-directory", dir)
	if was.err != nil || now.err != nil || was.out != now.out || now.out != "https://parity.trycloudflare.com\n" {
		t.Errorf("tunnel-url %q, %v; tunnel url %q, %v", was.out, was.err, now.out, now.err)
	}
}

func TestUnitATunnelThatDidNotOpenFailsBothURLsAndNeedsNoStop(t *testing.T) {
	id := strings.Repeat("e", 32)
	dir := t.TempDir()
	writeSession(t, dir, map[string]string{
		"session.json": `{"id":"` + id + `"}`,
		"result.json":  `{"id":"` + id + `","ready":false,"requested":false,"success":false}`,
	})
	was := old(t, "", "tunnel-url", "--session-directory", dir)
	now := current("", "tunnel", "url", "--session-directory", dir)
	if !errors.Is(was.err, tunnel.ErrTunnel) || !errors.Is(now.err, tunnel.ErrTunnel) || !strings.Contains(now.err.Error(), "45s") {
		t.Errorf("tunnel-url %v; tunnel url %v", was.err, now.err)
	}
	if was, now := old(t, "", "stop-tunnel", "--session-directory", dir), current("", "tunnel", "stop", "--session-directory", dir); was.err != nil || now.err != nil {
		t.Errorf("stop-tunnel %v; tunnel stop %v", was.err, now.err)
	}
}

func TestUnitPKIAndTLSIssueWriteTheSameFiles(t *testing.T) {
	root := t.TempDir()
	was := old(t, "", "pki", "--directory", filepath.Join(root, "old"))
	now := current("", "tls", "issue", "--directory", filepath.Join(root, "new"))
	if was.err != nil || now.err != nil || was.out != "" || now.out != "" {
		t.Fatalf("pki %v; tls issue %v", was.err, now.err)
	}
	for _, name := range []string{"gitea-ca.pem", "gitea-cert.pem", "gitea-key.pem"} {
		a, errA := os.Stat(filepath.Join(root, "old", name))
		b, errB := os.Stat(filepath.Join(root, "new", name))
		if errA != nil || errB != nil || a.Mode() != b.Mode() {
			t.Errorf("%s: %v %v", name, errA, errB)
		}
	}
	entries, err := os.ReadDir(filepath.Join(root, "new"))
	if err != nil || len(entries) != 3 {
		t.Errorf("tls issue wrote %d files, %v", len(entries), err)
	}
	was = old(t, "", "pki", "--directory", filepath.Join(root, "old"))
	now = current("", "tls", "issue", "--directory", filepath.Join(root, "new"))
	if was.err == nil || now.err == nil {
		t.Error("an existing fixture was replaced")
	}
}

func TestUnitInstallTunnelAndTunnelInstallCopyTheSameTool(t *testing.T) {
	source := filepath.Join(t.TempDir(), "cloudflared")
	if err := os.WriteFile(source, []byte("pinned"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := func(context.Context, string) (string, func(context.Context) error, error) { return source, nil, nil }
	dir := t.TempDir()
	was := execute(newCommand(os.Getenv, noHooks(t), tool), "", "install-tunnel", "--destination", filepath.Join(dir, "old"))
	now := execute(tunnel.NewCommand(func(c *cobra.Command) (tunnel.Settings, error) {
		d, err := c.Flags().GetString("destination")
		return tunnel.Settings{Destination: d}, err
	}, tool), "", "install", "--destination", filepath.Join(dir, "new"))
	if (was.err == nil) != (runtime.GOOS == "linux") || (now.err == nil) != (was.err == nil) {
		t.Fatalf("install-tunnel %v; tunnel install %v", was.err, now.err)
	}
	if runtime.GOOS == "linux" {
		a, errA := repofiles.Read(t, filepath.Join(dir, "old"))
		b, errB := repofiles.Read(t, filepath.Join(dir, "new"))
		if errA != nil || errB != nil || !bytes.Equal(a, b) {
			t.Errorf("the installed tools differ: %v %v", errA, errB)
		}
	}
}
