package hostedvcsproviders_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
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
	case "refused":
		fmt.Fprintln(os.Stderr, "failed to request quick Tunnel: 429 Too Many Requests")
		os.Exit(1)
	}
}

func fixtureTunnel(t *testing.T, mode string) hostedvcsproviders.QuickTunnel {
	t.Helper()
	return sessionsTunnel(t, mode)
}

// sessionsTunnel runs the fixture in each mode in turn, one per session,
// and the last mode for every session after them; it waits without
// waiting.
func sessionsTunnel(t *testing.T, modes ...string) hostedvcsproviders.QuickTunnel {
	t.Helper()
	sessions := 0
	tool := filepath.Join(t.TempDir(), "cloudflared")
	if err := os.WriteFile(tool, []byte("cloudflared"), 0o600); err != nil {
		t.Fatal(err)
	}
	return hostedvcsproviders.QuickTunnel{
		GOOS: "linux",
		Tool: func(context.Context, string) (string, func(context.Context) error, error) { return tool, nil, nil },
		Process: func(ctx context.Context, _, _, _ string) (*exec.Cmd, error) {
			mode := modes[min(sessions, len(modes)-1)]
			sessions++
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestUnitQuickTunnelFixture$")
			cmd.Env = append(os.Environ(), envTunnelFixture+"="+mode)
			return cmd, nil
		},
		Wait: func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
	}
}

// trycloudflare.com refuses quick tunnels for a while once asked for
// many: cloudflared exits without a URL, and a later session opens.
func TestUnitAQuickTunnelRefusedAtFirstOpensOnALaterSession(t *testing.T) {
	q := sessionsTunnel(t, "refused", "refused", "ready")
	var waits []time.Duration
	q.Wait = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	public, stop, err := q.Open(t.Context(), t.TempDir(), "http://127.0.0.1:8765")
	if err != nil || public != "https://unit-vcs.trycloudflare.com" {
		t.Fatalf("Open = %q, %v", public, err)
	}
	if err := stop(t.Context()); err != nil {
		t.Errorf("stop = %v", err)
	}
	if want := []time.Duration{hostedvcsproviders.TunnelBackoff, 2 * hostedvcsproviders.TunnelBackoff}; !slices.Equal(waits, want) {
		t.Errorf("waits = %v, want %v", waits, want)
	}
}

func TestUnitAQuickTunnelRefusedEverySessionFailsNamingHowItEnded(t *testing.T) {
	_, _, err := sessionsTunnel(t, "refused").Open(t.Context(), t.TempDir(), "http://127.0.0.1:8765")
	if !errors.Is(err, tunnel.ErrUnopened) || !strings.Contains(err.Error(), fmt.Sprintf("after %d sessions", hostedvcsproviders.TunnelAttempts)) ||
		!strings.Contains(err.Error(), "exit status 1") || strings.Contains(err.Error(), "429") {
		t.Errorf("a tunnel refused every session = %v", err)
	}
	ended, cancel := context.WithCancel(t.Context())
	q := sessionsTunnel(t, "refused")
	q.Wait = func(context.Context, time.Duration) error { cancel(); return errStep }
	if _, _, err := q.Open(ended, t.TempDir(), "http://127.0.0.1:8765"); !errors.Is(err, errStep) || !errors.Is(err, tunnel.ErrUnopened) {
		t.Errorf("a wait that ends = %v", err)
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
	if err := (hostedvcsproviders.QuickTunnel{}).Stop(t.Context(), dir); err != nil {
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
		if _, _, err := (hostedvcsproviders.QuickTunnel{}).Open(t.Context(), t.TempDir(), "http://127.0.0.1:8765"); !errors.Is(err, tunnel.ErrTunnel) {
			t.Errorf("cloudflared on %s = %v", runtime.GOOS, err)
		}
	}
	if err := (hostedvcsproviders.QuickTunnel{}).Stop(t.Context(), t.TempDir()); !errors.Is(err, tunnel.ErrTunnel) {
		t.Errorf("stopping no session = %v", err)
	}
}
