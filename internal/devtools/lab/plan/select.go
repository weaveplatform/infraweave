package plan

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/graph"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// everythingFiles and everythingDirs are the closed run-everything list:
// the build, the workflows, the lint and coverage gates, the suite files
// and the selector itself. Every other path selects only what reads,
// links, covers or applies it.
var (
	everythingFiles = []string{"go.mod", "go.sum", "Makefile", ".golangci.yml", ".testcoverage.yml"}
	everythingDirs  = []string{".github/workflows", "test/lab/suites", "internal/devtools/lab/plan", "tools/infraweave-lab"}
)

// The image families and what selects each.
const (
	RunnerImages = "runner-images"
	ServerImage  = "server-image"
	// runnerImagesDir holds the runner images' definitions; the files of
	// runnerImagesIgnored describe or pin them and build nothing.
	runnerImagesDir = "deploy/images"
	// serverImageDir holds the server image's Dockerfile and build tooling.
	serverImageDir = "deploy/infraweave-image"
	// serverBinaryDir is the package the server image ships.
	serverBinaryDir = "cmd/infraweave"
)

var runnerImagesIgnored = []string{
	"deploy/images/images.lock.json", "deploy/images/upstream.json", "deploy/images/README.md", "deploy/images/IMPLEMENTATION.md",
}

// cause is one reason an entry was selected, with what --explain prints
// below it.
type cause struct {
	text string
	// chain is the import path from the entry's binary to the changed
	// package, the binary first.
	chain []string
	// files are the changed paths the cause rests on.
	files []string
	// via names the entry whose causes continue this one: a suite's
	// selected feature.
	via string
}

// input is everything selection reads. A nil graph, maps or features
// comes with the rule that explains it.
type input struct {
	base, head string
	// revision is set when the base or head rule applies.
	revision *Everything
	changed  []string
	// rootChanged are the changed paths directly at the root that the
	// change adds or deletes, both sides of a rename included.
	rootChanged []string
	graph       *graph.Graph
	goList      *Everything
	features    []feature
	featErr     *Everything
	fips        FIPSSelection
	maps        *selection.Maps
	mapsErr     *Everything
	catalog     *suite.Catalog
}

func under(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// pathRule returns the run-everything rule a changed path triggers.
func pathRule(changed []string) *Everything {
	for _, p := range changed {
		if slices.Contains(everythingFiles, p) || slices.ContainsFunc(everythingDirs, func(d string) bool { return under(p, d) }) {
			return &Everything{Rule: RulePath, Detail: "changed " + p}
		}
	}
	return nil
}

// selected is the plan under construction.
type selected struct {
	in      input
	plan    *Plan
	src     map[string][]string
	own     map[string][]string
	srcPkgs []string
	// featured are the selected features, by path.
	featured map[string]bool
}

func (s *selected) add(key string, cs ...cause) {
	s.plan.causes[key] = append(s.plan.causes[key], cs...)
}

func reasons(cs []cause) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.text
	}
	return out
}

// choose builds the plan of in.
func choose(in input) *Plan {
	p := &Plan{
		Schema: Schema, Base: in.base, Head: in.head,
		Unit: Section{Entries: []Entry{}}, Acc: Section{Entries: []Entry{}}, Suites: Section{Entries: []Entry{}},
		Images: Section{Entries: []Entry{}}, Features: FeaturesSection{Partitions: []Partition{}}, FIPS: in.fips,
		causes: map[string][]cause{},
	}
	if in.maps != nil {
		p.Maps = &in.maps.Commit
	}
	s := &selected{in: in, plan: p, src: map[string][]string{}, own: map[string][]string{}, featured: map[string]bool{}}
	for _, rule := range []*Everything{in.revision, pathRule(in.changed), in.goList, in.featErr, in.mapsErr} {
		if rule != nil {
			p.Everything = rule
			s.everything()
			return p
		}
	}
	s.packages()
	s.selectFeatures()
	s.images()
	s.suites()
	s.emptyReasons()
	return p
}

