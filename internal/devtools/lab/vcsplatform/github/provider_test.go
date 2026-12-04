package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

func TestUnitGitHubPreflightReadsAndVerifiesTheParkedHook(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encoded := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	setup, err := githubapp.DeriveAppKey("1", encoded)
	if err != nil {
		t.Fatal(err)
	}
	address := "https://hooks.example.test/parked"
	env := map[string]string{
		githubapp.EnvAppID: "1", githubapp.EnvAppKey: string(encoded), githubapp.EnvReady: setup.Readiness, githubapp.EnvParkedURL: address,
	}
	p := New(t.TempDir(), func(name string) string { return env[name] })
	client := &hookFixture{current: githubapp.HookConfig{URL: address, ContentType: "json", InsecureSSL: "0"}}
	p.hooks = func(string, []byte) (githubapp.AppHooks, error) { return client, nil }
	if err := p.checkApp(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := p.Check(t.Context()); runtime.GOOS == "linux" && err != nil || runtime.GOOS != "linux" && !errors.Is(err, tunnel.ErrTunnel) {
		t.Errorf("delivery prerequisites: %v", err)
	}
	var manifest deployment.VCSLab
	p.Manifest(&manifest)
	if manifest.GitHub == nil || manifest.GitHub.ParkedURL != address || manifest.GitHub.Ready != setup.Readiness {
		t.Errorf("App manifest = %+v", manifest.GitHub)
	}
	client.current.URL = "https://hooks.example.test/unknown"
	if err := p.checkApp(t.Context()); !errors.Is(err, githubapp.ErrHook) {
		t.Errorf("unparked App check = %v", err)
	}
	client.err = errors.New("the fixture has no live hook")
	if err := p.checkApp(t.Context()); !errors.Is(err, client.err) {
		t.Errorf("unreadable App hook check = %v", err)
	}
	p.hooks = func(string, []byte) (githubapp.AppHooks, error) { return nil, client.err }
	if err := p.checkApp(t.Context()); !errors.Is(err, client.err) {
		t.Errorf("unavailable App client = %v", err)
	}
	p.hooks = func(string, []byte) (githubapp.AppHooks, error) { return client, nil }
	delete(env, githubapp.EnvReady)
	if err := p.checkApp(t.Context()); !errors.Is(err, githubapp.ErrNotReady) {
		t.Errorf("unattested App check = %v", err)
	}
	if err := p.RestoreHooks(t.Context()); err != nil {
		t.Fatalf("cleanup of an App without leases: %v", err)
	}
	dir := filepath.Join(p.directory, "hooks")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app-hook-invalid.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.RestoreHooks(t.Context()); !errors.Is(err, githubapp.ErrHook) {
		t.Fatalf("invalid restoration journal was accepted: %v", err)
	}
}

type hookFixture struct {
	githubapp.AppHooks
	current githubapp.HookConfig
	err     error
}

func (h *hookFixture) Identity() string                                  { return "fixture-app" }
func (h *hookFixture) Get(context.Context) (githubapp.HookConfig, error) { return h.current, h.err }
