package gocache_test

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/gocache"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

var now = time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)

func writeEntry(t *testing.T, dir, name, content string) string {
	t.Helper()
	file := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// cache writes a cache holding three entries and what is no entry: Go's
// README and trim.txt, and a directory of another name.
func cache(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"0a/0a11-a": "action", "0a/0a11-d": "output", "ff/ff22-d": "other",
		"README": "cache", "trim.txt": "1", "fuzz/x": "corpus",
	} {
		writeEntry(t, dir, name, content)
	}
	return dir
}

func runGocache(t *testing.T, s gocache.Settings, args ...string) (string, error) {
	t.Helper()
	cmd := gocache.NewCommand(func(*cobra.Command) (gocache.Settings, error) { return s, nil }, gocache.Tools{Now: func() time.Time { return now }})
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestUnitAJobPacksTheEntriesItUsedOrWroteAfterAging(t *testing.T) {
	dir := cache(t)
	out, err := runGocache(t, gocache.Settings{Directory: dir}, "age")
	if err != nil || out != "2026-12-06T10:00:00Z\n" {
		t.Fatalf("age = %q, %v", out, err)
	}
	for _, name := range []string{"0a/0a11-a", "0a/0a11-d", "ff/ff22-d"} {
		info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil || !info.ModTime().Equal(now.Add(-gocache.Age)) {
			t.Errorf("%s: %v, %v", name, info.ModTime(), err)
		}
	}
	if info, err := os.Stat(filepath.Join(dir, "README")); err != nil || info.ModTime().Equal(now.Add(-gocache.Age)) {
		t.Errorf("README, no entry, was aged: %v", err)
	}

	// The job uses one entry, as Go marks it, and writes another.
	used := filepath.Join(dir, "0a", "0a11-a")
	if err := os.Chtimes(used, now, now); err != nil {
		t.Fatal(err)
	}
	writeEntry(t, dir, "7c/7c33-d", "new")
	if err := os.Chtimes(filepath.Join(dir, "7c", "7c33-d"), now, now); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "go-cache.tar.zst")
	out, err = runGocache(t, gocache.Settings{Directory: dir, Since: "2026-12-06T10:00:00Z", Output: archive}, "pack")
	if err != nil || !strings.HasPrefix(out, "Go cache: packed 2 of 4 entries, used or written since 2026-12-06T10:00:00Z, into ") {
		t.Fatalf("pack = %q, %v", out, err)
	}

	into := cache(t)
	out, err = runGocache(t, gocache.Settings{Directory: into}, "unpack", archive, archive)
	if err != nil || out != "Go cache: unpacked 4 entries from 2 archives.\n" {
		t.Fatalf("unpack = %q, %v", out, err)
	}
	if raw, err := repofiles.Read(t, filepath.Join(into, "7c", "7c33-d")); err != nil || string(raw) != "new" {
		t.Errorf("the written entry = %q, %v", raw, err)
	}
	if info, err := os.Stat(filepath.Join(into, "7c", "7c33-d")); err != nil || !info.ModTime().Equal(now) {
		t.Errorf("the unpacked entry's time: %v, %v", info.ModTime(), err)
	}
	if out, err := runGocache(t, gocache.Settings{}); err != nil || !strings.Contains(out, "unpack") {
		t.Errorf("gocache alone = %q, %v; want its help", out, err)
	}
}

// id is a 32-byte hash in hex, every byte b.
func id(b byte) string {
	return strings.Repeat(fmt.Sprintf("%02x", b), 32)
}

// index is Go's index entry, in the file <action>-a, naming the output
// file <output>-d of size bytes.
func index(output string, size int) string {
	return fmt.Sprintf("v1 %s %s %20d %20d\n", id(0xee), output, size, now.UnixNano())
}

