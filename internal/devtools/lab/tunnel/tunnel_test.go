package tunnel

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/platform/private"
)

// TestUnitTunnelProcessFixture is a child-process fixture, never a network tunnel.
func TestUnitTunnelProcessFixture(t *testing.T) {
	mode := os.Getenv("INFRAWEAVE_UNIT_TUNNEL_PROCESS")
	if mode == "" {
		return
	}
	if mode == "invalid" {
		fmt.Fprintln(os.Stderr, "https://lookalike.trycloudflare.com.evil.example private-native-error")
		return
	}
	fmt.Fprintln(os.Stderr, "discarded private-native-error")
	if mode != "silent" {
		fmt.Fprintln(os.Stderr, "| https://unit-proof.trycloudflare.com |")
	}
	if mode == "connections" {
		fmt.Fprintln(os.Stderr, "INF Starting metrics server on "+os.Getenv("INFRAWEAVE_UNIT_TUNNEL_METRICS")+"/metrics")
		fmt.Fprintln(os.Stderr, "INF Registered tunnel connection connIndex=0 location=lhr01")
		fmt.Fprintln(os.Stderr, "ERR Request failed error=\"origin unreachable\" api_token=unit-secret-value")
		fmt.Fprintln(os.Stderr, "INF Unregistered tunnel connection connIndex=0")
	}
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(time.Hour)
	defer deadline.Stop()
	for {
		select {
		case <-deadline.C:
			return
		case <-tick.C:
			if path := os.Getenv("INFRAWEAVE_UNIT_TUNNEL_EXIT"); path != "" {
				if _, err := os.Stat(path); err == nil {
					return
				}
			}
		}
	}
}

func tunnelFixture(ctx context.Context, mode, exit string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestUnitTunnelProcessFixture$")
	cmd.Env = append(os.Environ(), "INFRAWEAVE_UNIT_TUNNEL_PROCESS="+mode, "INFRAWEAVE_UNIT_TUNNEL_EXIT="+exit)
	return cmd
}

func waitTunnel(t *testing.T, dir string) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			if value, err := ReadURL(dir); err == nil {
				if value != "https://unit-proof.trycloudflare.com" {
					t.Fatal("unexpected tunnel URL")
				}
				return
			}
		case <-deadline.C:
			t.Fatal("tunnel fixture never became ready")
		}
	}
}

func TestUnitQuickTunnelOwnedStopJoinsAndAcknowledges(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	cmd := tunnelFixture(ctx, "ready", "")
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cmd, dir) }()
	waitTunnel(t, dir)
	if err := Stop(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if cmd.ProcessState == nil {
		t.Fatal("owned child was not joined")
	}
	var result tunnelResult
	if err := readPrivateJSON(filepath.Join(dir, "result.json"), &result); err != nil || !result.Ready || !result.Requested || !result.Success {
		t.Fatal("requested stop has no successful joined receipt")
	}
	for _, name := range []string{"session.json", "ready.json", "stop.json", "result.json"} {
		if err := private.Check(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := Stop(t.Context(), dir); err != nil {
		t.Fatal("repeated owned cleanup was not idempotent")
	}
}

func TestUnitQuickTunnelPostReadyExitIsAConfiguredFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	trigger := filepath.Join(t.TempDir(), "exit")
	cmd := tunnelFixture(ctx, "ready", trigger)
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cmd, dir) }()
	waitTunnel(t, dir)
	if err := os.WriteFile(trigger, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrTunnel) {
		t.Fatal("unexpected established tunnel exit was accepted")
	}
	if err := Stop(t.Context(), dir); !errors.Is(err, ErrTunnel) {
		t.Fatal("cleanup hid established tunnel failure")
	}
	if _, err := ReadURL(dir); !errors.Is(err, ErrTunnel) {
		t.Fatal("dead tunnel retained usable readiness")
	}
	if cmd.ProcessState == nil {
		t.Fatal("failed child was not joined")
	}
}

