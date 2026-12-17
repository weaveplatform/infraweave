package lab

import (
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// gitRecorder records the git commands it is asked to start, each of
// which passes.
type gitRecorder struct {
	mu    sync.Mutex
	specs []command.Spec
}

func (g *gitRecorder) Start(s command.Spec) (command.Process, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.specs = append(g.specs, s)
	return done{}, nil
}

func TestUnitSeedRepositoryNeedsOneURL(t *testing.T) {
	for _, args := range [][]string{{"seed-repository"}, {"seed-repository", "https://a.example/a.git", "https://b.example/b.git"}} {
		g := &gitRecorder{}
		tl, _ := labTools(t, t.TempDir())
		tl.commands = g
		if _, errOut, code := runWith(t, tl, args...); code != 1 || !strings.Contains(errOut, "accepts 1 arg(s)") || len(g.specs) != 0 {
			t.Errorf("%q = %d, %q, ran %d commands", args, code, errOut, len(g.specs))
		}
	}
	g := &gitRecorder{}
	tl, _ := labTools(t, t.TempDir())
	tl.commands, tl.git = g, "/usr/bin/git"
	tl.environ = func() []string { return []string{"PATH=/bin", "SEED_USER=seeder", "SEED_TOKEN=the-token"} }
	url := "https://git.example/acme/infra.git"
	if _, errOut, code := runWith(t, tl, "seed-repository", url); code != 0 {
		t.Fatalf("seed-repository = %d, %s", code, errOut)
	}
	last := g.specs[len(g.specs)-1]
	if last.Path != "/usr/bin/git" || last.Args[2] != url || !strings.Contains(strings.Join(last.Env, "\n"), "SEED_USER=seeder\nSEED_TOKEN=the-token") {
		t.Errorf("seed-repository's last git command = %s %q, environment %q", last.Path, last.Args, last.Env)
	}
}