// everything fills every section with all its entries.
func (s *selected) everything() {
	c := cause{text: "everything: " + s.plan.Everything.Rule}
	if g := s.in.graph; g != nil {
		for _, pkg := range g.Packages() {
			s.packageEntry(pkg, []cause{c})
		}
	} else {
		s.plan.Unit.Reason = "go list failed, so no package is known; everything runs"
		s.plan.Acc.Reason = s.plan.Unit.Reason
	}
	for _, f := range s.in.features {
		s.featured[f.path] = true
		s.featureEntry(f, []cause{c})
	}
	if s.in.features == nil {
		s.plan.Features.Reason = "the features could not be read; everything runs"
	}
	for _, st := range s.in.catalog.Suites() {
		if st.Platform.RunnerLocal() {
			s.entry(&s.plan.Suites, "suite:", st.Name, []cause{c})
		}
	}
	s.entry(&s.plan.Images, "image:", RunnerImages, []cause{c})
	s.entry(&s.plan.Images, "image:", ServerImage, []cause{c})
}

func (s *selected) entry(sec *Section, kind, name string, cs []cause) {
	s.add(kind+name, cs...)
	sec.Entries = append(sec.Entries, Entry{Name: name, Reasons: reasons(cs)})
}

func (s *selected) packageEntry(pkg *graph.Package, cs []cause) {
	if !pkg.Unit && !pkg.Acc {
		return
	}
	s.add("package:"+pkg.ImportPath, cs...)
	e := Entry{Name: pkg.ImportPath, Reasons: reasons(cs)}
	if pkg.Unit {
		s.plan.Unit.Entries = append(s.plan.Unit.Entries, e)
	}
	if pkg.Acc {
		s.plan.Acc.Entries = append(s.plan.Acc.Entries, e)
	}
}

func (s *selected) featureEntry(f feature, cs []cause) {
	s.add("feature:"+f.path, cs...)
	for _, name := range f.pullRequestPartitions(s.in.catalog.Partitions()) {
		i := slices.IndexFunc(s.plan.Features.Partitions, func(q Partition) bool { return q.Name == name })
		if i < 0 {
			s.plan.Features.Partitions = append(s.plan.Features.Partitions, Partition{Name: name})
			i = len(s.plan.Features.Partitions) - 1
		}
		s.plan.Features.Partitions[i].Entries = append(s.plan.Features.Partitions[i].Entries, Entry{Name: f.path, Reasons: reasons(cs)})
	}
	order := s.in.catalog.Partitions().Names()
	slices.SortStableFunc(s.plan.Features.Partitions, func(a, b Partition) int {
		return slices.Index(order, a.Name) - slices.Index(order, b.Name)
	})
}

// packages selects each tested package whose own files changed, whose test
// binary links a changed package, or whose tests read a changed path.
func (s *selected) packages() {
	g := s.in.graph
	for _, f := range s.in.changed {
		pkg, source := g.Owner(f)
		switch {
		case pkg == nil:
		case source:
			s.src[pkg.ImportPath] = append(s.src[pkg.ImportPath], f)
		default:
			s.own[pkg.ImportPath] = append(s.own[pkg.ImportPath], f)
		}
	}
	s.srcPkgs = slices.Sorted(maps.Keys(s.src))
	reads := map[string][]cause{}
	for _, dir := range slices.Sorted(maps.Keys(s.in.maps.Reads)) {
		pkg := g.InDir(dir)
		if pkg == nil {
			continue
		}
		r := s.in.maps.Reads[dir]
		for _, f := range s.in.changed {
			switch {
			case slices.Contains(r.Files, f) || slices.ContainsFunc(r.Dirs, func(d string) bool { return under(f, d) }):
				reads[pkg.ImportPath] = append(reads[pkg.ImportPath], cause{text: "reads " + f + " (recorded)", files: []string{f}})
			case slices.Contains(r.Dirs, selection.RootListing) && slices.Contains(s.in.rootChanged, f):
				reads[pkg.ImportPath] = append(reads[pkg.ImportPath], cause{text: "lists the root, where " + f + " is added or deleted (recorded)", files: []string{f}})
			}
		}
	}
	for _, pkg := range g.Packages() {
		ip := pkg.ImportPath
		var cs []cause
		for _, f := range append(slices.Clone(s.src[ip]), s.own[ip]...) {
			cs = append(cs, cause{text: "changed " + f, files: []string{f}})
		}
		cs = append(cs, s.linked(g.Links(ip, true, nil), ip, "test binary links ")...)
		cs = append(cs, reads[ip]...)
		if len(cs) > 0 {
			s.packageEntry(pkg, cs)
		}
	}
}

