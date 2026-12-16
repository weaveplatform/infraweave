package reap_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
)

// execute runs reap with s as its loaded settings and returns what it
// printed and its error.
func execute(t *testing.T, f *fixture, s reap.Settings) (string, error) {
	t.Helper()
	cmd := reap.NewCommand(func(*cobra.Command) (reap.Settings, error) { return s, nil }, f.tools)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{})
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

// The command prints one line per owner and fails with ErrRemaining when
// anything may remain; a reap that leaves nothing passes.
func TestUnitReapCommandExitsNonZeroWhenResourcesRemain(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.put(t, "aws", "bucket", "buckets/left", labels("iw-lab-0030", "", pastTTL.Format(time.RFC3339)))
	f.put(t, "aws", fake.KindCluster, "clusters/taken", labels("iw-lab-0031", "", pastTTL.Format(time.RFC3339)))
	f.put(t, "azure", fake.KindCluster, "clusters/live", labels("iw-lab-0032", "", insideTTL.Format(time.RFC3339)))
	s := f.settings
	s.Bound = time.Millisecond
	out, err := execute(t, f, s)
	if !errors.Is(err, reap.ErrRemaining) || !strings.Contains(err.Error(), filepath.Join(s.Directory, reap.ReportFile)) {
		t.Errorf("the command returned %v", err)
	}
	for _, line := range []string{
		"iw-lab-0030 failed 0 destroyed 1 remaining\n",
		"iw-lab-0031 reaped 1 destroyed 0 remaining\n",
		"iw-lab-0032 skipped-inside-ttl 0 destroyed 0 remaining\n",
	} {
		if !strings.Contains(out, line) {
			t.Errorf("the output lacks %q:\n%s", line, out)
		}
	}

	s.Directory = filepath.Join(t.TempDir(), "second")
	f.put(t, "aws", "bucket", "buckets/left", labels("iw-lab-0030", "", insideTTL.Format(time.RFC3339)))
	if out, err := execute(t, f, s); err != nil || !strings.Contains(out, "iw-lab-0030 skipped-inside-ttl") {
		t.Errorf("a reap that leaves nothing of its own: %v\n%s", err, out)
	}
}

// An earlier reap's records are never mixed with this one's, and a reap
// that cannot start says why before it touches anything.
func TestUnitReapCommandRefusesANonEmptyDirectory(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.put(t, "aws", fake.KindCluster, "clusters/kept", labels("iw-lab-0033", "", pastTTL.Format(time.RFC3339)))
	s := f.settings
	if err := os.MkdirAll(s.Directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Directory, reap.ReportFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := execute(t, f, s); !errors.Is(err, reap.ErrReap) || !strings.Contains(err.Error(), "not new or empty") {
		t.Errorf("a non-empty directory: %v", err)
	}
	if left := f.left(t); len(left) != 1 {
		t.Errorf("a refused reap touched the clouds: %v", left)
	}
	for name, change := range map[string]func(*reap.Settings){
		"--directory is required":  func(s *reap.Settings) { s.Directory = "" },
		"--run-state is required":  func(s *reap.Settings) { s.RunState = "" },
		"--bound must be positive": func(s *reap.Settings) { s.Bound = 0 },
		"invalid run-state URI":    func(s *reap.Settings) { s.RunState = "s4://bucket" },
	} {
		bad := f.settings
		bad.Directory = filepath.Join(t.TempDir(), "new")
		change(&bad)
		if _, err := execute(t, f, bad); !errors.Is(err, reap.ErrReap) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	refused := errors.New("refused")
	tools := f.tools
	tools.Root = func() (string, error) { return "", refused }
	if _, err := reap.Reap(t.Context(), f.settings, tools); !errors.Is(err, refused) {
		t.Errorf("no repository root: %v", err)
	}
	tools.Root = f.tools.Root
	tools.Commands = &router{noHead: true}
	if _, err := reap.Reap(t.Context(), f.settings, tools); !errors.Is(err, reap.ErrReap) || !strings.Contains(err.Error(), "checked-out revision") {
		t.Errorf("no HEAD: %v", err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.Directory = file
	if _, err := execute(t, f, s); !errors.Is(err, reap.ErrReap) {
		t.Errorf("a file as the directory: %v", err)
	}
	tools.Root = nil
	if _, err := reap.Reap(t.Context(), f.settings, tools); !errors.Is(err, reap.ErrReap) {
		t.Errorf("no repository root at all: %v", err)
	}
}
