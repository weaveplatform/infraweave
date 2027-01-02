package perpackage_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/perpackage"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const module = "example.com/m"

// pkg is how the fake go answers one package's go test.
type pkg struct {
	out     string
	profile string
	code    int
}

// fakeGo answers go list with its packages' names and go test by writing
// the package's profile to -coverprofile and its output, and records each
// call's arguments.
type fakeGo struct {
	mu       sync.Mutex
	packages map[string]pkg
	order    []string
	listCode int
	// listed runs once go list has answered.
	listed func()
	calls  [][]string
}

func (f *fakeGo) Start(s command.Spec) (command.Process, error) {
	f.mu.Lock()
	f.calls = append(f.calls, slices.Clone(s.Args))
	f.mu.Unlock()
	p := &process{done: make(chan struct{})}
	defer close(p.done)
	if s.Args[0] == "list" {
		if f.listCode != 0 {
			_, _ = io.WriteString(s.Stderr, "pattern ./nothing: no packages\n")
			p.err = &command.ExitError{Code: f.listCode}
			return p, nil
		}
		_, _ = io.WriteString(s.Stdout, strings.Join(f.order, "\n")+"\n")
		if f.listed != nil {
			f.listed()
		}
		return p, nil
	}
	name := s.Args[len(s.Args)-1]
	b := f.packages[name]
	for _, a := range s.Args {
		if file, ok := strings.CutPrefix(a, "-coverprofile="); ok && b.profile != "" {
			if err := os.WriteFile(file, []byte(b.profile), 0o600); err != nil {
				return nil, err
			}
		}
	}
	_, _ = io.WriteString(s.Stdout, b.out)
	if b.code != 0 {
		p.err = &command.ExitError{Code: b.code}
	}
	return p, nil
}

type process struct {
	done chan struct{}
	err  error
}

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

func options(t *testing.T, out io.Writer) perpackage.Options {
	t.Helper()
	return perpackage.Options{
		Go: "go", Dir: t.TempDir(), Module: module, Flags: []string{"-race", "-run", "^TestUnit"},
		Packages: []string{"./..."}, Profile: filepath.Join(t.TempDir(), "unit", "coverage.out"), Parallel: 2, Out: out,
	}
}

func TestUnitEachPackageRunsAloneAndTheProfilesMerge(t *testing.T) {
	f := &fakeGo{order: []string{module + "/a", module + "/b", module + "/cmd/c"}, packages: map[string]pkg{
		module + "/a": {out: "ok  \t" + module + "/a\t0.1s\n", profile: "mode: atomic\nexample.com/m/a/a.go:1.1,2.2 1 3\nexample.com/m/b/b.go:1.1,2.2 2 0\n"},
		module + "/b": {out: "ok  \t" + module + "/b\t(cached)\n", profile: "mode: atomic\nexample.com/m/b/b.go:1.1,2.2 2 4\n"},
		module + "/cmd/c": {
			out: "\t" + module + "/cmd/c\t\tcoverage: 0.0% of statements\n", profile: "mode: atomic\nexample.com/m/cmd/c/main.go:1.1,2.2 1 0\n",
		},
	}}
	var out strings.Builder
	o := options(t, &out)
	res, err := perpackage.Run(t.Context(), f, o)
	if err != nil || len(res.Packages) != 3 || res.Cached != 1 || len(res.Failed) != 0 {
		t.Fatalf("Run = %+v, %v", res, err)
	}
	for _, want := range []string{"ok  \t" + module + "/a\t0.1s\n", "(cached)", "coverage: 0.0%"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in %q", want, out.String())
		}
	}
	raw, err := repofiles.Read(t, o.Profile)
	if err != nil {
		t.Fatal(err)
	}
	want := "mode: atomic\nexample.com/m/a/a.go:1.1,2.2 1 3\nexample.com/m/b/b.go:1.1,2.2 2 4\nexample.com/m/cmd/c/main.go:1.1,2.2 1 0\n"
	if string(raw) != want {
		t.Errorf("profile:\n%s\nwant:\n%s", raw, want)
	}
	if !slices.Equal(f.calls[0], []string{"list", "./..."}) {
		t.Errorf("first call %v", f.calls[0])
	}
	for _, c := range f.calls[1:] {
		if !slices.Equal(c[:4], []string{"test", "-race", "-run", "^TestUnit"}) || c[4] != "-covermode=atomic" ||
			c[5] != "-coverpkg="+module+"/..." || !strings.HasPrefix(c[6], "-coverprofile=") || len(c) != 8 {
			t.Errorf("go %v", c)
		}
	}
}

