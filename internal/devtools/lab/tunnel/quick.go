package tunnel

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// Attempts is how many sessions Open starts before it gives up on
// a tunnel that does not open, and Backoff how long it waits before
// the second, doubling before each later one: trycloudflare.com refuses
// quick tunnels for a while once asked for many, as runs that start
// together do.
const (
	Attempts = 3
	Backoff  = 15 * time.Second
)

// Quick opens the run's account-free quick tunnel with the pinned
// cloudflared, supervised in this process.
type Quick struct {
	// Tool fetches cloudflared; nil is Pinned.
	Tool Tool
	// GOOS is the system cloudflared is installed for; empty is the
	// runner's.
	GOOS string
	// Process is the cloudflared child; nil is Process.
	Process func(ctx context.Context, binary, origin, directory string) (*exec.Cmd, error)
	// Wait waits between sessions; nil waits on the clock.
	Wait func(ctx context.Context, d time.Duration) error
}

// Open installs cloudflared into directory, runs it there until the stop
// it returns, and waits up to DefaultWait for its public URL. A
// session that ends without opening is reset and started again, up to
// Attempts sessions; a tunnel that does not open then fails Open.
func (q Quick) Open(ctx context.Context, directory, origin string) (string, func(context.Context) error, error) {
	tool := q.Tool
	if tool == nil {
		tool = Pinned
	}
	goos := q.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	binary := filepath.Join(directory, "cloudflared")
	if err := Install(ctx, tool, goos, runtime.GOARCH, binary); err != nil {
		return "", nil, fmt.Errorf("install cloudflared: %w", err)
	}
	wait := Backoff
	var failures []error
	for attempt := 1; ; attempt++ {
		public, stop, err := q.session(ctx, binary, directory, origin)
		if err == nil {
			return public, stop, nil
		}
		failures = append(failures, err)
		if !errors.Is(err, ErrUnopened) || attempt == Attempts {
			if attempt == 1 {
				return "", nil, err
			}
			return "", nil, fmt.Errorf("after %d sessions: %w", attempt, errors.Join(failures...))
		}
		if err := q.wait(ctx, wait); err != nil {
			return "", nil, fmt.Errorf("after %d sessions: %w", attempt, errors.Join(append(failures, err)...))
		}
		if err := Reset(directory); err != nil {
			return "", nil, fmt.Errorf("after %d sessions: %w", attempt, errors.Join(append(failures, err)...))
		}
		wait *= 2
	}
}

// session runs one cloudflared session in directory and waits for its
// URL, stopping a session that does not open.
func (q Quick) session(ctx context.Context, binary, directory, origin string) (string, func(context.Context) error, error) {
	process := q.Process
	if process == nil {
		process = Process
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	cmd, err := process(runCtx, binary, origin, directory)
	if err != nil {
		cancel()
		return "", nil, fmt.Errorf("start cloudflared: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- Run(runCtx, cmd, directory) }()
	stop := func(ctx context.Context) error {
		err := Stop(ctx, directory)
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
	public, err := URL(ctx, directory, DefaultWait)
	if err != nil {
		// A session that ended unopened has nothing to stop: Run's own
		// error says only that it did not open, which URL says better.
		if stopErr := stop(ctx); stopErr != nil && !errors.Is(err, ErrUnopened) {
			err = errors.Join(err, stopErr)
		}
		return "", nil, err
	}
	return public, stop, nil
}

func (q Quick) wait(ctx context.Context, d time.Duration) error {
	if q.Wait != nil {
		return q.Wait(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait for the next session: %w", ctx.Err())
	case <-t.C:
		return nil
	}
}

// Stop stops the session in directory, which another process opened.
func (Quick) Stop(ctx context.Context, directory string) error {
	if err := Stop(ctx, directory); err != nil {
		return fmt.Errorf("stop the quick tunnel: %w", err)
	}
	return nil
}
