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

// ErrMtimes is returned when the history cannot be read or a time cannot
// be set.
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

// GitDir is the repository's git directory, whose time git moves whenever
// it takes its index lock.
const GitDir = ".git"

// The git queries Set asks. The log's format puts a NUL before each
// commit's time, so an empty field marks the next field as a time and a
// path can never be read as one.
var (
	shallowArgs = []string{"rev-parse", "--is-shallow-repository"}
	filesArgs   = []string{"ls-files", "-z"}
	dirtyArgs   = []string{"diff", "--no-renames", "--name-only", "-z", "HEAD"}
	logArgs     = []string{"log", "--no-renames", "--name-only", "-z", "--format=%x00%ct", "HEAD"}
)

// Set sets every file tracked in the repository at root to the committer
// time of the newest commit reachable from HEAD that changed it, then
// every directory holding one of those files and, through StampRoot, the
// root and every directory in it to DirTime. Go's test cache keys a file a
// test opens by its size and modification time and a directory by its own
// and its entries' stats, so these times are the same in every checkout
// of a commit. A path
// missing from the working tree, a symbolic link or any other file that
// is not regular keeps its time, and so does a file that differs from
// HEAD or that no commit changed: stamped with an older commit's time, an
// edit of the same size would replay a stale result.
func Set(ctx context.Context, git Git, root string) (Result, error) {
	shallow, err := git(ctx, shallowArgs...)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrMtimes, err)
	}
	if strings.TrimSpace(shallow) == "true" {
		return Result{}, fmt.Errorf("%w: the repository is shallow, so every file would take the time of its boundary commit; "+
			"check out the full history (fetch-depth: 0 in CI)", ErrMtimes)
	}
	tracked, err := git(ctx, filesArgs...)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrMtimes, err)
	}
	dirty, err := git(ctx, dirtyArgs...)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrMtimes, err)
	}
	history, err := git(ctx, logArgs...)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrMtimes, err)
	}
	changed := strings.Split(dirty, "\x00")
	times, err := Parse(history)
	if err != nil {
		return Result{}, err
	}
	var r Result
	dirs := map[string]bool{".": true}
	for _, file := range strings.Split(tracked, "\x00") {
		when, ok := times[file]
		if file == "" || !ok || slices.Contains(changed, file) {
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

// Parse reads the output of logArgs' git log, newest commit first, into
// each path's time: that of the first commit that lists it. A commit
// whose time is no Unix time, or a path before any commit, fails it.
func Parse(history string) (map[string]time.Time, error) {
	times := map[string]time.Time{}
	var when time.Time
	header, first := false, false
	for _, field := range strings.Split(history, "\x00") {
		switch {
		case field == "":
			header = true
		case header:
			secs, err := strconv.ParseInt(field, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("%w: git log printed %q where a commit time belongs", ErrMtimes, field)
			}
			when, header, first = time.Unix(secs, 0), false, true
		case when.IsZero():
			return nil, fmt.Errorf("%w: git log printed the path %q before any commit time", ErrMtimes, field)
		default:
			if first {
				field, first = strings.TrimPrefix(field, "\n"), false
			}
			if _, seen := times[field]; !seen {
				times[field] = when
			}
		}
	}
	return times, nil
}
