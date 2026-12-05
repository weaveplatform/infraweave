package perpackage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
)

// ErrTest is returned when a package fails or go cannot list or test the
// packages.
var ErrTest = errors.New("go test")

// listBound bounds go list, which loads the packages without building them.
const listBound = 5 * time.Minute

// Options are one run of go test over packages, one invocation each.
type Options struct {
	// Go is the go executable; Dir the module root it runs in; Env its
	// whole environment.
	Go  string
	Dir string
	Env []string
	// Module is the main module's path. Every package's run instruments
	// Module/..., so a package's tests count toward every module package
	// they reach.
	Module string
	// Flags are the go test flags of every package's run, such as -race
	// and -run; the coverage flags are added.
	Flags []string
	// Packages are the patterns go list resolves to the packages run.
	Packages []string
	// Profile is the file the merged coverage profile is written to.
	Profile string
	// Parallel is how many packages run at once; zero is the CPU count.
	Parallel int
	// Out receives each package's output whole, as the package finishes,
	// so the output of packages running at once never interleaves.
	Out io.Writer
	// Progress, when set, receives a heartbeat line, prefixed with Where,
	// for each package still running after a heartbeat interval.
	Progress *evidence.Progress
	Where    string
}

// Result is what a run did.
type Result struct {
	// Packages are the packages run, as go list names them.
	Packages []string
	// Cached counts the packages whose result Go's test cache replayed.
	Cached int
	// Failed are the packages whose go test failed, in the order they
	// finished.
	Failed []string
}

// Run runs go test once per package of o.Packages, o.Parallel at a time,
// and writes their coverage profiles merged into o.Profile. One invocation
// per package keeps each package's cache entry keyed on what its own test
// binary links: one invocation over many packages with a module-wide
// -coverpkg keys every package's entry on every package's coverage
// metadata, so a change to one package reruns them all. Every package
// runs whatever fails, and Run returns ErrTest naming the failed ones.
func Run(ctx context.Context, r command.Runner, o Options) (Result, error) {
	packages, err := list(ctx, r, o)
	if err != nil {
		return Result{}, err
	}
	tmp, err := os.MkdirTemp("", "infraweave-perpackage-")
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrTest, err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	parallel := o.Parallel
	if parallel <= 0 {
		parallel = runtime.NumCPU()
	}
	res := Result{Packages: packages}
	merged := NewProfile()
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		errs  error
		slots = make(chan struct{}, parallel)
	)
	for i, pkg := range packages {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			profile := filepath.Join(tmp, strconv.Itoa(i)+".out")
			var out bytes.Buffer
			args := append([]string{"test"}, o.Flags...)
			args = append(args, "-covermode=atomic", "-coverpkg="+o.Module+"/...", "-coverprofile="+profile, pkg)
			runErr := command.Run(ctx, r, command.Spec{
				Path: o.Go, Args: args, Dir: o.Dir, Env: o.Env, Stdout: &out, Stderr: &out, Label: "go test " + pkg,
				Progress: o.Progress, Where: o.Where,
			})
			mu.Lock()
			defer mu.Unlock()
			if _, err := o.Out.Write(out.Bytes()); err != nil {
				errs = errors.Join(errs, fmt.Errorf("%w: print %s: %w", ErrTest, pkg, err))
			}
			if runErr != nil {
				res.Failed = append(res.Failed, pkg)
			} else if bytes.Contains(out.Bytes(), []byte("\t(cached)")) {
				res.Cached++
			}
			if err := merged.AddFile(profile); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = errors.Join(errs, err)
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return res, fmt.Errorf("%w: %w", ErrTest, err)
	}
	if err := merged.WriteFile(o.Profile); err != nil {
		errs = errors.Join(errs, err)
	}
	if len(res.Failed) > 0 {
		errs = errors.Join(errs, fmt.Errorf("%w: %d of %d packages failed: %s", ErrTest, len(res.Failed), len(packages),
			strings.Join(res.Failed, " ")))
	}
	return res, errs
}

// list resolves o.Packages to import paths with go list.
func list(ctx context.Context, r command.Runner, o Options) ([]string, error) {
	var out, stderr bytes.Buffer
	err := command.Run(ctx, r, command.Spec{
		Path: o.Go, Args: append([]string{"list"}, o.Packages...), Dir: o.Dir, Env: o.Env,
		Stdout: &out, Stderr: &stderr, Bound: listBound, Label: "go list",
	})
	if err != nil {
		return nil, fmt.Errorf("%w: go list %s: %w: %s", ErrTest, strings.Join(o.Packages, " "), err, strings.TrimSpace(stderr.String()))
	}
	packages := strings.Fields(out.String())
	if len(packages) == 0 {
		return nil, fmt.Errorf("%w: go list %s names no package", ErrTest, strings.Join(o.Packages, " "))
	}
	return packages, nil
}
