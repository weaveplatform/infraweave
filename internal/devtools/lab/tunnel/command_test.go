package tunnel

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func execute(t *testing.T, tool Tool, args ...string) (string, error) {
	t.Helper()
	load := func(c *cobra.Command) (Settings, error) {
		var s Settings
		for name, field := range map[string]*string{"destination": &s.Destination, "binary": &s.Binary, "origin": &s.Origin, "session-directory": &s.SessionDirectory} {
			if f := c.Flags().Lookup(name); f != nil {
				*field = f.Value.String()
			}
		}
		if c.Flags().Lookup("wait") != nil {
			wait, err := c.Flags().GetDuration("wait")
			if err != nil {
				return s, err
			}
			s.Wait = wait
		}
		return s, nil
	}
	cmd := NewCommand(load, tool)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func readySession(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	id := strings.Repeat("c", 32)
	if err := writePrivateJSON(filepath.Join(dir, "session.json"), tunnelSession{ID: id}); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateJSON(filepath.Join(dir, "ready.json"), tunnelReady{ID: id, URL: "https://unit-proof.trycloudflare.com"}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestUnitTunnelURLPrintsTheOpenTunnel(t *testing.T) {
	out, err := execute(t, nil, "url", "--session-directory", readySession(t))
	if err != nil || out != "https://unit-proof.trycloudflare.com\n" {
		t.Errorf("tunnel url = %q, %v", out, err)
	}
}

func TestUnitTunnelURLWaitsForTheTunnelToOpen(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	trigger := filepath.Join(t.TempDir(), "exit")
	done := make(chan error, 1)
	go func() { done <- Run(ctx, tunnelFixture(ctx, "ready", trigger), dir) }()
	if got, err := URL(t.Context(), dir, DefaultWait); err != nil || got != "https://unit-proof.trycloudflare.com" {
		t.Fatalf("URL = %q, %v", got, err)
	}
	if err := Stop(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestUnitTunnelURLFailsNamingHowCloudflaredEndedBeforeItOpened(t *testing.T) {
	dir := t.TempDir()
	if err := Run(t.Context(), tunnelFixture(t.Context(), "invalid", ""), dir); !errors.Is(err, ErrTunnel) {
		t.Fatalf("Run of a tunnel that never opens = %v", err)
	}
	_, err := execute(t, nil, "url", "--session-directory", dir)
	if !errors.Is(err, ErrUnopened) || !strings.Contains(err.Error(), "cloudflared ended exit status 0 before it printed") ||
		strings.Contains(err.Error(), "private-native-error") {
		t.Errorf("tunnel url = %v", err)
	}
}

func TestUnitTunnelURLFailsNamingTheBoundWhenTheTunnelDoesNotOpen(t *testing.T) {
	dir := t.TempDir()
	id := strings.Repeat("c", 32)
	for name, value := range map[string]any{"session.json": tunnelSession{ID: id}, "result.json": tunnelResult{ID: id}} {
		if err := writePrivateJSON(filepath.Join(dir, name), value); err != nil {
			t.Fatal(err)
		}
	}
	_, err := execute(t, nil, "url", "--session-directory", dir)
	if !errors.Is(err, ErrUnopened) || !strings.Contains(err.Error(), "did not open within its 45s bound") {
		t.Errorf("tunnel url = %v", err)
	}
}

// A session that ended leaves its directory to a new one once Reset;
// one without a result may still run, and keeps it.
func TestUnitResetClearsOnlyAnEndedSession(t *testing.T) {
	dir := t.TempDir()
	if err := Run(t.Context(), tunnelFixture(t.Context(), "invalid", ""), dir); !errors.Is(err, ErrTunnel) {
		t.Fatalf("Run of a tunnel that never opens = %v", err)
	}
	if err := Reset(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range sessionFiles {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s survived the reset", name)
		}
	}
	if err := Run(t.Context(), tunnelFixture(t.Context(), "invalid", ""), dir); !errors.Is(err, ErrTunnel) {
		t.Fatalf("a second Run = %v", err)
	}
	if _, err := URL(t.Context(), dir, 0); !errors.Is(err, ErrUnopened) {
		t.Errorf("the second session = %v", err)
	}
	if err := Reset(readySession(t)); !errors.Is(err, ErrTunnel) {
		t.Errorf("Reset of a session without a result = %v", err)
	}
	if err := Reset(t.TempDir()); !errors.Is(err, ErrTunnel) {
		t.Errorf("Reset of no session = %v", err)
	}
}

func TestUnitTunnelURLWaitsSixtySecondsByDefault(t *testing.T) {
	url, _, err := NewCommand(nil, nil).Find([]string{"url"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := url.Flags().GetDuration("wait"); err != nil || got != DefaultWait || DefaultWait != 60*time.Second {
		t.Errorf("--wait defaults to %s, %v; DefaultWait is %s", got, err, DefaultWait)
	}
}

func TestUnitTunnelURLFailsNamingAnExplicitWait(t *testing.T) {
	start := time.Now()
	_, err := execute(t, nil, "url", "--session-directory", t.TempDir(), "--wait", "100ms")
	if !errors.Is(err, ErrTunnel) || !strings.Contains(err.Error(), "did not open within the 100ms wait") {
		t.Errorf("tunnel url --wait 100ms = %v", err)
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond || elapsed > 10*time.Second {
		t.Errorf("tunnel url --wait 100ms took %s", elapsed)
	}
}

func TestUnitTunnelURLWithAZeroWaitChecksOnce(t *testing.T) {
	out, err := execute(t, nil, "url", "--session-directory", readySession(t), "--wait", "0")
	if err != nil || out != "https://unit-proof.trycloudflare.com\n" {
		t.Errorf("tunnel url --wait 0 of an open tunnel = %q, %v", out, err)
	}
	if _, err := execute(t, nil, "url", "--session-directory", t.TempDir(), "--wait", "0"); !errors.Is(err, ErrTunnel) ||
		!strings.Contains(err.Error(), "did not open within the 0s wait") {
		t.Errorf("tunnel url --wait 0 of an unopened tunnel = %v", err)
	}
	if _, err := execute(t, nil, "url", "--session-directory", t.TempDir(), "--wait", "-1s"); !errors.Is(err, ErrTunnel) ||
		!strings.Contains(err.Error(), "negative") {
		t.Errorf("tunnel url --wait -1s = %v", err)
	}
}

func TestUnitTunnelURLFailsWhenTheTunnelEnded(t *testing.T) {
	dir := readySession(t)
	id := strings.Repeat("c", 32)
	if err := writePrivateJSON(filepath.Join(dir, "result.json"), tunnelResult{ID: id, Ready: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := URL(t.Context(), dir, DefaultWait); !errors.Is(err, ErrTunnel) || !strings.Contains(err.Error(), "opened and then ended") {
		t.Errorf("URL of an ended tunnel = %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "result.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "result.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "result.json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if _, err := URL(t.Context(), dir, DefaultWait); !errors.Is(err, ErrTunnel) {
			t.Errorf("URL of a shared result = %v", err)
		}
	}
}

func TestUnitTunnelCommandsNameTheMissingFlag(t *testing.T) {
	for _, tc := range []struct {
		args []string
		flag string
	}{
		{[]string{"run", "--origin", "http://127.0.0.1:1", "--session-directory", "x"}, "--binary"},
		{[]string{"run", "--binary", "b", "--session-directory", "x"}, "--origin"},
		{[]string{"run", "--binary", "b", "--origin", "http://127.0.0.1:1"}, "--session-directory"},
		{[]string{"url"}, "--session-directory"},
		{[]string{"stop"}, "--session-directory"},
	} {
		if _, err := execute(t, nil, tc.args...); !errors.Is(err, ErrTunnel) || !strings.Contains(err.Error(), tc.flag) {
			t.Errorf("%v = %v; want it to name %s", tc.args, err, tc.flag)
		}
	}
	if _, err := execute(t, nil, "run", "--binary", "b", "--origin", "http://example.com:80", "--session-directory", t.TempDir()); !errors.Is(err, ErrTunnel) {
		t.Errorf("run with a remote origin = %v", err)
	}
	if out, err := execute(t, nil); err != nil || !strings.Contains(out, "install") {
		t.Errorf("tunnel alone = %q, %v", out, err)
	}
}

func TestUnitTunnelCommandsStopOnALoadFailure(t *testing.T) {
	want := errors.New("config")
	for _, sub := range []string{"install", "run", "url", "stop"} {
		cmd := NewCommand(func(*cobra.Command) (Settings, error) { return Settings{}, want }, nil)
		cmd.SetArgs([]string{sub})
		if err := cmd.Execute(); !errors.Is(err, want) {
			t.Errorf("%s = %v", sub, err)
		}
	}
}

func TestUnitTunnelRunAndStopThroughTheCommands(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	process := tunnelFixture(ctx, "ready", "")
	done := make(chan error, 1)
	go func() { done <- Run(ctx, process, dir) }()
	if out, err := execute(t, nil, "url", "--session-directory", dir); err != nil || out != "https://unit-proof.trycloudflare.com\n" {
		t.Fatalf("tunnel url = %q, %v", out, err)
	}
	if _, err := execute(t, nil, "stop", "--session-directory", dir); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func fakeTool(t *testing.T, content string, released *bool) Tool {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cloudflared")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return func(_ context.Context, arch string) (string, func(context.Context) error, error) {
		if arch != runtime.GOARCH {
			t.Errorf("arch = %s", arch)
		}
		return path, func(context.Context) error { *released = true; return nil }, nil
	}
}

func TestUnitInstallCopiesTheToolToANewExecutable(t *testing.T) {
	var released bool
	destination := filepath.Join(t.TempDir(), "cloudflared")
	if err := Install(t.Context(), fakeTool(t, "binary", &released), "linux", runtime.GOARCH, destination); err != nil {
		t.Fatal(err)
	}
	data, err := repofiles.Read(t, destination)
	if err != nil || string(data) != "binary" || !released {
		t.Errorf("installed %q, %v; released %v", data, err, released)
	}
	if info, err := os.Stat(destination); runtime.GOOS != "windows" && (err != nil || info.Mode().Perm() != 0o700) {
		t.Errorf("mode = %v, %v", info.Mode(), err)
	}
	if err := Install(t.Context(), fakeTool(t, "other", &released), "linux", runtime.GOARCH, destination); !errors.Is(err, ErrTunnel) {
		t.Errorf("Install over an existing file = %v", err)
	}
}

func TestUnitInstallRefusesWhatItCannotInstall(t *testing.T) {
	var released bool
	tool := fakeTool(t, "binary", &released)
	if err := Install(t.Context(), tool, "darwin", "arm64", filepath.Join(t.TempDir(), "c")); !errors.Is(err, ErrTunnel) || !strings.Contains(err.Error(), "Linux") || released {
		t.Errorf("Install on darwin = %v", err)
	}
	if err := Install(t.Context(), tool, "linux", runtime.GOARCH, ""); !errors.Is(err, ErrTunnel) || !strings.Contains(err.Error(), "--destination") {
		t.Errorf("Install without a destination = %v", err)
	}
	failing := func(context.Context, string) (string, func(context.Context) error, error) {
		return "", func(context.Context) error { return errors.New("busy") }, errors.New("checksum mismatch")
	}
	err := Install(t.Context(), failing, "linux", runtime.GOARCH, filepath.Join(t.TempDir(), "c"))
	if !errors.Is(err, ErrTunnel) || !strings.Contains(err.Error(), "checksum mismatch") || !strings.Contains(err.Error(), "busy") {
		t.Errorf("Install of a failed fetch = %v", err)
	}
	missing := func(context.Context, string) (string, func(context.Context) error, error) {
		return filepath.Join(t.TempDir(), "missing"), nil, nil
	}
	if err := Install(t.Context(), missing, "linux", runtime.GOARCH, filepath.Join(t.TempDir(), "c")); !errors.Is(err, ErrTunnel) {
		t.Errorf("Install of a missing tool = %v", err)
	}
	if _, err := execute(t, tool, "install"); !errors.Is(err, ErrTunnel) {
		t.Errorf("tunnel install without a destination = %v", err)
	}
}

func waitSession(t *testing.T, dir string) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			var s tunnelSession
			if readPrivateJSON(filepath.Join(dir, "session.json"), &s) == nil {
				return
			}
		case <-deadline.C:
			t.Fatal("the session never started")
		}
	}
}

func TestUnitTunnelStoppedBeforeItOpensDidNotOpen(t *testing.T) {
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() { done <- Run(t.Context(), tunnelFixture(t.Context(), "silent", ""), dir) }()
	waitSession(t, dir)
	if err := Stop(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("a requested stop before opening = %v", err)
	}
	if _, err := URL(t.Context(), dir, DefaultWait); !errors.Is(err, ErrTunnel) || !strings.Contains(err.Error(), "did not open") {
		t.Errorf("URL of a tunnel stopped before it opened = %v", err)
	}
}

func TestUnitTunnelCancelledBeforeItOpensFails(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, tunnelFixture(ctx, "silent", ""), dir) }()
	waitSession(t, dir)
	cancel()
	if err := <-done; !errors.Is(err, ErrTunnel) {
		t.Errorf("Run cancelled before opening = %v", err)
	}
}