func TestUnitAFailedPackageFailsTheRunAfterEveryPackageRan(t *testing.T) {
	f := &fakeGo{order: []string{module + "/a", module + "/b"}, packages: map[string]pkg{
		module + "/a": {out: "--- FAIL: TestUnitA\nFAIL\t" + module + "/a\t0.1s\n", code: 1},
		module + "/b": {out: "ok  \t" + module + "/b\t0.1s\n", profile: "mode: atomic\nexample.com/m/b/b.go:1.1,2.2 2 4\n"},
	}}
	var out strings.Builder
	o := options(t, &out)
	res, err := perpackage.Run(t.Context(), f, o)
	if !errors.Is(err, perpackage.ErrTest) || !strings.Contains(err.Error(), "1 of 2 packages failed: "+module+"/a") ||
		!slices.Equal(res.Failed, []string{module + "/a"}) {
		t.Fatalf("Run = %+v, %v", res, err)
	}
	if !strings.Contains(out.String(), "--- FAIL: TestUnitA") || !strings.Contains(out.String(), "ok  \t"+module+"/b") {
		t.Errorf("output %q", out.String())
	}
	if raw, err := repofiles.Read(t, o.Profile); err != nil || !strings.Contains(string(raw), "b.go") {
		t.Errorf("profile %s, %v", raw, err)
	}
}

func TestUnitAPackageListThatFailsOrIsEmptyRunsNothing(t *testing.T) {
	if _, err := perpackage.Run(t.Context(), &fakeGo{listCode: 1}, options(t, io.Discard)); !errors.Is(err, perpackage.ErrTest) ||
		!strings.Contains(err.Error(), "no packages") {
		t.Errorf("a failing list: %v", err)
	}
	if _, err := perpackage.Run(t.Context(), &fakeGo{}, options(t, io.Discard)); !errors.Is(err, perpackage.ErrTest) ||
		!strings.Contains(err.Error(), "names no package") {
		t.Errorf("an empty list: %v", err)
	}
}

func TestUnitAProfileThatDoesNotParseOrAnUnwritableOutputFailsTheRun(t *testing.T) {
	f := &fakeGo{order: []string{module + "/a"}, packages: map[string]pkg{module + "/a": {out: "ok\n", profile: "not a profile\n"}}}
	if _, err := perpackage.Run(t.Context(), f, options(t, io.Discard)); !errors.Is(err, perpackage.ErrProfile) {
		t.Errorf("a bad profile: %v", err)
	}
	f.packages[module+"/a"] = pkg{out: "ok\n", profile: "mode: atomic\n"}
	if _, err := perpackage.Run(t.Context(), f, options(t, failing{})); !errors.Is(err, perpackage.ErrTest) {
		t.Errorf("an unwritable output: %v", err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	o := options(t, io.Discard)
	o.Profile = filepath.Join(file, "coverage.out")
	if _, err := perpackage.Run(t.Context(), f, o); !errors.Is(err, perpackage.ErrProfile) {
		t.Errorf("a profile below a file: %v", err)
	}
}

func TestUnitACancelledRunStartsNoMorePackages(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	f := &fakeGo{order: []string{module + "/a", module + "/b"}, packages: map[string]pkg{}, listed: cancel}
	o := options(t, io.Discard)
	o.Parallel = 0
	if _, err := perpackage.Run(ctx, f, o); !errors.Is(err, perpackage.ErrTest) || !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled run: %v", err)
	}
	if len(f.calls) != 1 {
		t.Errorf("a run cancelled after go list started %v", f.calls[1:])
	}
}

type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, errors.New("closed") }
