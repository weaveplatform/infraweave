package vcsplatform_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform"
)

const envTunnelFixture = "INFRAWEAVE_UNIT_VCS_TUNNEL"

// TestUnitQuickTunnelFixture is the cloudflared child of the tests, never a
// network tunnel: it prints a quick tunnel's URL and runs until it is
// stopped, or exits at once without one.
func TestUnitQuickTunnelFixture(t *testing.T) {
	switch os.Getenv(envTunnelFixture) {
	case "":
		return
	case "ready":
		fmt.Fprintln(os.Stderr, "| https://unit-vcs.trycloudflare.com |")
		<-time.After(time.Hour)
	}
}

func fixtureTunnel(t *testing.T, mode string) vcsplatform.QuickTunnel {
	t.Helper()
	tool := filepath.Join(t.TempDir(), "cloudflared")
	if err := os.WriteFile(tool, []byte("cloudflared"), 0o600); err != nil {
		t.Fatal(err)
	}
	return vcsplatform.QuickTunnel{
		GOOS: "linux",
		Tool: func(context.Context, string) (string, func(context.Context) error, error) { return tool, nil, nil },
		Process: func(ctx context.Context, _, _, _ string) (*exec.Cmd, error) {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestUnitQuickTunnelFixture$")
			cmd.Env = append(os.Environ(), envTunnelFixture+"="+mode)
			return cmd, nil
		},
	}
}

func TestUnitTheQuickTunnelOpensAndStops(t *testing.T) {
	dir := t.TempDir()
	public, stop, err := fixtureTunnel(t, "ready").Open(t.Context(), dir, "http://127.0.0.1:8765")
	if err != nil || public != "https://unit-vcs.trycloudflare.com" {
		t.Fatalf("Open = %q, %v", public, err)
	}
	if err := stop(t.Context()); err != nil {
		t.Errorf("stop = %v", err)
	}
	if err := (vcsplatform.QuickTunnel{}).Stop(t.Context(), dir); err != nil {
		t.Errorf("a second stop = %v", err)
	}
}

func TestUnitAQuickTunnelThatDoesNotOpenFailsOpen(t *testing.T) {
	if _, _, err := fixtureTunnel(t, "silent").Open(t.Context(), t.TempDir(), "http://127.0.0.1:8765"); !errors.Is(err, tunnel.ErrTunnel) {
		t.Errorf("a tunnel without a URL = %v", err)
	}
	q := fixtureTunnel(t, "ready")
	q.Process = func(context.Context, string, string, string) (*exec.Cmd, error) { return nil, tunnel.ErrTunnel }
	if _, _, err := q.Open(t.Context(), t.TempDir(), "http://127.0.0.1:8765"); !errors.Is(err, tunnel.ErrTunnel) {
		t.Errorf("a child that cannot start = %v", err)
	}
	q.Tool = func(context.Context, string) (string, func(context.Context) error, error) { return "", nil, errStep }
	if _, _, err := q.Open(t.Context(), t.TempDir(), "http://127.0.0.1:8765"); !errors.Is(err, errStep) {
		t.Errorf("a cloudflared that cannot be fetched = %v", err)
	}
	if runtime.GOOS != "linux" {
		if _, _, err := (vcsplatform.QuickTunnel{}).Open(t.Context(), t.TempDir(), "http://127.0.0.1:8765"); !errors.Is(err, tunnel.ErrTunnel) {
			t.Errorf("cloudflared on %s = %v", runtime.GOOS, err)
		}
	}
	if err := (vcsplatform.QuickTunnel{}).Stop(t.Context(), t.TempDir()); !errors.Is(err, tunnel.ErrTunnel) {
		t.Errorf("stopping no session = %v", err)
	}
}
