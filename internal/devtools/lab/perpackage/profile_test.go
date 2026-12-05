package perpackage_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/perpackage"
)

func merged(t *testing.T, profiles ...string) (string, error) {
	t.Helper()
	p := perpackage.NewProfile()
	for _, raw := range profiles {
		if err := p.Add(strings.NewReader(raw)); err != nil {
			return "", err
		}
	}
	var b strings.Builder
	if _, err := p.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	return b.String(), nil
}

func TestUnitCountsSumAndASetBlockStaysSet(t *testing.T) {
	got, err := merged(t, "mode: atomic\nm/b.go:1.1,2.2 1 2\nm/a.go:1.1,2.2 1 0\n\n", "mode: atomic\nm/b.go:1.1,2.2 1 3\n")
	if err != nil || got != "mode: atomic\nm/a.go:1.1,2.2 1 0\nm/b.go:1.1,2.2 1 5\n" {
		t.Errorf("atomic = %q, %v", got, err)
	}
	got, err = merged(t, "mode: set\nm/a.go:1.1,2.2 1 1\n", "mode: set\nm/a.go:1.1,2.2 1 0\nm/b.go:1.1,2.2 1 0\n")
	if err != nil || got != "mode: set\nm/a.go:1.1,2.2 1 1\nm/b.go:1.1,2.2 1 0\n" {
		t.Errorf("set = %q, %v", got, err)
	}
	if got, err := merged(t); err != nil || got != "mode: atomic\n" {
		t.Errorf("nothing = %q, %v", got, err)
	}
}

func TestUnitAProfileThatIsNoProfileIsRefused(t *testing.T) {
	for name, profiles := range map[string][]string{
		"another mode":  {"mode: atomic\n", "mode: set\n"},
		"no mode line":  {"m/a.go:1.1,2.2 1 0\n"},
		"empty":         {"\n"},
		"no count":      {"mode: atomic\nm/a.go:1.1,2.2 1 x\n"},
		"a minus count": {"mode: atomic\nm/a.go:1.1,2.2 1 -1\n"},
		"no block":      {"mode: atomic\nm/a.go 1\n"},
		"one field":     {"mode: atomic\nnothing\n"},
		"a long line":   {"mode: atomic\n" + strings.Repeat("x", 1<<21) + "\n"},
	} {
		if _, err := merged(t, profiles...); !errors.Is(err, perpackage.ErrProfile) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitAProfileFileIsReadAndWritten(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in.out")
	if err := os.WriteFile(in, []byte("mode: atomic\nm/a.go:1.1,2.2 1 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := perpackage.NewProfile()
	if err := p.AddFile(in); err != nil {
		t.Fatal(err)
	}
	if err := p.AddFile(filepath.Join(dir, "absent.out")); !errors.Is(err, os.ErrNotExist) || !errors.Is(err, perpackage.ErrProfile) {
		t.Errorf("an absent profile: %v", err)
	}
	bad := filepath.Join(dir, "bad.out")
	if err := os.WriteFile(bad, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.AddFile(bad); !errors.Is(err, perpackage.ErrProfile) || !strings.Contains(err.Error(), bad) {
		t.Errorf("a bad profile: %v", err)
	}
	out := filepath.Join(dir, "a", "b", "coverage.out")
	if err := p.WriteFile(out); err != nil {
		t.Fatal(err)
	}
	if err := p.WriteFile(filepath.Join(in, "below")); !errors.Is(err, perpackage.ErrProfile) {
		t.Errorf("a profile below a file: %v", err)
	}
	if err := p.WriteFile(dir); !errors.Is(err, perpackage.ErrProfile) {
		t.Errorf("a profile at a directory: %v", err)
	}
	if _, err := p.WriteTo(failing{}); !errors.Is(err, perpackage.ErrProfile) {
		t.Errorf("an unwritable writer: %v", err)
	}
}
