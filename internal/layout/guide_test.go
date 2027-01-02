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

const (
	guideFile = "docs/implementation/repo-layout.md"
	planFile  = "docs/implementation/plan.md"
)

var (
	// treeLine is a line of the guide's tree: its indentation, four
	// characters a level, then the names, then two spaces and a description.
	treeLine = regexp.MustCompile(`^((?:│   |    )*)(?:├── |└── )(\S+(?: \S+)*)(?:  +(.*))?$`)
	// phaseMark says which phases create what a tree line names.
	phaseMark = regexp.MustCompile(`\((P\d+[a-z]?(?:, P\d+[a-z]?)*)\)`)
	phaseRow  = regexp.MustCompile(`(?m)^\| (P\d+[a-z]?) [^|]*\| ([^|]+) \|`)
	braces    = regexp.MustCompile(`^(.*)\{([^{}]+)\}(.*)$`)
)

// named is a path the guide's tree names.
type named struct {
	path   string
	dir    bool
	phases []string
}

// expand is name with each {a,b} written out.
func expand(name string) []string {
	m := braces.FindStringSubmatch(name)
	if m == nil {
		return []string{name}
	}
	var out []string
	for _, alt := range strings.Split(m[2], ",") {
		out = append(out, expand(m[1]+alt+m[3])...)
	}
	return out
}

// guideTree reads the paths of the tree that starts at the line infraweave/. A
// description may run over several lines, and names with a placeholder such
// as <spec> are left out.
func guideTree(guide string) []named {
	_, tree, _ := strings.Cut(guide, "\ninfraweave/\n")
	tree, _, _ = strings.Cut(tree, "\n```")
	var (
		out     []named
		parents []string
		last    int
	)
	for _, line := range strings.Split(tree, "\n") {
		m := treeLine.FindStringSubmatch(line)
		if m == nil {
			mark(out[last:], line)
			continue
		}
		last = len(out)
		depth := len([]rune(m[1])) / 4
		names := strings.Fields(m[2])
		parent := path.Join(parents[:min(depth, len(parents))]...)
		parents = append(parents[:min(depth, len(parents))], names[0])
		for _, n := range names {
			if strings.ContainsAny(n, "<*") {
				continue
			}
			for _, x := range expand(n) {
				out = append(out, named{path: path.Join(parent, x), dir: strings.HasSuffix(x, "/")})
			}
		}
		mark(out[last:], m[3])
	}
	return out
}

func mark(entries []named, text string) {
	for _, m := range phaseMark.FindAllStringSubmatch(text, -1) {
		for i := range entries {
			entries[i].phases = append(entries[i].phases, strings.Split(m[1], ", ")...)
		}
	}
}

// guideProblems compares the guide's tree with repo: every package below
// roots is named, and every name exists or is marked with a phase that the
// plan does not call Done.
func guideProblems(repo fs.FS, roots []string) []string {
	var out []string
	read := func(p string) string {
		b, err := fs.ReadFile(repo, p)
		if err != nil {
			out = append(out, err.Error())
		}
		return string(b)
	}
	tree := guideTree(read(guideFile))
	status := map[string]string{}
	for _, m := range phaseRow.FindAllStringSubmatch(read(planFile), -1) {
		if _, ok := status[m[1]]; !ok {
			status[m[1]] = strings.TrimSpace(m[2])
		}
	}

	names := map[string]bool{}
	for _, n := range tree {
		if names[n.path] {
			out = append(out, n.path+" is named twice")
		}
		names[n.path] = true
		for _, p := range n.phases {
			if s, ok := status[p]; !ok {
				out = append(out, fmt.Sprintf("%s is marked %s, which is no phase of the plan", n.path, p))
			} else if s == "Done" {
				out = append(out, fmt.Sprintf("%s is marked %s, which the plan calls Done", n.path, p))
			}
		}
		info, err := fs.Stat(repo, n.path)
		switch {
		case err != nil && len(n.phases) == 0:
			out = append(out, n.path+" does not exist and is marked with no phase")
		case err == nil && info.IsDir() != n.dir:
			out = append(out, n.path+": a directory's name ends in /, and a file's does not")
		}
	}
	seen := map[string]bool{}
	if err := walkGo(repo, roots, func(p string) error {
		if dir := path.Dir(p); !seen[dir] {
			seen[dir] = true
			if !names[dir] {
				out = append(out, "package "+dir+" is not named")
			}
		}
		return nil
	}); err != nil {
		out = append(out, err.Error())
	}
	slices.Sort(out)
	return out
}

func TestUnitGuideNamesThePackages(t *testing.T) {
	for _, p := range guideProblems(repofiles.FS(t, "."), goRoots) {
		t.Errorf("%s: %s", guideFile, p)
	}
}

