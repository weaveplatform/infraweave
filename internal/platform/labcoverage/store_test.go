package labcoverage

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUnitStoreCoverageArchiveIsAtomic(t *testing.T) {
	t.Parallel()
	const hash = "0123456789abcdef0123456789abcdef"
	const other = "edcba9876543210fedcba9876543210f"
	tests := []struct {
		name    string
		entries []string
		ok      bool
	}{
		{"matching pair", []string{"covmeta." + hash, "covcounters." + hash + ".1.2"}, true},
		{"mismatched pair", []string{"covmeta." + hash, "covcounters." + other + ".1.2"}, false},
		{"missing counters", []string{"covmeta." + hash}, false},
		{"path traversal", []string{"../covmeta." + hash, "covcounters." + hash + ".1.2"}, false},
		{"extra payload", []string{"covmeta." + hash, "covcounters." + hash + ".1.2", "config.yaml"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var stream bytes.Buffer
			archive := tar.NewWriter(&stream)
			for _, name := range tc.entries {
				if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: 1}); err != nil {
					t.Fatal(err)
				}
				if _, err := archive.Write([]byte{1}); err != nil {
					t.Fatal(err)
				}
			}
			if err := archive.Close(); err != nil {
				t.Fatal(err)
			}
			directory := filepath.Join(t.TempDir(), "snapshot")
			if err := Store(&stream, directory); (err == nil) != tc.ok || Present(directory) != tc.ok {
				t.Fatalf("Store = %v, snapshot present = %v", err, Present(directory))
			}
			if !tc.ok {
				if _, err := os.Stat(directory); !os.IsNotExist(err) {
					t.Fatalf("invalid data left the destination behind: %v", err)
				}
			}
		})
	}
}

func TestUnitStoreRefusesEmptyCoverageAndAnUnusableDestination(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	var stream bytes.Buffer
	archive := tar.NewWriter(&stream)
	if err := archive.WriteHeader(&tar.Header{Name: "covmeta.0123456789abcdef0123456789abcdef", Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(directory, "snapshot")
	if err := Store(&stream, destination); !errors.Is(err, errArchive) {
		t.Fatalf("empty metadata: %v", err)
	}
	if _, err := os.Stat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty metadata left a snapshot: %v", err)
	}
	if err := os.WriteFile(destination, []byte("existing file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Store(&stream, filepath.Join(destination, "snapshot")); err == nil {
		t.Fatal("store accepted a file as the destination parent")
	}
}
