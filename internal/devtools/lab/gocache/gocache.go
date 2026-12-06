package gocache

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Age is how far back Aged sets an entry's time. Go marks a cache entry as
// used by setting its time to now only when the time is more than an hour
// old, and trims an entry unused for five days, so an entry two hours old
// is marked by its first use and kept.
const Age = 2 * time.Hour

// maxEntry bounds one archived entry: Go's largest are linked test
// binaries.
const maxEntry = 4 << 30

// ErrCache is returned for a cache directory or archive that cannot be
// read or written.
var ErrCache = errors.New("go cache")

// entryDir matches the directories of Go's cache that hold its entries,
// named by the first byte of their hashes.
var entryDir = regexp.MustCompile(`^[0-9a-f]{2}$`)

// Aged sets the time of every entry in the cache dir to now minus Age and
// returns that time and the number of entries.
func Aged(dir string, now time.Time) (time.Time, int, error) {
	since := now.Add(-Age).Truncate(time.Second)
	n := 0
	err := entries(dir, func(name string, _ fs.FileInfo) error {
		n++
		if err := os.Chtimes(filepath.Join(dir, filepath.FromSlash(name)), since, since); err != nil {
			return fmt.Errorf("%w: %w", ErrCache, err)
		}
		return nil
	})
	if err != nil {
		return time.Time{}, 0, err
	}
	return since, n, nil
}

// Report is what Pack archived.
type Report struct {
	// Packed and Entries count the entries archived and those in the
	// cache; Bytes is the archive's size.
	Packed, Entries int
	Bytes           int64
}

// Pack writes the entries of the cache dir whose time is after since, the
// ones the job used or wrote since Aged, with the output each such index
// entry names, to out as a zstd-compressed tar.
func Pack(dir, out string, since time.Time) (*Report, error) {
	f, err := os.Create(out) //nolint:gosec // the caller's archive
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCache, err)
	}
	r, err := pack(dir, f, since)
	if cerr := f.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("%w: %w", ErrCache, cerr)
	}
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(out)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCache, err)
	}
	r.Bytes = info.Size()
	return r, nil
}

// cached is one entry of a cache directory.
type cached struct {
	name string
	info fs.FileInfo
}

func pack(dir string, w io.Writer, since time.Time) (*Report, error) {
	var all []cached
	if err := entries(dir, func(name string, info fs.FileInfo) error {
		all = append(all, cached{name, info})
		return nil
	}); err != nil {
		return nil, err
	}
	// Go does not rewrite an output it puts again with the same content, so
	// the output keeps its aged time while the index entry naming it is
	// new: a test that reruns and reads the same variables or writes the
	// same coverage profile as before writes such an entry. Packed without
	// its output, the index entry makes the next job rerun the test.
	keep := make(map[string]bool, len(all))
	for _, e := range all {
		if !e.info.ModTime().After(since) {
			continue
		}
		keep[e.name] = true
		named, err := output(dir, e)
		if err != nil {
			return nil, err
		}
		if named != "" {
			keep[named] = true
		}
	}
	zw, err := zstd.NewWriter(w)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCache, err)
	}
	tw := tar.NewWriter(zw)
	r := &Report{Entries: len(all)}
	for _, e := range all {
		if !keep[e.name] {
			continue
		}
		r.Packed++
		if err := add(tw, filepath.Join(dir, filepath.FromSlash(e.name)), e.name, e.info); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCache, err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCache, err)
	}
	return r, nil
}

// indexEntry matches Go's index entry, the file <action>-a: the format
// version, the action and output IDs in hex, and the output's size and
// time.
var indexEntry = regexp.MustCompile(`^v1 [0-9a-f]{64} ([0-9a-f]{64}) +[0-9]+ +[0-9]+\n$`)

// indexSize is the size of Go's index entry.
const indexSize = 175

// output returns the slash name of the output file the index entry e of
// the cache dir names, <output>-d in the directory of its first byte, or
// "" when e is no index entry.
func output(dir string, e cached) (string, error) {
	if !strings.HasSuffix(e.name, "-a") || e.info.Size() != indexSize {
		return "", nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(e.name))) //nolint:gosec // an entry of the caller's cache
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrCache, err)
	}
	m := indexEntry.FindSubmatch(raw)
	if m == nil {
		return "", nil
	}
	id := string(m[1])
	return id[:2] + "/" + id + "-d", nil
}

func add(tw *tar.Writer, file, name string, info fs.FileInfo) error {
	f, err := os.Open(file) //nolint:gosec // an entry of the caller's cache
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCache, err)
	}
	defer func() { _ = f.Close() }()
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: info.Size(), Mode: 0o644, ModTime: info.ModTime()}); err != nil {
		return fmt.Errorf("%w: %w", ErrCache, err)
	}
	if _, err := io.Copy(tw, f); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrCache, name, err)
	}
	return nil
}

// Unpack writes the entries of each archive into the cache dir, each
// with the time now, so the publishing job's cache keeps them all.
func Unpack(dir string, archives []string, now time.Time) (int, error) {
	n := 0
	for _, a := range archives {
		got, err := unpack(dir, a, now)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", a, err)
		}
		n += got
	}
	return n, nil
}

func unpack(dir, archive string, now time.Time) (int, error) {
	f, err := os.Open(archive) //nolint:gosec // the caller's archive
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrCache, err)
	}
	defer func() { _ = f.Close() }()
	zr, err := zstd.NewReader(f)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrCache, err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	n := 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return 0, fmt.Errorf("%w: %w", ErrCache, err)
		}
		parent, base := path.Split(h.Name)
		if h.Typeflag != tar.TypeReg || !entryDir.MatchString(path.Clean(parent)) || base == "" || path.Clean(h.Name) != h.Name ||
			h.Size < 0 || h.Size > maxEntry {
			return 0, fmt.Errorf("%w: %q is no cache entry", ErrCache, h.Name)
		}
		if err := write(filepath.Join(dir, filepath.FromSlash(h.Name)), tr, h.Size, now); err != nil {
			return 0, err
		}
		n++
	}
}

func write(file string, r io.Reader, size int64, now time.Time) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		return fmt.Errorf("%w: %w", ErrCache, err)
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec // below the caller's cache, its name checked
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCache, err)
	}
	if _, err := io.CopyN(f, r, size); err != nil {
		_ = f.Close()
		return fmt.Errorf("%w: %w", ErrCache, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("%w: %w", ErrCache, err)
	}
	if err := os.Chtimes(file, now, now); err != nil {
		return fmt.Errorf("%w: %w", ErrCache, err)
	}
	return nil
}

// entries calls fn with the slash name, relative to dir, and the stat of
// every entry of the cache dir, in os.ReadDir's order, by name.
func entries(dir string, fn func(name string, info fs.FileInfo) error) error {
	top, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCache, err)
	}
	for _, d := range top {
		if !d.IsDir() || !entryDir.MatchString(d.Name()) {
			continue
		}
		files, err := os.ReadDir(filepath.Join(dir, d.Name()))
		if err != nil {
			return fmt.Errorf("%w: %w", ErrCache, err)
		}
		for _, f := range files {
			if !f.Type().IsRegular() {
				continue
			}
			info, err := f.Info()
			if err != nil {
				return fmt.Errorf("%w: %w", ErrCache, err)
			}
			if err := fn(d.Name()+"/"+f.Name(), info); err != nil {
				return err
			}
		}
	}
	return nil
}
