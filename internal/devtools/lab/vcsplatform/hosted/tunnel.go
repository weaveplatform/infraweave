package hosted

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
)

const listen = "127.0.0.1:8765"

// Tunnel holds the private delivery session of one hosted provider run.
type Tunnel struct {
	directory string
	tool      tunnel.Tool
	goos      string
	arch      string
	cancel    context.CancelFunc
	done      chan error
}

// NewTunnel binds a run's session directory without starting any processes.
func NewTunnel(directory string, tool tunnel.Tool) *Tunnel {
	if tool == nil {
		tool = tunnel.Pinned
	}
	return &Tunnel{directory: filepath.Join(directory, "tunnel"), tool: tool, goos: runtime.GOOS, arch: runtime.GOARCH}
}

// Check rejects platforms for which the pinned quick tunnel is unavailable.
func (t *Tunnel) Check(context.Context) error {
	if t.goos != "linux" || (t.arch != "amd64" && t.arch != "arm64") {
		return fmt.Errorf("%w: the pinned cloudflared requires Linux amd64 or arm64", tunnel.ErrTunnel)
	}
	return nil
}

// Up installs the pinned binary and starts a supervised tunnel. Delivery
// waits for it, and Down joins it on every exit path.
func (t *Tunnel) Up(ctx context.Context) error {
	if err := os.Mkdir(t.directory, 0o700); err != nil {
		return fmt.Errorf("create tunnel session: %w", err)
	}
	install, cancelInstall := context.WithTimeout(ctx, 2*time.Minute)
	defer cancelInstall()
	binary := filepath.Join(t.directory, "cloudflared")
	if err := tunnel.Install(install, t.tool, t.goos, t.arch, binary); err != nil {
		return fmt.Errorf("install VCS tunnel: %w", err)
	}
	process, cancel := context.WithCancel(context.WithoutCancel(ctx))
	cmd, err := tunnel.Process(process, binary, "http://"+listen, t.directory)
	if err != nil {
		cancel()
		return fmt.Errorf("construct VCS tunnel: %w", err)
	}
	t.cancel = cancel
	t.done = make(chan error, 1)
	go func() { t.done <- tunnel.Run(process, cmd, t.directory) }()
	return nil
}

// RepositoryEnv supplies no additional Terraform input for a hosted fixture.
func (*Tunnel) RepositoryEnv() []string { return nil }

// Delivery waits for the quick tunnel URL within the session's startup bound.
func (t *Tunnel) Delivery(ctx context.Context) (publicURL, address string, err error) {
	publicURL, err = tunnel.URL(ctx, t.directory, tunnel.OpenBound+5*time.Second)
	if err != nil {
		return "", "", fmt.Errorf("open VCS tunnel: %w", err)
	}
	return publicURL, listen, nil
}

// Down verifies the tunnel's terminal receipt and removes its binary.
func (t *Tunnel) Down(ctx context.Context) error {
	var stopErr error
	_, err := os.Stat(filepath.Join(t.directory, "session.json"))
	if err == nil || t.done != nil {
		stopErr = tunnel.Stop(ctx, t.directory)
	} else if !errors.Is(err, os.ErrNotExist) {
		stopErr = err
	}
	if t.done != nil {
		t.cancel()
		stopErr = errors.Join(stopErr, <-t.done)
		t.done = nil
	}
	if stopErr != nil {
		return fmt.Errorf("stop VCS tunnel: %w", stopErr)
	}
	if err := os.Remove(filepath.Join(t.directory, "cloudflared")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove tunnel binary: %w", err)
	}
	return nil
}
