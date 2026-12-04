package hosted

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
)

func TestUnitHostedTunnelReportsReadinessAndJoinsItsChild(t *testing.T) {
	p := NewTunnel(t.TempDir(), nil)
	if err := p.Check(t.Context()); err != nil {
		if runtime.GOOS == "linux" || !errors.Is(err, tunnel.ErrTunnel) {
			t.Fatal(err)
		}
	}
	if runtime.GOOS == "windows" {
		t.Skip("the subprocess fixture is a Unix shell script")
	}
	for _, tt := range []struct {
		name, script string
		ready        bool
	}{
		{"ready", "printf 'https://fixture.trycloudflare.com\\n' >&2\nexec sleep 30\n", true},
		{"fails before ready", "exit 1\n", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "cloudflared-fixture")
			if err := os.WriteFile(file, []byte("#!/bin/sh\n"+tt.script), 0o700); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			fixture := NewTunnel(dir, func(context.Context, string) (string, func(context.Context) error, error) { return file, nil, nil })
			fixture.goos, fixture.arch = "linux", "amd64"
			if err := fixture.Check(t.Context()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = fixture.Down(context.Background()) })
			api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `[]`)
			}))
			t.Cleanup(api.Close)
			list, err := url.Parse(api.URL)
			if err != nil {
				t.Fatal(err)
			}
			repos := GitHubRepos("fixture", "test-token")
			repos.list, repos.client = list, api.Client()
			provider := &Provider{Tunnel: fixture, Repositories: repos}
			if err := provider.Up(t.Context()); err != nil {
				t.Fatal(err)
			}
			public, address, err := provider.Delivery(t.Context())
			if tt.ready && (err != nil || public != "https://fixture.trycloudflare.com" || address != "127.0.0.1:8765") {
				t.Fatalf("delivery = %s, %s, %v", public, address, err)
			}
			if !tt.ready && !errors.Is(err, tunnel.ErrTunnel) {
				t.Fatalf("the failed tunnel was eligible to deliver: %v", err)
			}
			if env := provider.RepositoryEnv(); len(env) != 0 {
				t.Error("the hosted delivery process injected repository credentials")
			}
			if err := provider.VerifyRemoved(t.Context(), [2]string{"one", "two"}); err != nil {
				t.Fatalf("verify empty hosted scope: %v", err)
			}
			if err := provider.Down(t.Context()); (err == nil) != tt.ready {
				t.Fatalf("tunnel terminal outcome = %v, started = %t", err, tt.ready)
			}
			if tt.ready {
				if err := NewTunnel(dir, nil).Down(t.Context()); err != nil {
					t.Fatalf("resume confirmed tunnel cleanup: %v", err)
				}
			}
		})
	}
}

func TestUnitHostedTunnelNeverAdoptsAFailedInstallDirectory(t *testing.T) {
	failed := errors.New("no pinned binary")
	p := NewTunnel(t.TempDir(), func(context.Context, string) (string, func(context.Context) error, error) {
		return "", nil, failed
	})
	p.goos, p.arch = "linux", "amd64"
	if err := p.Up(t.Context()); !errors.Is(err, failed) {
		t.Fatalf("tunnel installation = %v", err)
	}
	if err := p.Up(t.Context()); !errors.Is(err, os.ErrExist) {
		t.Fatalf("tunnel adopted the partial installation: %v", err)
	}
	if err := p.Down(t.Context()); err != nil {
		t.Fatalf("cleanup of an installation that started no process: %v", err)
	}
}
