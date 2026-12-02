package tunnel

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/deps"
)

func TestUnitPinnedRefusesAnUnpinnedArchitecture(t *testing.T) {
	_, release, err := Pinned(t.Context(), "unpinned")
	if !errors.Is(err, deps.ErrToolPin) {
		t.Errorf("Pinned(unpinned) = %v", err)
	}
	if release == nil || release(t.Context()) != nil {
		t.Error("Pinned returned no release")
	}
}

func TestUnitSessionFilesAreOnePrivateBoundedDocument(t *testing.T) {
	dir := t.TempDir()
	var value tunnelSession
	if err := readPrivateJSON(filepath.Join(dir, "missing.json"), &value); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file = %v", err)
	}
	for name, body := range map[string]string{
		"tail.json":    `{"id":"a"}{}`,
		"unknown.json": `{"id":"a","pid":1}`,
		"large.json":   strings.Repeat(" ", 4097) + `{"id":"a"}`,
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := readPrivateJSON(path, &value); !errors.Is(err, ErrTunnel) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if runtime.GOOS != "windows" {
		shared := filepath.Join(dir, "shared.json")
		if err := os.WriteFile(shared, []byte(`{"id":"a"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(shared, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := readPrivateJSON(shared, &value); !errors.Is(err, ErrTunnel) {
			t.Errorf("a file others may read = %v", err)
		}
	}
	if err := writePrivateJSON(filepath.Join(dir, "missing", "x.json"), value); !errors.Is(err, ErrTunnel) {
		t.Errorf("a write below a missing directory = %v", err)
	}
	if err := writePrivateJSON(filepath.Join(dir, "x.json"), make(chan int)); !errors.Is(err, ErrTunnel) {
		t.Errorf("a write of what JSON cannot encode = %v", err)
	}
}

func TestUnitRunRefusesADirectoryItCannotOwn(t *testing.T) {
	if err := Run(t.Context(), tunnelFixture(t.Context(), "ready", ""), filepath.Join(t.TempDir(), "missing")); !errors.Is(err, ErrTunnel) {
		t.Errorf("Run in a missing directory = %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ready.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := tunnelFixture(t.Context(), "ready", "")
	if err := Run(t.Context(), cmd, dir); !errors.Is(err, ErrTunnel) || cmd.Process != nil {
		t.Errorf("Run beside an earlier readiness = %v", err)
	}
}

func TestUnitProcessRefusesWhatItCannotTunnel(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ binary, origin, dir string }{
		{"b", "http://127.0.0.1", dir},
		{"b", "http://127.0.0.1:70000", dir},
		{"", "http://127.0.0.1:1", dir},
		{"b", "https://127.0.0.1:1", dir},
		{"b", "http://127.0.0.1:1/path", dir},
		{"b", "http://127.0.0.1:1", filepath.Join(dir, "missing")},
	} {
		if _, err := Process(t.Context(), tc.binary, tc.origin, tc.dir); !errors.Is(err, ErrTunnel) {
			t.Errorf("Process(%q, %q, %q) = %v", tc.binary, tc.origin, tc.dir, err)
		}
	}
}