func TestUnitQuickTunnelCancellationAtPublishedReadinessCannotSucceed(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	cmd := tunnelFixture(ctx, "ready", "")
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cmd, dir) }()
	waitTunnel(t, dir)
	cancel()
	if err := <-done; !errors.Is(err, ErrTunnel) {
		t.Fatal("cancellation without an owned stop was accepted")
	}
	var result tunnelResult
	if err := readPrivateJSON(filepath.Join(dir, "result.json"), &result); err != nil || !result.Ready || result.Success {
		t.Fatal("published readiness cancellation lost its terminal failure")
	}
}

func TestUnitQuickTunnelStartupFailureIsJoinedAndLeavesNothingToStop(t *testing.T) {
	dir := t.TempDir()
	cmd := tunnelFixture(t.Context(), "invalid", "")
	err := Run(t.Context(), cmd, dir)
	if !errors.Is(err, ErrTunnel) || strings.Contains(err.Error(), "private-native-error") {
		t.Fatal("startup failure leaked native output or passed")
	}
	if err := Stop(t.Context(), dir); err != nil {
		t.Fatal("a tunnel that never opened left something to stop")
	}
	if _, err := os.Stat(filepath.Join(dir, "ready.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("lookalike URL became ready")
	}
	if cmd.ProcessState == nil {
		t.Fatal("startup child was not joined")
	}
}

func TestUnitQuickTunnelNeverAdoptsStaleSessionOrTerminalResult(t *testing.T) {
	dir := t.TempDir()
	session := tunnelSession{ID: strings.Repeat("a", 32)}
	if err := writePrivateJSON(filepath.Join(dir, "session.json"), session); err != nil {
		t.Fatal(err)
	}
	cmd := tunnelFixture(t.Context(), "ready", "")
	if err := Run(t.Context(), cmd, dir); !errors.Is(err, ErrTunnel) || cmd.Process != nil {
		t.Fatal("stale session was adopted or started another child")
	}
	if err := writePrivateJSON(filepath.Join(dir, "result.json"), tunnelResult{ID: strings.Repeat("b", 32), Ready: true, Requested: true, Success: true}); err != nil {
		t.Fatal(err)
	}
	if err := Stop(t.Context(), dir); !errors.Is(err, ErrTunnel) {
		t.Fatal("another session's terminal receipt was adopted")
	}
	missing := t.TempDir()
	if err := writePrivateJSON(filepath.Join(missing, "session.json"), session); err != nil {
		t.Fatal(err)
	}
	if err := stopTunnel(t.Context(), missing, 50*time.Millisecond); !errors.Is(err, ErrTunnel) {
		t.Fatal("missing terminal acknowledgment was accepted")
	}
}

func TestUnitQuickTunnelDoesNotInheritProviderCredentials(t *testing.T) {
	t.Setenv("LAB_GITHUB_APP_PRIVATE_KEY", "private-lab-key-must-not-reach-tunnel")
	t.Setenv("SEED_TOKEN", "private-seed-token-must-not-reach-tunnel")
	t.Setenv("TUNNEL_TOKEN", "preexisting-cloud-account-token-must-not-reach-tunnel")
	dir := t.TempDir()
	cmd, err := Process(t.Context(), "pinned-cloudflared", "http://127.0.0.1:8765", dir)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmd.Env, "\n")
	if strings.Contains(joined, "must-not-reach-tunnel") {
		t.Fatal("tunnel inherited provider credentials")
	}
	for _, name := range []string{"HOME", "USERPROFILE"} {
		if value, ok := os.LookupEnv(name); ok && !strings.Contains("\n"+joined+"\n", "\n"+name+"="+value+"\n") {
			t.Fatal("tunnel repurposed OS home settings")
		}
	}
	var config map[string]any
	if err := readPrivateJSON(filepath.Join(dir, "cloudflared-config.yml"), &config); err != nil || len(config) != 0 {
		t.Fatal("tunnel did not isolate its empty session config")
	}
	if !strings.Contains(strings.Join(cmd.Args, " "), "--config "+filepath.Join(dir, "cloudflared-config.yml")) {
		t.Fatal("tunnel may discover an account config instead of its session config")
	}
	if _, err := Process(t.Context(), "binary", "http://provider.example.com:80", dir); !errors.Is(err, ErrTunnel) {
		t.Fatal("nonlocal tunnel origin accepted")
	}
}