func TestUnitGuideNamesThePackagesDetects(t *testing.T) {
	const guide = "# Guide\n\n```text\ninternal/<domain>/\n├── ignored/\n```\n\n```text\ninfraweave/\n" +
		"├── internal/\n" +
		"│   ├── runs/            owns runs\n" +
		"│   │   ├── core/{machine,queue}/ api/\n" +
		"│   │   │                described below\n" +
		"│   │   └── gone/\n" +
		"│   ├── flows/           Flows, which a later phase\n" +
		"│   │                    creates (P2, P3)\n" +
		"│   ├── late/            (P1)\n" +
		"│   └── never/           (P9)\n" +
		"├── spec-<name>.yaml\n" +
		"├── go.mod/\n" +
		"└── go.mod\n" +
		"```\n\n├── after/\n"
	repo := fstest.MapFS{
		guideFile:                              {Data: []byte(guide)},
		planFile:                               {Data: []byte("| P1 First | Done | |\n| P2 Second | In progress | |\n| P3 Third | Not started | |\n| P1 First | moved |\n")},
		"go.mod":                               {},
		"internal/runs/domain.go":              {},
		"internal/runs/api/api.go":             {},
		"internal/runs/core/machine/edges.go":  {},
		"internal/runs/core/queue/queue.go":    {},
		"internal/runs/core/secret/secret.go":  {},
		"internal/runs/core/secret/another.go": {},
	}
	want := []string{
		"go.mod is named twice",
		"go.mod: a directory's name ends in /, and a file's does not",
		"internal/late is marked P1, which the plan calls Done",
		"internal/never is marked P9, which is no phase of the plan",
		"internal/runs/gone does not exist and is marked with no phase",
		"package internal/runs/core/secret is not named",
	}
	if got := guideProblems(repo, []string{"internal"}); !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	delete(repo, guideFile)
	delete(repo, planFile)
	if got := guideProblems(repo, []string{"tools"}); len(got) != 3 {
		t.Errorf("without a guide, a plan and the root: %q", got)
	}
}

// graphRow is a row of the guide's declared graph: a domain and what it
// imports.
var graphRow = regexp.MustCompile("(?m)^\\| `(\\w+)` \\| ([^|]*) \\|")

// guideGraphProblems names each domain whose row in the guide's declared graph
// differs from g, or comes before a domain it imports.
func guideGraphProblems(guide string, g map[string]Imports) []string {
	_, section, ok := strings.Cut(guide, "\n### Declared graph\n")
	if !ok {
		return []string{"has no section Declared graph"}
	}
	section, _, _ = strings.Cut(section, "\n## ")
	var out []string
	rows := map[string]bool{}
	for _, m := range graphRow.FindAllStringSubmatch(section, -1) {
		domain := m[1]
		want, ok := g[domain]
		if !ok {
			out = append(out, domain+" is no domain of the declared graph")
			continue
		}
		var got []string
		if m[2] != "none" {
			got = regexp.MustCompile(`\w+`).FindAllString(strings.ReplaceAll(m[2], "and ", ""), -1)
		}
		declared := slices.Clone(want.APIs)
		if want.IaC {
			declared = append(declared, "iac")
		}
		slices.Sort(got)
		slices.Sort(declared)
		if !slices.Equal(got, declared) {
			out = append(out, fmt.Sprintf("%s imports %v, and the graph declares %v", domain, got, declared))
		}
		for _, d := range want.APIs {
			if !rows[d] {
				out = append(out, domain+" stands above "+d+", which it imports")
			}
		}
		rows[domain] = true
	}
	for d := range g {
		if !rows[d] {
			out = append(out, d+" has no row")
		}
	}
	slices.Sort(out)
	return out
}

func TestUnitGuideGraph(t *testing.T) {
	b, err := fs.ReadFile(repofiles.FS(t, "."), guideFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range guideGraphProblems(string(b), graph) {
		t.Errorf("%s: %s", guideFile, p)
	}
}

func TestUnitGuideGraphDetects(t *testing.T) {
	g := map[string]Imports{
		"a": {}, "b": {APIs: []string{"a"}, IaC: true}, "c": {APIs: []string{"a", "b"}}, "d": {},
	}
	const head = "\n### Declared graph\n\n| Domain | Imports | Is handed |\n|---|---|---|\n"
	tests := map[string]struct {
		guide string
		want  []string
	}{
		"equal": {guide: head + "| `a` | none | |\n| `b` | a, and `iac` | |\n| `c` | a, b | x by `b` |\n| `d` | none | |\n"},
		"differs": {
			guide: head + "| `c` | a, b | |\n| `a` | none | |\n| `b` | a | |\n| `e` | none | |\n\n## Next\n\n| `d` | none | |\n",
			want: []string{
				"b imports [a], and the graph declares [a iac]", "c stands above a, which it imports",
				"c stands above b, which it imports", "d has no row", "e is no domain of the declared graph",
			},
		},
		"no section": {guide: "# Guide\n", want: []string{"has no section Declared graph"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := guideGraphProblems(tc.guide, g); !slices.Equal(got, tc.want) {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}
