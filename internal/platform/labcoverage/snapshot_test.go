package labcoverage

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitSnapshotArchiveRoundTrip(t *testing.T) {
	t.Parallel()
	const hash = "0123456789abcdef0123456789abcdef"
	files := map[string]string{"covmeta." + hash: "metadata", "covcounters." + hash + ".1.2": "counters"}
	source := t.TempDir()
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(source, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var archive bytes.Buffer
	if err := archiveSnapshot(&archive, source); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "snapshot")
	if err := Store(bytes.NewReader(archive.Bytes()), destination); err != nil || !Present(destination) {
		t.Fatalf("archive did not produce a complete snapshot: %v", err)
	}
	for name, want := range files {
		data, err := repofiles.Read(t, filepath.Join(destination, name))
		if err != nil || string(data) != want {
			t.Fatalf("retained %s = %q, %v", name, data, err)
		}
	}
	for _, limit := range []int{0, 512, archive.Len() - 1024} {
		if err := archiveSnapshot(&snapshotErrorWriter{remaining: limit}, source); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("snapshot writer did not report a failed transfer at byte %d: %v", limit, err)
		}
	}
	if err := archiveSnapshot(io.Discard, filepath.Join(source, "absent")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot did not report a missing archive source: %v", err)
	}
	for _, limit := range []int{1, 513} {
		interrupted := filepath.Join(t.TempDir(), "snapshot")
		if err := Store(bytes.NewReader(archive.Bytes()[:limit]), interrupted); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("reader did not report an interrupted transfer at byte %d: %v", limit, err)
		}
		if _, err := os.Stat(interrupted); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("interrupted transfer left a snapshot: %v", err)
		}
	}
	if err := Store(bytes.NewReader(archive.Bytes()), destination); err == nil || !Present(destination) {
		t.Fatalf("repeated transfer should preserve the existing complete snapshot: %v", err)
	}
}

type snapshotErrorWriter struct{ remaining int }

func (w *snapshotErrorWriter) Write(p []byte) (int, error) {
	if len(p) > w.remaining {
		written := w.remaining
		w.remaining = 0
		return written, io.ErrClosedPipe
	}
	w.remaining -= len(p)
	return len(p), nil
}

func TestUnitSnapshotReportsAnUnavailableScratchDirectory(t *testing.T) {
	t.Parallel()
	scratch := t.TempDir()
	if err := Write(io.Discard, filepath.Join(scratch, "absent")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot did not report the missing scratch parent: %v", err)
	}
	var archive bytes.Buffer
	if err := Write(&archive, scratch); err == nil {
		if err := Store(&archive, filepath.Join(t.TempDir(), "snapshot")); err != nil {
			t.Fatalf("test binary produced an incomplete runtime snapshot: %v", err)
		}
	} else if archive.Len() != 0 {
		t.Fatalf("snapshot streamed a partial archive after the runtime failed: %v", err)
	}
	files, err := os.ReadDir(scratch)
	if err != nil || len(files) != 0 {
		t.Fatalf("snapshot left runtime files in scratch: %v, %v", files, err)
	}
}

func TestUnitBufferKeepsAcceptedBytesAfterRejectingAnOversizedWrite(t *testing.T) {
	t.Parallel()
	var buffer Buffer
	const prefix = "snapshot data"
	if n, err := io.WriteString(&buffer, prefix); err != nil || n != len(prefix) {
		t.Fatalf("write = %d, %v", n, err)
	}
	if n, err := buffer.Write(make([]byte, MaximumSnapshotBytes)); !errors.Is(err, errArchive) || n != 0 {
		t.Fatalf("oversized write = %d, %v", n, err)
	}
	data, err := io.ReadAll(&buffer)
	if err != nil || string(data) != prefix {
		t.Fatalf("buffer returned %q, %v", data, err)
	}
}
