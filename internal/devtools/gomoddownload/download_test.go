package gomoddownload

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// proxyError is what the module proxy writes when a connection drops.
const proxyError = "go: example.com/m@v1.0.0: stream error: stream ID 547; INTERNAL_ERROR; received from peer\n"

// fakeGo records each go command and fails the first failures commands
// whose arguments start with failOn, returning the proxy error as output.
type fakeGo struct {
	failOn   string
	failures int
	failed   int
	calls    []string
	sleeps   []time.Duration
}

func (f *fakeGo) run(_ context.Context, _ string, args ...string) ([]byte, error) {
	call := strings.Join(args, " ")
	f.calls = append(f.calls, call)
	if f.failOn != "" && strings.HasPrefix(call, f.failOn) && f.failed < f.failures {
		f.failed++
		return []byte(proxyError), errors.New("exit status 1")
	}
	return nil, nil
}

func (f *fakeGo) sleep(d time.Duration) { f.sleeps = append(f.sleeps, d) }

// download runs Download with the fake and returns its error, the standard
// error it wrote and the fake's record.
func download(t *testing.T, f *fakeGo, tools ...string) (string, error) {
	t.Helper()
	var stderr bytes.Buffer
	err := Download(t.Context(), Settings{Tools: tools, Run: f.run, Sleep: f.sleep, Stderr: &stderr})
	return stderr.String(), err
}

func TestUnitDownloadsTheModuleGraphThenEachTool(t *testing.T) {
	f := &fakeGo{}
	stderr, err := download(t, f, "example.com/a/cmd/a@v1.2.3", "example.com/b@v0.1.0")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if want := []string{
		"mod download", "install -n example.com/a/cmd/a@v1.2.3", "install -n example.com/b@v0.1.0",
	}; !slices.Equal(f.calls, want) {
		t.Errorf("go calls %q; want %q", f.calls, want)
	}
	if len(f.sleeps) != 0 {
		t.Errorf("slept %v", f.sleeps)
	}
	if stderr != "" {
		t.Errorf("stderr %q; want nothing for a download that succeeds", stderr)
	}
}

func TestUnitATransientFailureIsRetriedAfterADelay(t *testing.T) {
	f := &fakeGo{failOn: "mod download", failures: 1}
	stderr, err := download(t, f)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if want := []string{"mod download", "mod download"}; !slices.Equal(f.calls, want) {
		t.Errorf("go calls %q; want %q", f.calls, want)
	}
	if want := []time.Duration{10 * time.Second}; !slices.Equal(f.sleeps, want) {
		t.Errorf("slept %v; want %v", f.sleeps, want)
	}
	if want := "::warning::'go mod download' failed (attempt 1 of 3); retrying in 10s\n"; !strings.Contains(stderr, want) {
		t.Errorf("stderr lacks %q:\n%s", want, stderr)
	}
	if !strings.Contains(stderr, proxyError) {
		t.Errorf("stderr lacks the failed download's output:\n%s", stderr)
	}
}

func TestUnitToolResolutionIsRetriedAndShowsItsOutputOnFailure(t *testing.T) {
	const tool = "example.com/a@v1.2.3"
	f := &fakeGo{failOn: "install -n example.com/a", failures: 2}
	stderr, err := download(t, f, tool, "example.com/b@v0.1.0")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	install := "install -n " + tool
	if want := []string{"mod download", install, install, install, "install -n example.com/b@v0.1.0"}; !slices.Equal(f.calls, want) {
		t.Errorf("go calls %q; want %q", f.calls, want)
	}
	if want := []time.Duration{10 * time.Second, 30 * time.Second}; !slices.Equal(f.sleeps, want) {
		t.Errorf("slept %v; want %v", f.sleeps, want)
	}
	if want := "::warning::'resolve " + tool + "' failed (attempt 1 of 3); retrying in 10s\n"; !strings.Contains(stderr, want) {
		t.Errorf("stderr lacks %q:\n%s", want, stderr)
	}
	if n := strings.Count(stderr, proxyError); n != 2 {
		t.Errorf("the failed resolutions wrote their output %d times; want 2:\n%s", n, stderr)
	}
	if strings.Contains(stderr, "example.com/b") {
		t.Errorf("stderr names the tool that succeeded:\n%s", stderr)
	}
}

