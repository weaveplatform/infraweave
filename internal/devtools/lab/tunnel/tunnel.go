package tunnel

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"
)

// ErrTunnel identifies a failed tunnel lifecycle without native log material.
var ErrTunnel = errors.New("vcs lab: quick tunnel lifecycle failed")

// ErrUnopened is a session that ended without opening its tunnel:
// cloudflared ended, or did not print its URL within OpenBound. A new
// session may open where this one did not, as trycloudflare.com refuses
// quick tunnels for a while once asked for many.
var ErrUnopened = errors.New("the tunnel did not open")

// OpenBound is how long cloudflared has to print its quick-tunnel URL
// before Run stops it as a tunnel that did not open.
const OpenBound = 45 * time.Second

var quickURL = regexp.MustCompile(`(https://[a-z0-9-]+\.trycloudflare\.com)(?:[[:space:]]|$)`)

type tunnelOutcome struct {
	Ready, Requested bool
	// Exited is how a child that ended before it opened exited, as its
	// process state says: an exit status or signal, never its output.
	Exited string
	Err    error
}

// endedAs is how command ended, once its Wait has returned.
func endedAs(command *exec.Cmd) string {
	if command.ProcessState == nil {
		return "without an exit status"
	}
	return command.ProcessState.String()
}

// runTunnel alone owns the process handle and publishes readiness. It joins both
// Wait and the bounded stderr reader before returning any terminal outcome.
func runTunnel(ctx context.Context, command *exec.Cmd, readyFile, identity string, stop <-chan struct{}) tunnelOutcome {
	stderr, err := command.StderrPipe()
	if err != nil {
		return tunnelOutcome{Err: ErrTunnel}
	}
	defer func() { _ = stderr.Close() }()
	command.Stdout = io.Discard
	keep, closeLog, err := logSession(filepath.Dir(readyFile), identity)
	if err != nil {
		return tunnelOutcome{Err: ErrTunnel}
	}
	defer closeLog()
	command.WaitDelay = 5 * time.Second
	if err := command.Start(); err != nil {
		return tunnelOutcome{Err: ErrTunnel}
	}
	urls := make(chan string, 1)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 4096), 64<<10)
		found := false
		for scanner.Scan() {
			keep(scanner.Text())
			if found {
				continue
			}
			match := quickURL.FindStringSubmatch(scanner.Text())
			if len(match) == 2 {
				found = true
				urls <- match[1]
			}
		}
	}()
	exited := make(chan struct{})
	go func() { _ = command.Wait(); close(exited) }()
	join := func() { <-exited; _ = stderr.Close(); <-readDone }
	end := func(out tunnelOutcome) tunnelOutcome { _ = command.Process.Kill(); join(); return out }
	timer := time.NewTimer(OpenBound)
	defer timer.Stop()
	out := tunnelOutcome{}
	select {
	case destination := <-urls:
		if ctx.Err() != nil {
			return end(tunnelOutcome{Err: ErrTunnel})
		}
		if err := writePrivateJSON(readyFile, tunnelReady{ID: identity, URL: destination}); err != nil {
			return end(tunnelOutcome{Err: ErrTunnel})
		}
		out.Ready = true
	case <-exited:
		join()
		return tunnelOutcome{Err: ErrTunnel, Exited: endedAs(command)}
	case <-readDone:
		// The child closed its output, which it does as it ends.
		out := end(tunnelOutcome{Err: ErrTunnel})
		out.Exited = endedAs(command)
		return out
	case <-timer.C:
		return end(tunnelOutcome{Err: ErrTunnel})
	case <-ctx.Done():
		return end(tunnelOutcome{Err: ErrTunnel})
	case <-stop:
		return end(tunnelOutcome{Requested: true})
	}
	select {
	case <-stop:
		// A child already observed dead is an unexpected exit, even when a
		// later cleanup request arrives. Our own kill happens only after the
		// requested-stop decision, so its Wait cannot race that classification.
		select {
		case <-exited:
			join()
			out.Err = ErrTunnel
			return out
		default:
		}
		out.Requested = true
		return end(out)
	case <-exited:
		join()
		out.Err = ErrTunnel
		return out
	case <-readDone:
		out.Err = ErrTunnel
		return end(out)
	case <-ctx.Done():
		out.Err = ErrTunnel
		return end(out)
	}
}
