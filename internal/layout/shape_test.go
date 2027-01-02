package layout

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// rootFile is what a file in a domain's root may be called: the constructor
// and its further wiring, the bindings of its api, the registration of its
// instruments, and the package documentation.
var rootFile = regexp.MustCompile(`^(doc|domain(_[a-z0-9_]+)?|bind_[a-z0-9_]+|metrics(_[a-z0-9_]+)?)\.go$`)

// shapeProblems holds internal/ in repo to the domains and shared directories,
// and each of domains to one shape: a root of wiring over api, core, adapters
// and a test kit, with every rule in a named area of core.
func shapeProblems(repo fs.FS, domains []string) []string {
	var out []string
	report := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	list := func(dir string) []fs.DirEntry {
		entries, err := fs.ReadDir(repo, dir)
		if err != nil {
			report("%v", err)
		}
		// Finder writes .DS_Store into any directory it opens.
		return slices.DeleteFunc(entries, func(e fs.DirEntry) bool { return strings.HasPrefix(e.Name(), ".") })
	}

	for _, e := range list("internal") {
		switch n := e.Name(); {
		case !e.IsDir():
			report("internal/%s: internal/ holds directories alone", n)
		case !slices.Contains(domains, n) && !slices.Contains(shared, n):
			report("internal/%s: neither a domain of the declared graph nor a shared directory", n)
		}
	}
	for _, d := range domains {
		root := path.Join("internal", d)
		names := map[string]bool{}
		for _, e := range list(root) {
			n := e.Name()
			names[n] = true
			switch {
			case e.IsDir() && !slices.Contains([]string{"api", "core", "adapters", d + "test"}, n):
				report("%s/%s: a domain holds api, core, adapters and %stest", root, n, d)
			case !e.IsDir() && !strings.HasSuffix(n, "_test.go") && !rootFile.MatchString(n):
				report("%s/%s: a domain's root holds doc.go, domain.go, domain_*.go, bind_*.go and metrics*.go", root, n)
			}
		}
		for _, n := range []string{"doc.go", "domain.go", "core", "adapters"} {
			if !names[n] {
				report("%s has no %s", root, n)
			}
		}
		for _, dir := range []string{"core", "adapters"} {
			if !names[dir] {
				continue
			}
			for _, e := range list(path.Join(root, dir)) {
				if !e.IsDir() {
					report("%s/%s/%s: %s holds directories alone, each named for what it owns", root, dir, e.Name(), dir)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

func TestUnitDomainShape(t *testing.T) {
	for _, p := range shapeProblems(repofiles.FS(t, "."), Domains()) {
		t.Error(p)
	}
}

func TestUnitDomainShapeRules(t *testing.T) {
	conforming := []string{
		"internal/runs/doc.go", "internal/runs/domain.go", "internal/runs/domain_queue.go", "internal/runs/bind_stacks.go",
		"internal/runs/metrics.go", "internal/runs/domain_test.go", "internal/runs/anything_test.go", "internal/runs/api/api.go",
		"internal/runs/core/trigger/trigger.go", "internal/runs/adapters/postgres/postgres.go", "internal/runs/runstest/runstest.go",
		"internal/platform/tx/tx.go", "internal/.DS_Store", "internal/runs/core/.DS_Store",
	}
	for name, tc := range map[string]struct {
		add, drop string
		want      []string
	}{
		"conforming":          {},
		"file under internal": {add: "internal/doc.go", want: []string{"internal/doc.go: internal/ holds directories alone"}},
		"undeclared domain": {
			add:  "internal/plans/doc.go",
			want: []string{"internal/plans: neither a domain of the declared graph nor a shared directory"},
		},
		"second internal": {
			add:  "internal/runs/internal/core/core.go",
			want: []string{"internal/runs/internal: a domain holds api, core, adapters and runstest"},
		},
		"another domain's test kit": {
			add:  "internal/runs/vcstest/vcstest.go",
			want: []string{"internal/runs/vcstest: a domain holds api, core, adapters and runstest"},
		},
		"rules in the root": {
			add:  "internal/runs/queue.go",
			want: []string{"internal/runs/queue.go: a domain's root holds doc.go, domain.go, domain_*.go, bind_*.go and metrics*.go"},
		},
		"core without an area": {
			add:  "internal/runs/core/core.go",
			want: []string{"internal/runs/core/core.go: core holds directories alone, each named for what it owns"},
		},
		"adapter without a directory": {
			add:  "internal/runs/adapters/adapters.go",
			want: []string{"internal/runs/adapters/adapters.go: adapters holds directories alone, each named for what it owns"},
		},
		"no constructor": {drop: "internal/runs/domain.go", want: []string{"internal/runs has no domain.go"}},
		"no core":        {drop: "internal/runs/core/", want: []string{"internal/runs has no core"}},
		"no internal":    {drop: "internal/", want: []string{"open internal/runs: file does not exist", "open internal: file does not exist"}},
	} {
		t.Run(name, func(t *testing.T) {
			repo := fstest.MapFS{}
			for _, f := range append(slices.Clone(conforming), tc.add) {
				if f != "" && (tc.drop == "" || !strings.HasPrefix(f, tc.drop)) {
					repo[f] = &fstest.MapFile{}
				}
			}
			got := shapeProblems(repo, []string{"runs"})
			if name == "no internal" {
				got = slices.DeleteFunc(got, func(p string) bool { return strings.Contains(p, " has no ") })
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

func TestUnitGraph(t *testing.T) {
	g := Graph()
	for d, apis := range g {
		for _, a := range apis {
			if _, ok := g[a]; !ok || a == d {
				t.Errorf("%s declares %s, which is no other domain", d, a)
			}
		}
	}
	if !slices.Contains(g["runs"], "stacks") {
		t.Errorf("runs may import %v, without stacks", g["runs"])
	}
	g["runs"][0] = "changed"
	if slices.Contains(Graph()["runs"], "changed") {
		t.Error("a caller's change reaches the declared graph")
	}
}
