package tunnel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/private"
)

type (
	tunnelSession struct {
		ID string `json:"id"`
	}
	tunnelReady struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	tunnelResult struct {
		ID        string `json:"id"`
		Ready     bool   `json:"ready"`
		Requested bool   `json:"requested"`
		Success   bool   `json:"success"`
		Exited    string `json:"exited,omitempty"`
	}
)

func writePrivateJSON(path string, value any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".receipt-*")
	if err != nil {
		return ErrTunnel
	}
	temporary := f.Name()
	defer func() { _ = os.Remove(temporary) }()
	if err := private.Restrict(temporary); err != nil {
		_ = f.Close()
		return ErrTunnel
	}
	writeErr := json.NewEncoder(f).Encode(value)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return ErrTunnel
	}
	// A hard link atomically publishes complete bytes without replacing an
	// existing file or following a symlink. ACLs remain those of the private file.
	if err := os.Link(temporary, path); err != nil {
		return ErrTunnel
	}
	return nil
}

func readPrivateJSON(path string, value any) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return os.ErrNotExist
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return ErrTunnel
	}
	if err := private.Check(path); err != nil {
		return ErrTunnel
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ErrTunnel
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(value) != nil {
		return ErrTunnel
	}
	var tail any
	if decoder.Decode(&tail) != io.EOF {
		return ErrTunnel
	}
	return nil
}

// Run supervises one cloudflared process in a freshly created private
// directory. Cleanup requests address the random session, never a PID. The
// result is durable only after the actual child and stream reader are joined.
func Run(ctx context.Context, command *exec.Cmd, directory string) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return ErrTunnel
	}
	session := tunnelSession{ID: hex.EncodeToString(nonce[:])}
	if err := writePrivateJSON(filepath.Join(directory, "session.json"), session); err != nil {
		return err
	}
	for _, name := range []string{"ready.json", "stop.json", "result.json"} {
		if _, err := os.Lstat(filepath.Join(directory, name)); !errors.Is(err, os.ErrNotExist) {
			return ErrTunnel
		}
	}
	monitorCtx, cancel := context.WithCancel(ctx)
	stop := make(chan struct{})
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		tick := time.NewTicker(25 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-monitorCtx.Done():
				return
			case <-tick.C:
				var request tunnelSession
				err := readPrivateJSON(filepath.Join(directory, "stop.json"), &request)
				if err == nil && request.ID == session.ID {
					close(stop)
					return
				}
			}
		}
	}()
	out := runTunnel(ctx, command, filepath.Join(directory, "ready.json"), session.ID, stop)
	cancel()
	<-monitorDone
	result := tunnelResult{ID: session.ID, Ready: out.Ready, Requested: out.Requested, Success: out.Requested && out.Err == nil, Exited: out.Exited}
	if err := writePrivateJSON(filepath.Join(directory, "result.json"), result); err != nil {
		return err
	}
	return out.Err
}

// ReadURL returns only the current session's private, validated readiness,
// as it stands now. A terminal failure is never presented as an
// established usable tunnel.
func ReadURL(directory string) (string, error) {
	var session tunnelSession
	if err := readPrivateJSON(filepath.Join(directory, "session.json"), &session); err != nil || len(session.ID) != 32 {
		return "", ErrTunnel
	}
	var result tunnelResult
	if err := readPrivateJSON(filepath.Join(directory, "result.json"), &result); !errors.Is(err, os.ErrNotExist) {
		return "", ErrTunnel
	}
	var ready tunnelReady
	if err := readPrivateJSON(filepath.Join(directory, "ready.json"), &ready); err != nil {
		return "", ErrTunnel
	}
	match := quickURL.FindStringSubmatch(ready.URL)
	if ready.ID != session.ID || len(match) != 2 || match[1] != ready.URL {
		return "", ErrTunnel
	}
	return ready.URL, nil
}

