package gomoddownload

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

// script is the action's download script, relative to the module root.
const script = ".github/actions/go-mod-download/download.sh"

// stubGo records each call and fails the first STUB_FAILURES calls whose
// arguments start with STUB_FAIL_ON, as a dropped proxy connection does.
const stubGo = `#!/usr/bin/env bash
echo "$*" >> "$STUB_DIR/calls"
case "$*" in
"$STUB_FAIL_ON"*)
	n=$(( $(cat "$STUB_DIR/failed" 2>/dev/null || echo 0) + 1 ))
	if [ "$n" -le "$STUB_FAILURES" ]; then
		echo "$n" > "$STUB_DIR/failed"
		echo "go: example.com/m@v1.0.0: stream error: stream ID 547; INTERNAL_ERROR; received from peer" >&2
		exit 1
	fi
	;;
esac
`

// stubSleep records its delay rather than waiting.
const stubSleep = `#!/usr/bin/env bash
echo "$1" >> "$STUB_DIR/sleeps"
`

// outcome is one run of the script: how it exited, what it wrote to
// standard error, and the go calls and sleeps the stubs recorded.
type outcome struct {
	err    error
	stderr string
	calls  []string
	sleeps []string
}

// run runs the script with tools as its arguments, the stub go failing
// the first failures calls that start with failOn.
func run(t *testing.T, failOn string, failures int, tools ...string) outcome {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("no bash on this Windows host: %v", err)
		}
		t.Fatalf("no bash: %v", err)
	}
	source, err := repofiles.Read(t, script)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	stubs := filepath.Join(dir, "bin")
	if err := os.Mkdir(stubs, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"download.sh": string(source), "bin/go": stubGo, "bin/sleep": stubSleep} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o700); err != nil { //nolint:gosec // the stubs run as programs
			t.Fatal(err)
		}
	}
	// Slash paths read the same to bash on every system, Git Bash's
	// included.
	args := append([]string{filepath.ToSlash(filepath.Join(dir, "download.sh"))}, tools...)
	cmd := exec.CommandContext(t.Context(), bash, args...)
	cmd.Env = append(os.Environ(),
		"PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH"),
		"STUB_DIR="+filepath.ToSlash(stubs), "STUB_FAIL_ON="+failOn, "STUB_FAILURES="+strconv.Itoa(failures))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	o := outcome{err: cmd.Run(), stderr: stderr.String()}
	o.calls = lines(t, filepath.Join(stubs, "calls"))
	o.sleeps = lines(t, filepath.Join(stubs, "sleeps"))
	return o
}

// lines returns the lines of the file a stub appends to, none when the
// stub never ran.
func lines(t *testing.T, path string) []string {
	t.Helper()
	b, err := repofiles.Read(t, path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func TestUnitDownloadsTheModuleGraphThenEachTool(t *testing.T) {
	o := run(t, "", 0, "example.com/a/cmd/a@v1.2.3", "example.com/b@v0.1.0")
	if o.err != nil {
		t.Fatalf("%v\n%s", o.err, o.stderr)
	}
	if want := []string{
		"mod download", "install -n example.com/a/cmd/a@v1.2.3", "install -n example.com/b@v0.1.0",
	}; !slices.Equal(o.calls, want) {
		t.Errorf("go calls %q; want %q", o.calls, want)
	}
	if len(o.sleeps) != 0 {
		t.Errorf("slept %q", o.sleeps)
	}
}

func TestUnitATransientFailureIsRetriedAfterADelay(t *testing.T) {
	o := run(t, "mod download", 1)
	if o.err != nil {
		t.Fatalf("%v\n%s", o.err, o.stderr)
	}
	if want := []string{"mod download", "mod download"}; !slices.Equal(o.calls, want) {
		t.Errorf("go calls %q; want %q", o.calls, want)
	}
	if want := []string{"10"}; !slices.Equal(o.sleeps, want) {
		t.Errorf("slept %q; want %q", o.sleeps, want)
	}
	if want := "::warning::'go mod download' failed (attempt 1 of 3); retrying in 10s"; !strings.Contains(o.stderr, want) {
		t.Errorf("stderr lacks %q:\n%s", want, o.stderr)
	}
}

func TestUnitToolResolutionIsRetriedAndShowsItsOutputOnFailure(t *testing.T) {
	o := run(t, "install", 2, "example.com/a@v1.2.3")
	if o.err != nil {
		t.Fatalf("%v\n%s", o.err, o.stderr)
	}
	install := "install -n example.com/a@v1.2.3"
	if want := []string{"mod download", install, install, install}; !slices.Equal(o.calls, want) {
		t.Errorf("go calls %q; want %q", o.calls, want)
	}
	if want := []string{"10", "30"}; !slices.Equal(o.sleeps, want) {
		t.Errorf("slept %q; want %q", o.sleeps, want)
	}
	if !strings.Contains(o.stderr, "INTERNAL_ERROR") {
		t.Errorf("stderr lacks the failed resolution's output:\n%s", o.stderr)
	}
}

func TestUnitAPersistentFailureFailsTheStepAfterThreeAttempts(t *testing.T) {
	o := run(t, "mod download", 99, "example.com/a@v1.2.3")
	var exit *exec.ExitError
	if !errors.As(o.err, &exit) {
		t.Fatalf("the script exited %v; want a failure\n%s", o.err, o.stderr)
	}
	if want := []string{"mod download", "mod download", "mod download"}; !slices.Equal(o.calls, want) {
		t.Errorf("go calls %q; want %q", o.calls, want)
	}
	if want := []string{"10", "30"}; !slices.Equal(o.sleeps, want) {
		t.Errorf("slept %q; want %q", o.sleeps, want)
	}
	if want := "::error::'go mod download' failed 3 times; the Go module proxy is unreachable or a module is missing"; !strings.Contains(o.stderr, want) {
		t.Errorf("stderr lacks %q:\n%s", want, o.stderr)
	}
}
