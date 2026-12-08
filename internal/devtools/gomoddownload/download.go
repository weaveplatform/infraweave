package gomoddownload

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Delays are the waits between the attempts of one download; a download
// is tried len(Delays)+1 times. The annotations name the attempt count
// derived from this slice, so changing it changes what CI reports.
var Delays = []time.Duration{10 * time.Second, 30 * time.Second}

// Settings are what Download runs with. The zero value runs the go command
// on the PATH, waits in real time, and discards the output it writes.
type Settings struct {
	Tools  []string // package@version, each resolved as go run would
	Go     string   // "go" when empty
	Run    func(ctx context.Context, name string, args ...string) (output []byte, err error)
	Sleep  func(time.Duration)
	Stderr io.Writer
}

// Download downloads the module graph of the main module, then the module
// graph of each tool, in order. A command that fails is tried again after
// each of Delays, and a command that fails every attempt is reported on
// Stderr as a ::error:: annotation, which stops the download.
//
// go install -n resolves and downloads a tool's whole module graph, and its
// latest version for the deprecation check, as go run would, then lists the
// build commands instead of running them; that listing is shown only when
// the command fails.
func Download(ctx context.Context, s Settings) error {
	if s.Go == "" {
		s.Go = "go"
	}
	if s.Run == nil {
		s.Run = execute
	}
	if s.Sleep == nil {
		s.Sleep = time.Sleep
	}
	if s.Stderr == nil {
		s.Stderr = io.Discard
	}
	if err := s.retry(ctx, "go mod download", []string{"mod", "download"}, true); err != nil {
		return err
	}
	for _, tool := range s.Tools {
		if err := s.retry(ctx, "resolve "+tool, []string{"install", "-n", tool}, false); err != nil {
			return err
		}
	}
	return nil
}

// retry runs the go command with args until it succeeds or every attempt
// has failed. The module download's output is always shown, as the go
// command writes it; a tool's is shown only on failure.
func (s Settings) retry(ctx context.Context, label string, args []string, alwaysShow bool) error {
	attempts := len(Delays) + 1
	for n := 1; ; n++ {
		out, err := s.Run(ctx, s.Go, args...)
		if alwaysShow || err != nil {
			_, _ = s.Stderr.Write(out)
		}
		if err == nil {
			return nil
		}
		if n == attempts {
			fmt.Fprintf(s.Stderr, "::error::'%s' failed %d times; the Go module proxy is unreachable or a module is missing\n", label, attempts)
			return fmt.Errorf("'%s' failed %d times: %w", label, attempts, err)
		}
		delay := Delays[n-1]
		fmt.Fprintf(s.Stderr, "::warning::'%s' failed (attempt %d of %d); retrying in %ds\n", label, n, attempts, int(delay/time.Second))
		s.Sleep(delay)
	}
}

// execute runs name with args and GOWORK=off, so a go.work file above the
// checkout never supplies a module the build would miss in CI. An inherited
// GOWORK is dropped rather than overridden, so that no duplicate entry is
// left for the process to choose between.
func execute(ctx context.Context, name string, args ...string) ([]byte, error) {
	env := []string{"GOWORK=off"}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GOWORK=") {
			env = append(env, kv)
		}
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("%s: %w", name, err)
	}
	return out, nil
}
