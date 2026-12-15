package lab

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/mtimes"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// unitGo answers go list with two packages and passes each package's go
// test from the cache, writing a profile of one covered block; a package
// named in fail fails.
type unitGo struct {
	mu    sync.Mutex
	specs []command.Spec
	fail  string
}

func (u *unitGo) Start(s command.Spec) (command.Process, error) {
	u.mu.Lock()
	u.specs = append(u.specs, s)
	u.mu.Unlock()
	if s.Args[0] == "list" {
		_, _ = io.WriteString(s.Stdout, acceptancerun.Module+"/a\n"+acceptancerun.Module+"/b\n")
		return done{}, nil
	}
	pkg := s.Args[len(s.Args)-1]
	for _, a := range s.Args {
		if file, ok := strings.CutPrefix(a, "-coverprofile="); ok {
			if err := os.WriteFile(file, []byte("mode: atomic\n"+pkg+"/x.go:1.1,2.2 1 1\n"), 0o600); err != nil {
				return nil, err
			}
		}
	}
	if pkg == u.fail {
		_, _ = io.WriteString(s.Stdout, "FAIL\t"+pkg+"\n")
		return exited{}, nil
	}
	_, _ = io.WriteString(s.Stdout, "ok  \t"+pkg+"\t(cached)\n")
	return done{}, nil
}

// exited is a process that exited 1.
type exited struct{ done }

func (exited) Wait() error { return &command.ExitError{Code: 1} }

func TestUnitUnitRunsEachPackageOnTheCacheAndMergesTheProfiles(t *testing.T) {
	repo := repository(t)
	if err := os.Mkdir(filepath.Join(repo, mtimes.GitDir), 0o750); err != nil {
		t.Fatal(err)
	}
	tl, _ := labTools(t, repo)
	u := &unitGo{}
	tl.commands = u
	out, errOut, code := runWith(t, tl, "unit", "--parallel", "1")
	if code != 0 || !strings.HasSuffix(out, "unit: 2 packages, 2 replayed from the cache, 0 failed\n") {
		t.Fatalf("unit: %d\n%s\n%s", code, out, errOut)
	}
	raw, err := repofiles.Read(t, filepath.Join(repo, filepath.FromSlash(UnitProfile)))
	if err != nil || strings.Count(string(raw), "x.go") != 2 {
		t.Errorf("profile %s: %v", raw, err)
	}
	test := u.specs[1]
	if !slices.Equal(test.Args[:6], []string{"test", "-race", "-run", "^TestUnit", "-skip", "^TestUnitRepository"}) || test.Dir != repo ||
		!slices.Contains(test.Env, "GOWORK=off") || !slices.Contains(test.Env, acceptancerun.EnvNoGitLocks) ||
		slices.Contains(test.Env, acceptancerun.FIPSEnv[0]) {
		t.Errorf("go %v in %s with %v", test.Args, test.Dir, test.Env)
	}
	if info, err := os.Stat(filepath.Join(repo, mtimes.GitDir)); err != nil || !info.ModTime().Equal(mtimes.DirTime) {
		t.Errorf("the git directory was not restamped: %v", err)
	}
	if !slices.Equal(u.specs[0].Args, []string{"list", "./..."}) {
		t.Errorf("go %v", u.specs[0].Args)
	}
}

func TestUnitUnitAllTurnsTheCacheOffAndFIPSSetsTheModule(t *testing.T) {
	repo := repository(t)
	tl, _ := labTools(t, repo)
	u := &unitGo{fail: acceptancerun.Module + "/b"}
	tl.commands = u
	profile := filepath.Join(t.TempDir(), "unit.out")
	out, errOut, code := runWith(t, tl, "unit", "--all", "--fips", "--packages", "./a ./b", "--profile", profile)
	if code != 1 || !strings.Contains(errOut, "1 of 2 packages failed") || !strings.Contains(out, "1 replayed from the cache, 1 failed") {
		t.Fatalf("unit: %d\n%s\n%s", code, out, errOut)
	}
	test := u.specs[1]
	if !slices.Equal(test.Args[:8], []string{"test", "-count=1", "-shuffle=on", "-race", "-run", "^TestUnit", "-skip", "^TestUnitRepository"}) ||
		!slices.Contains(test.Env, acceptancerun.FIPSEnv[0]) || !slices.Contains(test.Env, acceptancerun.FIPSEnv[1]) {
		t.Errorf("go %v with %v", test.Args, test.Env)
	}
	if !slices.Equal(u.specs[0].Args, []string{"list", "./a", "./b"}) {
		t.Errorf("go %v", u.specs[0].Args)
	}
	if _, err := repofiles.Read(t, profile); err != nil {
		t.Errorf("no profile at --profile: %v", err)
	}
	tl.dir = t.TempDir()
	if _, errOut, code := runWith(t, tl, "unit"); code != 1 || !strings.Contains(errOut, "go.mod") {
		t.Errorf("unit outside the repository: %d %s", code, errOut)
	}
}