// linked is a cause for each changed package other than self that links
// reaches.
func (s *selected) linked(links map[string]string, self, text string) []cause {
	var cs []cause
	for _, c := range s.srcPkgs {
		if _, ok := links[c]; ok && c != self {
			cs = append(cs, cause{text: text + c, chain: graph.Chain(links, c), files: s.src[c]})
		}
	}
	return cs
}

// selectFeatures selects each feature whose file changed, that covers a
// changed package, whose step packages link one, or whose test binary
// does outside the step packages. A feature absent from the map is
// selected, since nothing records what it covers.
func (s *selected) selectFeatures() {
	g, m := s.in.graph, s.in.maps
	steps := map[string]bool{}
	for _, f := range m.Features {
		for _, st := range f.Steps {
			steps[st] = true
		}
	}
	var runner []cause
	for _, pkg := range g.Packages() {
		if pkg.Features {
			for _, f := range s.own[pkg.ImportPath] {
				// A feature file selects itself alone.
				if under(f, path.Join(AcceptanceDir, "features")) && strings.HasSuffix(f, ".feature") {
					continue
				}
				runner = append(runner, cause{text: "changed " + f + " of the features' test binary", files: []string{f}})
			}
			runner = append(runner, s.linked(g.Links(pkg.ImportPath, true, steps), "", "the features' test binary links ")...)
		}
	}
	for _, f := range s.in.features {
		var cs []cause
		if slices.Contains(s.in.changed, f.repoPath()) {
			cs = append(cs, cause{text: "changed " + f.repoPath(), files: []string{f.repoPath()}})
		}
		mf, ok := m.Features[f.path]
		if !ok {
			cs = append(cs, cause{text: "absent from the feature map recorded at " + m.Commit})
		}
		for _, input := range mf.Inputs {
			if slices.Contains(s.in.changed, input) {
				cs = append(cs, cause{text: "confirmed selection dependency " + input, files: []string{input}})
			}
		}
		for _, c := range mf.Packages {
			if files, ok := s.src[c]; ok {
				cs = append(cs, cause{text: "covers " + c + " (recorded)", chain: []string{c}, files: files})
			}
		}
		for _, st := range mf.Steps {
			if g.Package(st) != nil {
				cs = append(cs, s.linked(g.Links(st, false, nil), st, "uses step package "+st+", which links ")...)
				if files, ok := s.src[st]; ok {
					cs = append(cs, cause{text: "uses step package " + st, chain: []string{st}, files: files})
				}
			}
		}
		cs = append(cs, runner...)
		if len(cs) > 0 {
			s.featured[f.path] = true
			s.featureEntry(f, cs)
		}
	}
}

