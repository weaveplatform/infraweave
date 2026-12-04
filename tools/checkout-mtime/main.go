// checkout-mtime sets tracked files' mtimes to the last commit that
// changed them, allowing Go to reuse cached test results on CI runners.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

func main() {
	if err := restore(context.Background()); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func restore(ctx context.Context) error {
	files, err := exec.CommandContext(ctx, "git", "ls-files", "-z").Output()
	if err != nil {
		return fmt.Errorf("list tracked files: %w", err)
	}
	log, err := exec.CommandContext(ctx, "git", "log", "--first-parent", "--diff-merges=first-parent",
		"--no-renames", "--name-only", "-z", "--format=%x00%ct%x00").Output()
	if err != nil {
		return fmt.Errorf("read Git file times: %w", err)
	}
	dates, err := fileTimes(log)
	if err != nil {
		return err
	}
	for name := range bytes.SplitSeq(files, []byte{0}) {
		if len(name) == 0 {
			continue
		}
		t, ok := dates[string(name)]
		if !ok {
			return fmt.Errorf("no commit time for %q in the checkout history", name)
		}
		file := filepath.FromSlash(string(name))
		info, err := os.Lstat(file)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", file, err)
		}
		if info.Mode().IsRegular() {
			if err := os.Chtimes(file, t, t); err != nil {
				return fmt.Errorf("set commit time on %s: %w", file, err)
			}
		}
	}
	return nil
}

var errLog = errors.New("invalid Git file timestamp log")

func fileTimes(log []byte) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	chunks := bytes.Split(log, []byte{0})
	var when time.Time
	for i := 0; i < len(chunks)-1; i++ {
		name := chunks[i]
		if len(name) == 0 {
			i++
			secs, err := strconv.ParseInt(string(chunks[i]), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("%w: %w", errLog, err)
			}
			when = time.Unix(secs, 0)
			i++ // The first path of a commit is separated by a NUL and newline.
			if i+1 < len(chunks) && len(chunks[i+1]) > 0 {
				chunks[i+1] = bytes.TrimPrefix(chunks[i+1], []byte{'\n'})
			}
			continue
		}
		if _, set := out[string(name)]; !set {
			out[string(name)] = when
		}
	}
	return out, nil
}