// A test that reruns and writes an output the cache holds already, such as
// the same coverage profile, writes a new index entry naming that output
// and leaves the output's time where age set it. The pack carries the
// output with the entry, or the next job finds the entry, not its output,
// and reruns the test.
func TestUnitPackCarriesTheAgedOutputANewIndexEntryNames(t *testing.T) {
	dir := t.TempDir()
	written := id(0x1a)[:2] + "/" + id(0x1a) + "-a"
	same := id(0x2b)[:2] + "/" + id(0x2b) + "-d"
	aged := id(0x3c)[:2] + "/" + id(0x3c) + "-a"
	other := id(0x4d)[:2] + "/" + id(0x4d) + "-d"
	malformed := "5e/5e11-a"
	writeEntry(t, dir, written, index(id(0x2b), 6))
	writeEntry(t, dir, same, "output")
	writeEntry(t, dir, aged, index(id(0x4d), 5))
	writeEntry(t, dir, other, "other")
	writeEntry(t, dir, malformed, strings.Repeat("x", len(index(id(0x4d), 5))))
	since, n, err := gocache.Aged(dir, now)
	if err != nil || n != 5 {
		t.Fatalf("age: %d entries, %v", n, err)
	}
	for _, name := range []string{written, malformed} {
		if err := os.Chtimes(filepath.Join(dir, filepath.FromSlash(name)), now, now); err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(t.TempDir(), "go-cache.tar.zst")
	r, err := gocache.Pack(dir, archive, since)
	if err != nil || r.Packed != 3 || r.Entries != 5 {
		t.Fatalf("pack = %+v, %v; want 3 of 5 packed", r, err)
	}
	into := t.TempDir()
	if _, err := gocache.Unpack(into, []string{archive}, now); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{written: true, same: true, malformed: true, aged: false, other: false} {
		if _, err := os.Stat(filepath.Join(into, filepath.FromSlash(name))); (err == nil) != want {
			t.Errorf("%s unpacked = %t, want %t", name, err == nil, want)
		}
	}
}

// archived writes a zstd-compressed tar of the headers, each with content.
func archived(t *testing.T, headers ...tar.Header) string {
	t.Helper()
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(zw)
	for _, h := range headers {
		content := ""
		if h.Typeflag == tar.TypeReg {
			content = "content"
		}
		h.Size = int64(len(content))
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "a.tar.zst")
	if err := os.WriteFile(file, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestUnitTheGocacheCommandsRefuseWhatIsNoCacheOrSetting(t *testing.T) {
	for name, archive := range map[string]string{
		"an escaping name":               archived(t, tar.Header{Typeflag: tar.TypeReg, Name: "../0a/x"}),
		"a name below no hash directory": archived(t, tar.Header{Typeflag: tar.TypeReg, Name: "README"}),
		"a nested name":                  archived(t, tar.Header{Typeflag: tar.TypeReg, Name: "0a/b/c"}),
		"a link":                         archived(t, tar.Header{Typeflag: tar.TypeSymlink, Name: "0a/x", Linkname: "/etc/passwd"}),
		"not zstd":                       writeEntry(t, t.TempDir(), "x.tar.zst", "plain"),
		"a missing archive":              filepath.Join(t.TempDir(), "missing.tar.zst"),
	} {
		if _, err := gocache.Unpack(t.TempDir(), []string{archive}, now); !errors.Is(err, gocache.ErrCache) {
			t.Errorf("%s: %v", name, err)
		}
	}
	file := writeEntry(t, t.TempDir(), "file", "")
	if _, err := gocache.Unpack(filepath.Join(file, "cache"), []string{archived(t, tar.Header{Typeflag: tar.TypeReg, Name: "0a/x"})}, now); !errors.Is(err, gocache.ErrCache) {
		t.Errorf("unpack below a file: %v", err)
	}
	missing := filepath.Join(t.TempDir(), "missing")
	if _, _, err := gocache.Aged(missing, now); !errors.Is(err, gocache.ErrCache) {
		t.Errorf("age of no cache: %v", err)
	}
	if _, err := gocache.Pack(missing, filepath.Join(t.TempDir(), "a.tar.zst"), now); !errors.Is(err, gocache.ErrCache) {
		t.Errorf("pack of no cache: %v", err)
	}
	if _, err := gocache.Pack(cache(t), filepath.Join(missing, "a.tar.zst"), now); !errors.Is(err, gocache.ErrCache) {
		t.Errorf("pack into a missing directory: %v", err)
	}
	for _, c := range []struct {
		s    gocache.Settings
		args []string
	}{
		{gocache.Settings{}, []string{"age"}},
		{gocache.Settings{Directory: cache(t)}, []string{"pack"}},
		{gocache.Settings{Directory: cache(t), Output: "a", Since: "today"}, []string{"pack"}},
		{gocache.Settings{}, []string{"unpack", "a"}},
	} {
		if _, err := runGocache(t, c.s, c.args...); !errors.Is(err, gocache.ErrSettings) {
			t.Errorf("%v with %+v: %v", c.args, c.s, err)
		}
	}
	failing := errors.New("no settings")
	for _, args := range [][]string{{"age"}, {"pack"}, {"unpack", "a"}} {
		cmd := gocache.NewCommand(func(*cobra.Command) (gocache.Settings, error) { return gocache.Settings{}, failing }, gocache.Tools{Now: time.Now})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(args)
		if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, failing) {
			t.Errorf("%v with settings that fail to load: %v", args, err)
		}
	}
	for _, args := range [][]string{{"age"}, {"pack"}, {"unpack", "a"}} {
		s := gocache.Settings{Directory: missing, Output: filepath.Join(t.TempDir(), "a"), Since: "2026-12-06T10:00:00Z"}
		if _, err := runGocache(t, s, args...); !errors.Is(err, gocache.ErrCache) {
			t.Errorf("%v of a missing cache: %v", args, err)
		}
	}
}

func TestUnitUnpackRefusesATruncatedArchiveAndAnEntryItCannotWrite(t *testing.T) {
	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "0a/x", Size: 1000, Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(make([]byte, 1000)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write(raw.Bytes()[:600]); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	truncated := writeEntry(t, t.TempDir(), "truncated.tar.zst", buf.String())
	if _, err := gocache.Unpack(t.TempDir(), []string{truncated}, now); !errors.Is(err, gocache.ErrCache) {
		t.Errorf("a truncated archive: %v", err)
	}
	into := t.TempDir()
	if err := os.MkdirAll(filepath.Join(into, "0a", "x"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := gocache.Unpack(into, []string{archived(t, tar.Header{Typeflag: tar.TypeReg, Name: "0a/x"})}, now); !errors.Is(err, gocache.ErrCache) {
		t.Errorf("an entry where a directory is: %v", err)
	}
}

// An entry or a hash directory the job cannot read fails the pack rather
// than leaving it out unseen.
func TestUnitPackFailsOnAnEntryItCannotRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions do not stop this user's reads")
	}
	entry := id(0x1a)[:2] + "/" + id(0x1a) + "-a"
	for _, name := range []string{"0a/0a11-a", "0a", entry} {
		dir := cache(t)
		writeEntry(t, dir, entry, index(id(0x2b), 6))
		locked := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		if _, err := gocache.Pack(dir, filepath.Join(t.TempDir(), "a.tar.zst"), now.Add(-24*time.Hour)); !errors.Is(err, gocache.ErrCache) {
			t.Errorf("pack with %s unreadable: %v", name, err)
		}
	}
}