// DefaultWait is how long URL waits by default: the session's OpenBound,
// plus the time Run takes to stop a child that did not open and record its
// result.
const DefaultWait = OpenBound + 15*time.Second

// URL waits up to wait for the session in directory to open and returns its
// URL; a wait of 0 checks once. A session that ends without opening is
// ErrUnopened, naming how cloudflared ended or its OpenBound; one still
// unopened when wait ends is ErrTunnel naming wait, and one that opened
// and then ended is ErrTunnel saying so.
func URL(ctx context.Context, directory string, wait time.Duration) (string, error) {
	if wait < 0 {
		return "", fmt.Errorf("%w: the wait %s is negative", ErrTunnel, wait)
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		if value, err := ReadURL(directory); err == nil {
			return value, nil
		}
		var result tunnelResult
		switch err := readPrivateJSON(filepath.Join(directory, "result.json"), &result); {
		case err == nil && result.Ready:
			return "", fmt.Errorf("%w: the tunnel opened and then ended", ErrTunnel)
		case err == nil && result.Requested:
			return "", fmt.Errorf("%w: %w: it was stopped first", ErrTunnel, ErrUnopened)
		case err == nil && result.Exited != "":
			return "", fmt.Errorf("%w: %w: cloudflared ended %s before it printed the tunnel's URL", ErrTunnel, ErrUnopened, result.Exited)
		case err == nil:
			return "", fmt.Errorf("%w: %w within its %s bound", ErrTunnel, ErrUnopened, OpenBound)
		case !errors.Is(err, os.ErrNotExist):
			return "", ErrTunnel
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("%w: the tunnel did not open within the %s wait", ErrTunnel, wait)
		case <-tick.C:
		}
	}
}

// sessionFiles are the files of a session in its directory, its result
// last, so that a Reset cut short still leaves an ended session.
var sessionFiles = []string{"session.json", "ready.json", "stop.json", "cloudflared-config.yml", LogFile, MetricsFile, "result.json"}

// Reset removes the files of the session in directory once it has ended,
// so that a new session can run there. A session without a result, which
// may still be running, is refused.
func Reset(directory string) error {
	var session tunnelSession
	var result tunnelResult
	if readPrivateJSON(filepath.Join(directory, "session.json"), &session) != nil ||
		readPrivateJSON(filepath.Join(directory, "result.json"), &result) != nil || result.ID != session.ID {
		return fmt.Errorf("%w: no ended session to reset", ErrTunnel)
	}
	for _, name := range sessionFiles {
		if err := os.Remove(filepath.Join(directory, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: reset the session: %w", ErrTunnel, err)
		}
	}
	return nil
}

// Stop requests an owned stop and waits for its terminal receipt. An
// unexpected established-tunnel exit or a missing acknowledgment is a
// failure. A session that ended before it opened has nothing left to stop.
func Stop(ctx context.Context, directory string) error {
	return stopTunnel(ctx, directory, 15*time.Second)
}

func stopTunnel(ctx context.Context, directory string, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	defer cancel()
	var session tunnelSession
	if err := readPrivateJSON(filepath.Join(directory, "session.json"), &session); err != nil || len(session.ID) != 32 {
		return ErrTunnel
	}
	finish := func() (bool, error) {
		var result tunnelResult
		err := readPrivateJSON(filepath.Join(directory, "result.json"), &result)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil || result.ID != session.ID {
			return true, ErrTunnel
		}
		if !result.Ready || result.Success && result.Requested {
			return true, nil
		}
		return true, ErrTunnel
	}
	if done, err := finish(); done {
		return err
	}
	path := filepath.Join(directory, "stop.json")
	if err := writePrivateJSON(path, session); err != nil {
		var existing tunnelSession
		if readPrivateJSON(path, &existing) != nil || existing.ID != session.ID {
			return ErrTunnel
		}
	}
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ErrTunnel
		case <-tick.C:
			if done, err := finish(); done {
				return err
			}
		}
	}
}