func TestUnitQuickTunnelKeepsLinesAfterTheURLAndReportsMetrics(t *testing.T) {
	router := chi.NewRouter()
	router.Get("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("# HELP go_goroutines x\ngo_goroutines 7\ncloudflared_tunnel_total_requests 1\ncloudflared_tunnel_ha_connections 0\n"))
	})
	srv := httptest.NewServer(router)
	defer srv.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	cmd := tunnelFixture(ctx, "connections", "")
	cmd.Env = append(cmd.Env, "INFRAWEAVE_UNIT_TUNNEL_METRICS="+strings.TrimPrefix(srv.URL, "http://"))
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cmd, dir) }()
	waitTunnel(t, dir)
	var log string
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for !strings.Contains(log, "Unregistered tunnel connection") {
		select {
		case <-tick.C:
			log, _ = ReadLog(dir)
		case <-deadline.C:
			t.Fatalf("the later lines never reached the log: %s", log)
		}
	}
	for _, want := range []string{"Registered tunnel connection", "origin unreachable", "api_token=[redacted]"} {
		if !strings.Contains(log, want) {
			t.Fatalf("the log lacks %q: %s", want, log)
		}
	}
	if strings.Contains(log, "unit-secret-value") {
		t.Fatal("the log keeps a credential")
	}
	scrape, err := ScrapeMetrics(t.Context(), dir)
	if err != nil || !strings.Contains(scrape, "cloudflared_tunnel_total_requests 1") || strings.Contains(scrape, "go_goroutines") {
		t.Fatalf("scrape=%q err=%v", scrape, err)
	}
	if err := private.Check(filepath.Join(dir, LogFile)); err != nil {
		t.Fatal(err)
	}
	if err := Stop(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := Reset(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{LogFile, MetricsFile} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Reset leaves %s", name)
		}
	}
}

func TestUnitQuickTunnelLogStopsAtItsBound(t *testing.T) {
	dir := t.TempDir()
	keep, closeLog, err := logSession(dir, "id")
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("x", 1023)
	for range 2048 {
		keep(line)
	}
	closeLog()
	log, err := ReadLog(dir)
	if err != nil || len(log) > LogBound+len(truncatedMark) || !strings.HasSuffix(log, truncatedMark) {
		t.Fatalf("len=%d err=%v", len(log), err)
	}
	if _, _, err := logSession(dir, "id"); !errors.Is(err, ErrTunnel) {
		t.Fatal("a second session overwrote the first one's log")
	}
}

func TestUnitQuickTunnelEvidenceRefusesWhatIsNotASession(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReadLog(dir); !errors.Is(err, ErrTunnel) {
		t.Fatal("a missing log was read")
	}
	if _, err := ScrapeMetrics(t.Context(), dir); !errors.Is(err, ErrTunnel) {
		t.Fatal("metrics were scraped without an address")
	}
	for _, address := range []string{"example.com:80", "127.0.0.1"} {
		if err := writePrivateJSON(filepath.Join(dir, MetricsFile), tunnelMetrics{ID: "id", Address: address}); err != nil {
			t.Fatal(err)
		}
		if _, err := ScrapeMetrics(t.Context(), dir); !errors.Is(err, ErrTunnel) {
			t.Fatalf("scraped %q", address)
		}
		_ = os.Remove(filepath.Join(dir, MetricsFile))
	}
	router := chi.NewRouter()
	router.Get("/metrics", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	srv := httptest.NewServer(router)
	defer srv.Close()
	if err := writePrivateJSON(filepath.Join(dir, MetricsFile), tunnelMetrics{ID: "id", Address: strings.TrimPrefix(srv.URL, "http://")}); err != nil {
		t.Fatal(err)
	}
	if _, err := ScrapeMetrics(t.Context(), dir); !errors.Is(err, ErrTunnel) {
		t.Fatal("a failing metrics server was read")
	}
	srv.Close()
	if _, err := ScrapeMetrics(t.Context(), dir); !errors.Is(err, ErrTunnel) {
		t.Fatal("a closed metrics server was read")
	}
}
