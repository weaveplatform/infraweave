package coverflush

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
)

const (
	meta     = "covmeta.0123456789abcdef"
	counters = "covcounters.0123456789abcdef.42.1700000000000000000"
)

// bucket keeps what Put stored, by key, and fails a Put of a key in fail.
type bucket struct {
	mu   sync.Mutex
	puts map[string][]byte
	fail string
}

func newBucket() *bucket { return &bucket{puts: map[string][]byte{}} }

func (b *bucket) Put(_ context.Context, key string, r io.Reader, size int64) (objectstore.Object, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return objectstore.Object{}, err
	}
	if int64(len(raw)) != size {
		return objectstore.Object{}, objectstore.ErrSize
	}
	if key == b.fail {
		return objectstore.Object{}, errors.New("the store refuses")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.puts[key] = raw
	return objectstore.Object{Size: size}, nil
}

func (b *bucket) keys() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Sorted(maps.Keys(b.puts))
}

func (*bucket) Get(context.Context, string) (io.ReadCloser, error) {
	return nil, objectstore.ErrNotFound
}
func (*bucket) Head(context.Context, string) (int64, error) { return 0, objectstore.ErrNotFound }
func (*bucket) Delete(context.Context, string) error        { return errors.New("upload never deletes") }

func (*bucket) SignURL(context.Context, string, string, time.Duration, objectstore.Constraints) (objectstore.Signed, error) {
	return objectstore.Signed{}, errors.New("upload signs nothing")
}

// write puts a whole file in dir at once, as a -cover binary does: a reader
// polling dir never sees name without its content.
func write(t *testing.T, dir, name, content string) {
	t.Helper()
	partial := filepath.Join(dir, "partial."+name)
	if err := os.WriteFile(partial, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(partial, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

func TestUnitUploadWaitsForCountersThenUploadsEveryFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, meta, "meta")
	write(t, dir, "tmp."+counters+"123", "half written")
	write(t, dir, "unrelated.txt", "not coverage")
	b := newBucket()
	term := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- Upload(t.Context(), term, UploadSettings{Dir: dir, Prefix: "coverage", Wait: 10 * time.Second}, b, "task-1", io.Discard)
	}()
	select {
	case err := <-done:
		t.Fatalf("upload returned before SIGTERM: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if keys := b.keys(); len(keys) != 0 {
		t.Fatalf("uploaded %v before SIGTERM", keys)
	}
	close(term)
	select {
	case err := <-done:
		t.Fatalf("upload returned before the counters: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	write(t, dir, counters, "counters")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	want := []string{"coverage/task-1/" + counters, "coverage/task-1/" + meta}
	if got := b.keys(); !slices.Equal(got, want) {
		t.Errorf("uploaded %v, want %v", got, want)
	}
	if string(b.puts["coverage/task-1/"+counters]) != "counters" {
		t.Errorf("counters uploaded as %q", b.puts["coverage/task-1/"+counters])
	}
	if _, err := os.Stat(filepath.Join(dir, counters)); err != nil {
		t.Errorf("upload removed a local file: %v", err)
	}
}

func TestUnitUploadGivesUpAfterItsWaitAndUploadsTheMetaFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, meta, "meta")
	b := newBucket()
	term := make(chan struct{})
	close(term)
	var log bytes.Buffer
	started := time.Now()
	if err := Upload(t.Context(), term, UploadSettings{Dir: dir, Prefix: "coverage", Wait: 200 * time.Millisecond}, b, "task-2", &log); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed < 200*time.Millisecond {
		t.Errorf("upload gave up after %s, before its wait", elapsed)
	}
	if got := b.keys(); !slices.Equal(got, []string{"coverage/task-2/" + meta}) {
		t.Errorf("uploaded %v", got)
	}
	if !strings.Contains(log.String(), "did not exit cleanly") {
		t.Errorf("log %q names no missing counters", log.String())
	}
}

func TestUnitUploadFailsWithoutAMetaFileOrWhenAPutFails(t *testing.T) {
	term := make(chan struct{})
	close(term)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Upload(cancelled, make(chan struct{}), UploadSettings{Dir: t.TempDir()}, newBucket(), "h", io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("upload cancelled before SIGTERM = %v", err)
	}
	empty := UploadSettings{Dir: t.TempDir(), Prefix: "coverage"}
	if err := Upload(t.Context(), term, empty, newBucket(), "h", io.Discard); !errors.Is(err, ErrCoverage) || !strings.Contains(err.Error(), "no -cover build") {
		t.Errorf("upload of an empty directory = %v", err)
	}
	dir := t.TempDir()
	write(t, dir, meta, "meta")
	write(t, dir, counters, "counters")
	b := newBucket()
	b.fail = "coverage/h/" + counters
	if err := Upload(
		t.Context(),
		term,
		UploadSettings{Dir: dir, Prefix: "coverage"},
		b,
		"h",
		io.Discard,
	); !errors.Is(err, ErrCoverage) ||
		!strings.Contains(err.Error(), counters) {
		t.Errorf("upload with a refused put = %v", err)
	}
	if got := b.keys(); !slices.Equal(got, []string{"coverage/h/" + meta}) {
		t.Errorf("the other file was not uploaded: %v", got)
	}
}

// procs is a proc file system of the processes named by ID.
func procs(t *testing.T, names map[int]string) string {
	t.Helper()
	root := t.TempDir()
	for pid, name := range names {
		dir := filepath.Join(root, strconv.Itoa(pid))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, dir, "comm", name+"\n")
	}
	if err := os.Mkdir(filepath.Join(root, "self"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "99"), 0o700); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestUnitArchiveSignalsTheNamedProcessAndTarsNewCounters(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, meta, "meta")
	old := "covcounters.0123456789abcdef.41.1600000000000000000"
	write(t, dir, old, "archived before")
	var signalled []int
	ps := Processes{
		Proc: procs(t, map[int]string{1: "infraweave", 2: "pause", 7: "infraweave", 12: "infraweave-cove"}),
		Self: 7,
		Signal: func(pid int) error {
			signalled = append(signalled, pid)
			write(t, dir, counters, "counters")
			return nil
		},
	}
	var out bytes.Buffer
	if err := Archive(t.Context(), ArchiveSettings{Dir: dir, Process: "infraweave", Wait: 5 * time.Second}, ps, &out); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(signalled, []int{1}) {
		t.Errorf("signalled %v, want the named process alone", signalled)
	}
	into := t.TempDir()
	names, err := Extract(&out, into)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{meta, counters}; !slices.Equal(names, want) {
		t.Errorf("archived %v, want %v", names, want)
	}
	if raw, err := os.ReadFile(filepath.Join(into, counters)); err != nil || string(raw) != "counters" { //nolint:forbidigo // a file the test just extracted
		t.Errorf("extracted %q, %v", raw, err)
	}
}