func TestUnitAPersistentFailureFailsTheStepAfterThreeAttempts(t *testing.T) {
	f := &fakeGo{failOn: "mod download", failures: 99}
	stderr, err := download(t, f, "example.com/a@v1.2.3")
	if err == nil {
		t.Fatalf("Download succeeded; want a failure\n%s", stderr)
	}
	if want := []string{"mod download", "mod download", "mod download"}; !slices.Equal(f.calls, want) {
		t.Errorf("go calls %q; want %q: no later command may run", f.calls, want)
	}
	if want := []time.Duration{10 * time.Second, 30 * time.Second}; !slices.Equal(f.sleeps, want) {
		t.Errorf("slept %v; want %v", f.sleeps, want)
	}
	if want := "::error::'go mod download' failed 3 times; the Go module proxy is unreachable or a module is missing\n"; !strings.Contains(stderr, want) {
		t.Errorf("stderr lacks %q:\n%s", want, stderr)
	}
}

// TestMain turns the test binary into the go command for
// TestUnitEveryCommandRunsWithGOWORKOff, which runs it through the default
// Run. The helper prints the GOWORK it was started with.
func TestMain(m *testing.M) {
	if os.Getenv("GOMODDOWNLOAD_TEST_GO") == "1" {
		fmt.Printf("GOWORK=%s\n", os.Getenv("GOWORK"))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestUnitEveryCommandRunsWithGOWORKOff(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOMODDOWNLOAD_TEST_GO", "1")
	// An inherited GOWORK must not reach the command.
	t.Setenv("GOWORK", "/elsewhere/go.work")
	var stderr bytes.Buffer
	if err := Download(t.Context(), Settings{Go: self, Stderr: &stderr}); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), "GOWORK=off") {
		t.Errorf("the command's output %q; want GOWORK=off", stderr.String())
	}
}

func TestUnitTheToolImportsOnlyTheStandardLibrary(t *testing.T) {
	const self = "github.com/weaveplatform/infraweave/internal/devtools/gomoddownload"
	for _, file := range []string{"internal/devtools/gomoddownload/download.go", "tools/gomoddownload/main.go"} {
		src, err := repofiles.Read(t, file)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(path, ".") && path != self {
				t.Errorf("%s imports %q; the tool may import only the standard library", file, path)
			}
		}
	}
}

func TestUnitUnsetSettingsTakeTheirDefaults(t *testing.T) {
	f := &fakeGo{}
	if err := Download(t.Context(), Settings{Tools: []string{"example.com/a@v1.2.3"}, Run: f.run}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"mod download", "install -n example.com/a@v1.2.3"}; !slices.Equal(f.calls, want) {
		t.Errorf("go calls %q; want %q", f.calls, want)
	}
}

func TestUnitAMissingGoCommandFailsEveryAttempt(t *testing.T) {
	var stderr bytes.Buffer
	f := &fakeGo{}
	missing := filepath.Join(t.TempDir(), "no-such-go")
	err := Download(t.Context(), Settings{Go: missing, Sleep: f.sleep, Stderr: &stderr})
	if err == nil {
		t.Fatal("Download succeeded with no go command; want a failure")
	}
	if want := []time.Duration{10 * time.Second, 30 * time.Second}; !slices.Equal(f.sleeps, want) {
		t.Errorf("slept %v; want %v", f.sleeps, want)
	}
	if !strings.Contains(stderr.String(), "::error::'go mod download' failed 3 times") {
		t.Errorf("stderr lacks the failure annotation:\n%s", stderr.String())
	}
}