// suites selects each runner-local suite that runs a selected feature or
// applies a changed Terraform root.
func (s *selected) suites() {
	p := s.in.catalog.Partitions()
	for _, st := range s.in.catalog.Suites() {
		if !st.Platform.RunnerLocal() {
			continue
		}
		var cs []cause
		if st.Target == suite.TargetDeployed && st.Platform == suite.PlatformDockerServices &&
			slices.ContainsFunc(s.plan.Images.Entries, func(e Entry) bool { return e.Name == ServerImage }) {
			cs = append(cs, cause{text: "runs the selected server image", via: "image:" + ServerImage})
		}
		for _, f := range s.in.features {
			if !s.featured[f.path] {
				continue
			}
			if runs, _ := f.runs(st, p); runs {
				cs = append(cs, cause{text: "runs selected feature " + f.path, via: "feature:" + f.path})
			}
		}
		if s.in.maps != nil {
			for _, input := range s.in.maps.SuiteInputs[st.Name] {
				if slices.Contains(s.in.changed, input) {
					cs = append(cs, cause{text: "confirmed selection dependency " + input, files: []string{input}})
				}
			}
		}
		for _, file := range s.in.changed {
			prefix := "internal/devtools/lab/" + string(st.Platform)
			docker := st.Platform == suite.PlatformKubeCluster && under(file, "internal/devtools/lab/dockerservices")
			if under(file, prefix) || docker {
				cs = append(cs, cause{text: "changed " + file + " in the suite's platform", files: []string{file}})
			}
		}
		for _, r := range st.Roots {
			for _, f := range s.in.changed {
				if under(f, r) {
					cs = append(cs, cause{text: "changed " + f + " in root " + r, files: []string{f}})
				}
			}
		}
		if len(cs) > 0 {
			s.entry(&s.plan.Suites, "suite:", st.Name, cs)
		}
	}
}

// images selects the runner images by their definitions, and the server
// image by its definition and build tooling or a package its binary links.
func (s *selected) images() {
	var runner, server []cause
	for _, f := range s.in.changed {
		if under(f, runnerImagesDir) && !slices.Contains(runnerImagesIgnored, f) {
			runner = append(runner, cause{text: "changed " + f, files: []string{f}})
		}
		if under(f, serverImageDir) {
			server = append(server, cause{text: "changed " + f, files: []string{f}})
		}
	}
	if bin := s.in.graph.InDir(serverBinaryDir); bin != nil {
		links := s.in.graph.Links(bin.ImportPath, false, nil)
		if files, ok := s.src[bin.ImportPath]; ok {
			server = append(server, cause{text: "the server binary " + bin.ImportPath + " changed", chain: []string{bin.ImportPath}, files: files})
		}
		server = append(server, s.linked(links, bin.ImportPath, "the server binary links ")...)
	}
	if len(runner) > 0 {
		s.entry(&s.plan.Images, "image:", RunnerImages, runner)
	}
	if len(server) > 0 {
		s.entry(&s.plan.Images, "image:", ServerImage, server)
	}
}

func (s *selected) emptyReasons() {
	if len(s.in.changed) == 0 {
		const none = "the change touches no path"
		s.plan.Unit.Reason, s.plan.Acc.Reason, s.plan.Features.Reason, s.plan.Suites.Reason, s.plan.Images.Reason = none, none, none, none, none
		return
	}
	set := func(empty bool, reason *string, text string) {
		if empty {
			*reason = text
		}
	}
	set(len(s.plan.Unit.Entries) == 0, &s.plan.Unit.Reason,
		"no changed path is in, linked by or read by the tests of a package with TestUnit tests")
	set(len(s.plan.Acc.Entries) == 0, &s.plan.Acc.Reason,
		"no changed path is in, linked by or read by the tests of a package with TestAcc tests")
	set(len(s.plan.Features.Partitions) == 0, &s.plan.Features.Reason,
		"no changed path is a feature or is covered or linked by one in a pull request partition")
	set(len(s.plan.Suites.Entries) == 0, &s.plan.Suites.Reason,
		"no runner-local suite runs a selected feature or applies a changed root")
	set(len(s.plan.Images.Entries) == 0, &s.plan.Images.Reason,
		fmt.Sprintf("no changed path is under %s or %s, or linked by the server binary", runnerImagesDir, serverImageDir))
}