func TestUnitArchiveFailsWithoutTheProcessOrItsCounters(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, meta, "meta")
	none := Processes{Proc: procs(t, map[int]string{2: "pause"}), Signal: func(int) error { return nil }}
	s := ArchiveSettings{Dir: dir, Process: "infraweave", Wait: 200 * time.Millisecond}
	if err := Archive(t.Context(), s, none, io.Discard); !errors.Is(err, ErrCoverage) || !strings.Contains(err.Error(), "no process is named infraweave") {
		t.Errorf("archive without the process = %v", err)
	}
	silent := Processes{Proc: procs(t, map[int]string{1: "infraweave"}), Signal: func(int) error { return nil }}
	if err := Archive(t.Context(), s, silent, io.Discard); !errors.Is(err, ErrCoverage) || !strings.Contains(err.Error(), "did not exit cleanly") {
		t.Errorf("archive of a process that writes nothing = %v", err)
	}
	refused := Processes{Proc: silent.Proc, Signal: func(int) error { return errors.New("operation not permitted") }}
	if err := Archive(t.Context(), s, refused, io.Discard); !errors.Is(err, ErrCoverage) || !strings.Contains(err.Error(), "not permitted") {
		t.Errorf("archive whose signal is refused = %v", err)
	}
	missing := Processes{Proc: filepath.Join(t.TempDir(), "absent"), Signal: func(int) error { return nil }}
	if err := Archive(t.Context(), s, missing, io.Discard); !errors.Is(err, ErrCoverage) {
		t.Errorf("archive without /proc = %v", err)
	}
}

func TestUnitExtractRefusesAnythingButTopLevelCoverageFiles(t *testing.T) {
	for name, typ := range map[string]byte{
		"../covmeta.1": tar.TypeReg, "sub/covmeta.1": tar.TypeReg, "kubeconfig": tar.TypeReg,
		`covmeta.1\..\x`: tar.TypeReg, "covmeta.2": tar.TypeSymlink,
	} {
		var tarred bytes.Buffer
		tw := tar.NewWriter(&tarred)
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: typ, Mode: 0o600, Linkname: "/etc/passwd"}); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := Extract(&tarred, t.TempDir()); !errors.Is(err, ErrCoverage) {
			t.Errorf("extract of %q = %v", name, err)
		}
	}
	if _, err := Extract(strings.NewReader("not a tar archive at all, long enough to be read as a header block"), t.TempDir()); !errors.Is(err, ErrCoverage) {
		t.Errorf("extract of no tar = %v", err)
	}
	if CoverageFile("covmeta.1") != true || CoverageFile("covcounters.1.2.3") != true || CoverageFile("tmp.covmeta.1") {
		t.Error("CoverageFile matches the wrong names")
	}
}
