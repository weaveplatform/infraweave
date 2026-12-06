package mtimes

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrMtimes is returned when the tree cannot be read or a time cannot be
// set.
var ErrMtimes = errors.New("mtimes")

// Git runs git with args in the repository and returns its standard
// output.
type Git func(ctx context.Context, args ...string) (string, error)

// Result counts what Set changed.
type Result struct {
	Files, Dirs int
}

// DirTime is the time Set gives every directory. Go's test cache keys a
// directory a test lists by its own stat and its entries' names and
// stats, so a time every checkout shares keys a listing on what the
// directory holds alone; the files a test reads below it are keyed on
// their own.
var DirTime = time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)

// Epoch is the earliest time a file's content maps to. Every content time
// falls in [Epoch, DirTime): in the past, as Go's test cache refuses to
// cache a test that opened a file modified within its last two seconds,
// and on a 100-nanosecond tick, the finest time NTFS stores, so Windows
// reads back exactly the time macOS and Linux do.
var Epoch = time.Date(1980, time.January, 1, 0, 0, 0, 0, time.UTC)

// tick is the resolution of a content time.
const tick = 100 * time.Nanosecond

// GitDir is the repository's git directory, whose time git moves whenever
// it takes its index lock.
const GitDir = ".git"

// The git queries Set asks. ls-tree names each file of HEAD with the
// object ID of its content; --full-tree lists from the root whatever the
// directory git runs in.
var (
	treeArgs  = []string{"ls-tree", "-r", "-z", "--full-tree", "HEAD"}
	dirtyArgs = []string{"diff", "--no-renames", "--name-only", "-z", "HEAD"}
)

// Set sets every regular file of HEAD's tree in the repository at root to
// the time its content maps to, then every directory holding one of those
// files and, through StampRoot, the root and every directory in it to
// DirTime. Go's test cache keys a file a test opens by its size and
// modification time and a directory by its own and its entries' stats,
// and a time taken from content alone is the same in every checkout that
// holds that content: a pull request's and the squash merge's of it
// alike, where a commit's time would differ. It reads HEAD's tree alone,
// so a shallow checkout is enough. A path missing from the working tree,
// a symbolic link or any other file that is not regular keeps its time,
// and so does a file that differs from HEAD or that HEAD does not hold:
// stamped with HEAD's content's time, an edit of the same size would
// replay a stale result.
func Set(ctx context.Context, git Git, root string) (Result, error) {
	tree, err := git(ctx, treeArgs...)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrMtimes, err)
	}
	dirty, err := git(ctx, dirtyArgs...)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrMtimes, err)
	}
	objects, err := ParseTree(tree)
	if err != nil {
		return Result{}, err
	}
	changed := strings.Split(dirty, "\x00")
	var r Result
	dirs := map[string]bool{".": true}
	for _, file := range slices.Sorted(maps.Keys(objects)) {
		if slices.Contains(changed, file) {
			continue
		}
		full := filepath.Join(root, filepath.FromSlash(file))
		info, err := os.Lstat(full)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return r, fmt.Errorf("%w: %w", ErrMtimes, err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		when, err := ContentTime(objects[file])
		if err != nil {
			return r, err
		}
		if err := os.Chtimes(full, when, when); err != nil {
			return r, fmt.Errorf("%w: %w", ErrMtimes, err)
		}
		r.Files++
		for dir := path.Dir(file); dir != "."; dir = path.Dir(dir) {
			dirs[dir] = true
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(dirs)) {
		if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(dir)), DirTime, DirTime); err != nil {
			return r, fmt.Errorf("%w: %w", ErrMtimes, err)
		}
	}
	top, err := StampRoot(root)
	for _, dir := range top {
		dirs[dir] = true
	}
	r.Dirs = len(dirs)
	return r, err
}

// StampRoot sets root and every directory directly in it to DirTime and
// returns them, as slash-separated paths relative to root. A listing of
// the root holds each entry's stat, and their times move without any
// tracked file changing: git's index lock moves .git's, and the outputs
// a build writes below cover and bin move theirs. A run restamps them
// before its tests list the root. A symbolic link and a worktree's .git
// file are left alone.
func StampRoot(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMtimes, err)
	}
	stamped := []string{"."}
	for _, e := range entries {
		if e.IsDir() {
			stamped = append(stamped, e.Name())
		}
	}
	for _, dir := range stamped {
		if err := os.Chtimes(filepath.Join(root, dir), DirTime, DirTime); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMtimes, err)
		}
	}
	return stamped, nil
}

// ParseTree reads the output of treeArgs' git ls-tree into each blob's
// path and object ID. Entries of another type, such as a submodule's
// commit, are left out. An entry without its tab-separated path or its
// three fields fails it.
func ParseTree(tree string) (map[string]string, error) {
	objects := map[string]string{}
	for entry := range strings.SplitSeq(tree, "\x00") {
		if entry == "" {
			continue
		}
		meta, file, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || file == "" || len(fields) != 3 {
			return nil, fmt.Errorf("%w: git ls-tree printed %q where a tree entry belongs", ErrMtimes, entry)
		}
		if fields[1] == "blob" {
			objects[file] = fields[2]
		}
	}
	return objects, nil
}

// idDigits is how many leading hexadecimal digits of an object ID
// ContentTime reads: 60 bits, which an int64 holds.
const idDigits = 15

// ContentTime is the time a blob's content maps to: Epoch plus the first
// 60 bits of its object ID, as a count of ticks, modulo the ticks between
// Epoch and DirTime. Object IDs are hashes of the content, so the time is
// spread evenly over that span, about 6.3e15 ticks; two contents of one
// file share a time, and so replay each other's results when they also
// share a size, with a chance of about one in 6e15. An object ID that is
// not hexadecimal, or shorter than 15 digits, fails it.
func ContentTime(object string) (time.Time, error) {
	if len(object) < idDigits {
		return time.Time{}, fmt.Errorf("%w: %q is no object ID", ErrMtimes, object)
	}
	v, err := strconv.ParseInt(object[:idDigits], 16, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %q is no object ID", ErrMtimes, object)
	}
	span := int64(DirTime.Sub(Epoch) / tick)
	return Epoch.Add(time.Duration(v%span) * tick), nil
}
