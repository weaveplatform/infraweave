package vcsplatform

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
)

// QuickTunnel opens the run's account-free quick tunnel with the pinned
// cloudflared, supervised in this process.
type QuickTunnel struct {
	// Tool fetches cloudflared; nil is tunnel.Pinned.
	Tool tunnel.Tool
	// GOOS is the system cloudflared is installed for; empty is the
	// runner's.
	GOOS string
	// Process is the cloudflared child; nil is tunnel.Process.
	Process func(ctx context.Context, binary, origin, directory string) (*exec.Cmd, error)
}

// Open installs cloudflared into directory, runs it there until the stop
// it returns, and waits up to tunnel.DefaultWait for its public URL. A
// tunnel that does not open is stopped and fails Open.
func (q QuickTunnel) Open(ctx context.Context, directory, origin string) (string, func(context.Context) error, error) {
	tool := q.Tool
	if tool == nil {
		tool = tunnel.Pinned
	}
	goos, process := q.GOOS, q.Process
	if goos == "" {
		goos = runtime.GOOS
	}
	if process == nil {
		process = tunnel.Process
	}
	binary := filepath.Join(directory, "cloudflared")
	if err := tunnel.Install(ctx, tool, goos, runtime.GOARCH, binary); err != nil {
		return "", nil, fmt.Errorf("install cloudflared: %w", err)
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	cmd, err := process(runCtx, binary, origin, directory)
	if err != nil {
		cancel()
		return "", nil, fmt.Errorf("start cloudflared: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- tunnel.Run(runCtx, cmd, directory) }()
	stop := func(ctx context.Context) error {
		err := tunnel.Stop(ctx, directory)
		if err != nil {
			cancel()
		}
		err = errors.Join(err, <-done)
		cancel()
		if err != nil {
			return fmt.Errorf("stop the quick tunnel: %w", err)
		}
		return nil
	}
	public, err := tunnel.URL(ctx, directory, tunnel.DefaultWait)
	if err != nil {
		return "", nil, errors.Join(err, stop(ctx))
	}
	return public, stop, nil
}

// Stop stops the session in directory, which another process opened.
func (QuickTunnel) Stop(ctx context.Context, directory string) error {
	if err := tunnel.Stop(ctx, directory); err != nil {
		return fmt.Errorf("stop the quick tunnel: %w", err)
	}
	return nil
}
