package gomoddownload

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

const goStub = `#!/usr/bin/env bash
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

const sleepStub = `#!/usr/bin/env bash
echo "$1" >> "$STUB_DIR/sleeps"
`

func TestUnitModuleDownloads(t *testing.T) {
	script, err := repofiles.Read(t, ".github/actions/go-mod-download/download.sh")
	if err != nil {
		t.Fatal(err)
	}
	const install = "install -n example.com/a@v1.2.3"
	for _, tc := range []struct {
		name, failOn, message string
		failures              int
		fails                 bool
		tools, calls, sleeps  []string
	}{
		{
			name: "module graph and tools", tools: []string{"example.com/a/cmd/a@v1.2.3", "example.com/b@v0.1.0"},
			calls: []string{"mod download", "install -n example.com/a/cmd/a@v1.2.3", "install -n example.com/b@v0.1.0"},
		},
		{
			name: "transient failure", failOn: "mod download", failures: 1, calls: []string{"mod download", "mod download"},
			sleeps: []string{"10"}, message: "::warning::'go mod download' failed (attempt 1 of 3); retrying in 10s",
		},
		{
			name: "tool resolution", failOn: "install", failures: 2, tools: []string{"example.com/a@v1.2.3"},
			calls: []string{"mod download", install, install, install}, sleeps: []string{"10", "30"}, message: "INTERNAL_ERROR",
		},
		{
			name: "persistent failure", failOn: "mod download", failures: 99, fails: true, tools: []string{"example.com/a@v1.2.3"},
			calls: []string{"mod download", "mod download", "mod download"}, sleeps: []string{"10", "30"},
			message: "::error::'go mod download' failed 3 times; the Go module proxy is unreachable or a module is missing",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range map[string]string{"go": goStub, "sleep": sleepStub} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.CommandContext(t.Context(), "bash", append([]string{"-s", "--"}, tc.tools...)...)
			cmd.Stdin = strings.NewReader(strings.ReplaceAll(string(script), "\r\n", "\n"))
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
				"STUB_DIR="+dir, "STUB_FAIL_ON="+tc.failOn, "STUB_FAILURES="+strconv.Itoa(tc.failures))
			log, err := cmd.CombinedOutput()
			if (err != nil) != tc.fails || !strings.Contains(string(log), tc.message) {
				t.Fatalf("exit %v, output %s", err, log)
			}
			for name, want := range map[string][]string{"calls": tc.calls, "sleeps": tc.sleeps} {
				if got := recordedLines(t, filepath.Join(dir, name)); !slices.Equal(got, want) {
					t.Errorf("%s = %v, want %v", name, got, want)
				}
			}
		})
	}
}

func recordedLines(t *testing.T, file string) []string {
	t.Helper()
	raw, err := repofiles.Read(t, file)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}
