package plan

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/graph"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// everythingFiles and everythingDirs are the closed run-everything list:
// the build, the workflows, the lint and coverage gates, the suite files
// and the selector itself. Every other path selects only what reads,
// links, covers or applies it.
var (
	everythingFiles = []string{"go.mod", "go.sum", "Makefile", ".golangci.yml", ".testcoverage.yml"}
	everythingDirs  = []string{".github/workflows", "test/lab/hosting-environments", "internal/devtools/lab/plan", "tools/infraweave-lab"}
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
	// bakeFile declares every image; imageToolDirs hold the tool that builds
	// and checks them.
	bakeFile = "deploy/docker-bake.hcl"
	// serverBinaryDir is the package the server image ships.
	serverBinaryDir = "cmd/infraweave"
	// platformsDir holds each platform's package, named for the platform,
	// which infraweave-lab runs a suite through.
	platformsDir = "internal/devtools/lab"
	// deployedPackage is the package below platformsDir that deploys the
	// server a suite of target deployed runs against.
	deployedPackage = "deployedserver"
)

var imageToolDirs = []string{"tools/infraweave-image", "internal/devtools/image"}

var runnerImagesIgnored = []string{
	"deploy/images/images.lock.json", "deploy/images/upstream.json", "deploy/images/README.md", "deploy/images/IMPLEMENTATION.md",
}

// What the Go jobs read beyond the main module's packages.
var (
	// lintDirs are the lint job's other inputs: the depguard fixtures, a
	// module of their own that make lint-fixtures lints, and the lab roots
	// make terraform-validate-cloud-roots and terraform-validate-hosted-vcs-providers validate.
	lintDirs = []string{"test/depguard", "test/terraform"}
	// lintFiles pins the golangci-lint the lint job installs.
	lintFiles = []string{".github/golangci-lint-version"}
	// workerDirs hold the worker image's build tooling and Dockerfile, the
	// server image's beside them, and the chart it packages.
	workerDirs = []string{serverImageDir, "deploy/helm"}
	// workerFiles are the runner image files the worker build reads: the
	// lock of the base images and the tool that reads it.
	workerFiles = []string{"deploy/images/images.lock.json", "deploy/images/imagectl.py"}
)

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
	maps        *selection.Maps
	mapsErr     *Everything
	catalog     *capabilityprofile.Catalog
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
	// labPackages caches labPackageCauses by package.
	labPackages map[string][]cause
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

// ErrUnknownInfrastructure is returned for a capability profile whose
// provisioned test infrastructure no package of platformsDir provisions.
var ErrUnknownInfrastructure = errors.New("no package provisions the infrastructure")

// infrastructurePackages names the package under platformsDir that
// provisions each infrastructure: a change to it reruns what runs on it.
// The managed cloud platform has none, since a pull request never runs it.
var infrastructurePackages = map[capabilityprofile.Infrastructure]string{
	capabilityprofile.InfrastructureLocalTestcontainers: "localtestcontainers",
	capabilityprofile.InfrastructureLocalDockerServices: "localdockerservices",
	capabilityprofile.InfrastructureLocalK3sCluster:     "localk3scluster",
	capabilityprofile.InfrastructureHostedVCSProviders:  "hostedvcsproviders",
}

// choose builds the plan of in.
func choose(in input) (*Plan, error) {
	p := &Plan{
		Schema: Schema, Base: in.base, Head: in.head,
		Features: FeaturesSection{ParallelJobPartitions: []ParallelJobPartition{}}, CapabilityProfiles: Section{Entries: []Entry{}},
		Images: Section{Entries: []Entry{}}, FIPS: Verdict{Reasons: []string{}},
		Go: Go{
			Tests: Verdict{Reasons: []string{}}, Build: Verdict{Reasons: []string{}},
			Lint: Verdict{Reasons: []string{}}, Workers: Verdict{Reasons: []string{}},
		},
		causes: map[string][]cause{},
	}
	if in.maps != nil {
		p.Maps = &in.maps.Commit
	}
	s := &selected{
		in: in, plan: p, src: map[string][]string{}, own: map[string][]string{},
		featured: map[string]bool{}, labPackages: map[string][]cause{},
	}
	for _, rule := range []*Everything{in.revision, pathRule(in.changed), in.goList, in.featErr, in.mapsErr} {
		if rule != nil {
			p.Everything = rule
			s.everything()
			return p, nil
		}
	}
	s.changes()
	if err := s.selectFeatures(); err != nil {
		return nil, err
	}
	s.images()
	if err := s.suites(); err != nil {
		return nil, err
	}
	s.fips()
	s.goJobs()
	s.emptyReasons()
	return p, nil
}

// everything fills every section with all its entries and selects FIPS.
func (s *selected) everything() {
	c := cause{text: "everything: " + s.plan.Everything.Rule}
	for _, f := range s.in.features {
		s.featured[f.path] = true
		s.featureEntry(f, []cause{c})
	}
	if s.in.features == nil {
		s.plan.Features.Reason = "the features could not be read; everything runs"
	}
	for _, st := range s.in.catalog.Definitions() {
		if st.ProvisionedTestInfrastructure.RunnerLocal() {
			s.entry(&s.plan.CapabilityProfiles, "capability-profile:", st.ID(), []cause{c})
		}
	}
	s.entry(&s.plan.Images, "image:", RunnerImages, []cause{c})
	s.entry(&s.plan.Images, "image:", ServerImage, []cause{c})
	s.selectFIPS([]cause{c})
	for _, name := range GoJobs {
		s.selectGo(name, []cause{c})
	}
}

func (s *selected) entry(sec *Section, kind, name string, cs []cause) {
	s.add(kind+name, cs...)
	sec.Entries = append(sec.Entries, Entry{Name: name, Reasons: reasons(cs)})
}

// selectFIPS selects the FIPS shards for cs.
func (s *selected) selectFIPS(cs []cause) {
	s.add(fipsKey, cs...)
	s.plan.FIPS.Selected = true
	s.plan.FIPS.Reasons = append(s.plan.FIPS.Reasons, reasons(cs)...)
}

func (s *selected) featureEntry(f feature, cs []cause) {
	s.add("feature:"+f.path, cs...)
	for _, name := range f.pullRequestPartitions(s.in.catalog.Placement()) {
		i := slices.IndexFunc(s.plan.Features.ParallelJobPartitions, func(q ParallelJobPartition) bool { return q.Name == name })
		if i < 0 {
			s.plan.Features.ParallelJobPartitions = append(s.plan.Features.ParallelJobPartitions, ParallelJobPartition{Name: name})
			i = len(s.plan.Features.ParallelJobPartitions) - 1
		}
		s.plan.Features.ParallelJobPartitions[i].Entries = append(s.plan.Features.ParallelJobPartitions[i].Entries, Entry{Name: f.path, Reasons: reasons(cs)})
	}
	order := s.in.catalog.Placement().Names()
	slices.SortStableFunc(s.plan.Features.ParallelJobPartitions, func(a, b ParallelJobPartition) int {
		return slices.Index(order, a.Name) - slices.Index(order, b.Name)
	})
}

// changes sorts the changed paths by the package that owns them: a source
// of the package, which changes what it compiles to, or any other file
// under its directory, such as a test or testdata.
func (s *selected) changes() {
	for _, f := range s.in.changed {
		pkg, source := s.in.graph.Owner(f)
		switch {
		case pkg == nil:
		case source:
			s.src[pkg.ImportPath] = append(s.src[pkg.ImportPath], f)
		default:
			s.own[pkg.ImportPath] = append(s.own[pkg.ImportPath], f)
		}
	}
	s.srcPkgs = slices.Sorted(maps.Keys(s.src))
}

// read is a cause for each changed path that dir's recorded reads match:
// a file it read, a path below a directory it walked, or, when it listed
// the root, a path the change adds or deletes there.
func (s *selected) read(dir, text string) []cause {
	r, ok := s.in.maps.Reads[dir]
	if !ok {
		return nil
	}
	var cs []cause
	for _, f := range s.in.changed {
		switch {
		case slices.Contains(r.Files, f) || slices.ContainsFunc(r.Dirs, func(d string) bool { return under(f, d) }):
			cs = append(cs, cause{text: text + "reads " + f + " (recorded)", files: []string{f}})
		case slices.Contains(r.Dirs, selection.RootListing) && slices.Contains(s.in.rootChanged, f):
			cs = append(cs, cause{text: text + "lists the root, where " + f + " is added or deleted (recorded)", files: []string{f}})
		}
	}
	return cs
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
// does outside the step packages or reads a changed path. A feature absent
// from the map is selected, since nothing records what it covers. The
// features' test binary is the one package whose recorded reads the plan
// consults: Go's test cache reruns any other package whose tests read a
// changed file.
func (s *selected) selectFeatures() error {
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
			runner = append(runner, s.read(pkg.Dir, "the features' test binary ")...)
		}
	}
	for _, f := range s.in.features {
		var cs []cause
		if slices.Contains(s.in.changed, f.repoPath()) {
			cs = append(cs, cause{text: "changed " + f.repoPath(), files: []string{f.repoPath()}})
		}
		// A feature whose scenarios all run in labs has no entry: only a
		// pull request partition's run records features, and the suite
		// that runs it in the gate records its own entry.
		mf, ok := m.Features[f.path]
		if !ok && len(f.pullRequestPartitions(s.in.catalog.Placement())) > 0 {
			cs = append(cs, cause{text: "absent from the feature map recorded at " + m.Commit})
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
		for _, p := range mf.Paths {
			for _, c := range s.in.changed {
				if under(c, p) {
					cs = append(cs, cause{text: "changed " + c + ", which a confirmed selection miss joined to its entry (recorded)", files: []string{c}})
				}
			}
		}
		cs = append(cs, runner...)
		local, err := s.onLocalTestcontainers(f)
		if err != nil {
			return err
		}
		cs = append(cs, local...)
		if len(cs) > 0 {
			s.featured[f.path] = true
			s.featureEntry(f, cs)
		}
	}
	return nil
}

// onLocalTestcontainers is a cause for each changed package the local
// testcontainers infrastructure's package is or links, through each
// capability profile on that infrastructure that runs f: the partitions'
// jobs, which run f's profile, are what select a local testcontainers
// profile.
func (s *selected) onLocalTestcontainers(f feature) ([]cause, error) {
	var cs []cause
	for _, st := range s.in.catalog.Definitions() {
		if st.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureLocalTestcontainers || st.Runs == capabilityprofile.RunsGoPackages {
			continue
		}
		if runs, _ := f.runs(st, s.in.catalog.Placement()); !runs {
			continue
		}
		causes, err := s.infrastructureCauses(st.ProvisionedTestInfrastructure)
		if err != nil {
			return nil, err
		}
		for _, c := range causes {
			c.text = "suite " + st.ID() + " runs it, and " + c.text
			cs = append(cs, c)
		}
	}
	return cs, nil
}

// infrastructureCauses is a cause for each changed package that the
// package provisioning infrastructure i is or links. An infrastructure
// without a package fails the plan: an empty list would claim that nothing
// it runs on changed.
func (s *selected) infrastructureCauses(i capabilityprofile.Infrastructure) ([]cause, error) {
	name, ok := infrastructurePackages[i]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownInfrastructure, i)
	}
	return s.labPackageCauses(name, "the platform package "), nil
}

// labPackageCauses is a cause for each changed package that the package
// name below platformsDir is or links, which role names.
func (s *selected) labPackageCauses(name, role string) []cause {
	if cs, ok := s.labPackages[name]; ok {
		return cs
	}
	var cs []cause
	if pkg := s.in.graph.InDir(path.Join(platformsDir, name)); pkg != nil {
		if files, ok := s.src[pkg.ImportPath]; ok {
			cs = append(cs, cause{text: role + pkg.ImportPath + " changed", chain: []string{pkg.ImportPath}, files: files})
		}
		cs = append(cs, s.linked(s.in.graph.Links(pkg.ImportPath, false, nil), pkg.ImportPath, role+pkg.ImportPath+" links ")...)
	}
	s.labPackages[name] = cs
	return cs
}

// deployedCauses select a suite of target deployed, which runs the server
// image the pull request builds and the package that deploys it: the
// server image's selection, and a change to that package or one it links.
// Its own coverage, which the suite's map entry records, holds neither the
// image's definition nor the lab's code.
func (s *selected) deployedCauses() []cause {
	var cs []cause
	if slices.ContainsFunc(s.plan.Images.Entries, func(e Entry) bool { return e.Name == ServerImage }) {
		cs = append(cs, cause{text: "runs the selected server image", via: "image:" + ServerImage})
	}
	return append(cs, s.labPackageCauses(deployedPackage, "the deployed server's package ")...)
}

// RecordsCapabilityProfile reports whether st records its own entry in the feature
// map: a features suite that runs on the runner against a deployment,
// whose servers are not the harness's subprocesses, so its run's coverage
// has no feature. Every other features suite's features are recorded.
func RecordsCapabilityProfile(st capabilityprofile.Definition) bool {
	return st.Runs != capabilityprofile.RunsGoPackages && st.ProvisionedTestInfrastructure.RunnerLocal() &&
		st.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureLocalTestcontainers
}

// suites selects each runner-local suite that runs a selected feature,
// applies a changed Terraform root or runs on a platform whose package is
// or links a changed package, and each that records its own entry when
// the entry covers a changed package or the map has none.
func (s *selected) suites() error {
	p := s.in.catalog.Placement()
	for _, st := range s.in.catalog.Definitions() {
		if !st.ProvisionedTestInfrastructure.RunnerLocal() {
			continue
		}
		var cs []cause
		if RecordsCapabilityProfile(st) {
			e, ok := s.in.maps.CapabilityProfiles[st.ID()]
			if !ok {
				cs = append(cs, cause{text: "absent from the suite map recorded at " + s.in.maps.Commit})
			}
			for _, c := range e.Packages {
				if files, ok := s.src[c]; ok {
					cs = append(cs, cause{text: "covers " + c + " (recorded)", chain: []string{c}, files: files})
				}
			}
		}
		for _, f := range s.in.features {
			if !s.featured[f.path] {
				continue
			}
			if runs, _ := f.runs(st, p); runs {
				cs = append(cs, cause{text: "runs selected feature " + f.path, via: "feature:" + f.path})
			}
		}
		for _, r := range st.TerraformRoots {
			for _, f := range s.in.changed {
				if under(f, r) {
					cs = append(cs, cause{text: "changed " + f + " in root " + r, files: []string{f}})
				}
			}
		}
		if st.Runs != capabilityprofile.RunsGoPackages && st.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureLocalTestcontainers {
			causes, err := s.infrastructureCauses(st.ProvisionedTestInfrastructure)
			if err != nil {
				return err
			}
			cs = append(cs, causes...)
		}
		if st.Target == capabilityprofile.TargetDeployed {
			cs = append(cs, s.deployedCauses()...)
		}
		if len(cs) > 0 {
			s.entry(&s.plan.CapabilityProfiles, "capability-profile:", st.ID(), cs)
		}
	}
	return nil
}

// images selects the runner images by their definitions, and the server
// image by its definition and build tooling or a package its binary links.
func (s *selected) images() {
	var runner, server []cause
	for _, f := range s.in.changed {
		if under(f, runnerImagesDir) && !slices.Contains(runnerImagesIgnored, f) {
			runner = append(runner, cause{text: "changed " + f, files: []string{f}})
		}
		if under(f, serverImageDir) || imageBuild(f) {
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

// imageBuild reports whether f is the bake file or in the image tool,
// which build both the server and the worker image.
func imageBuild(f string) bool {
	return f == bakeFile || slices.ContainsFunc(imageToolDirs, func(d string) bool { return under(f, d) })
}

// fips selects the FIPS shards when a changed path belongs to a package
// whose own code or tests import a cryptographic package directly: the
// certified module's refusals surface where crypto is called, and a
// change elsewhere leaves FIPS behaviour as main tested it. go.mod,
// go.sum and the build flags select everything, FIPS included.
func (s *selected) fips() {
	var cs []cause
	for _, f := range s.in.changed {
		if pkg, _ := s.in.graph.Owner(f); pkg != nil && len(pkg.Crypto) > 0 {
			cs = append(cs, cause{text: "changed " + f + ", whose package imports " + strings.Join(pkg.Crypto, ", "), files: []string{f}})
		}
	}
	if len(cs) > 0 {
		s.selectFIPS(cs)
	}
}

// selectGo selects the Go job named name for cs.
func (s *selected) selectGo(name string, cs []cause) {
	s.add(goPrefix+name, cs...)
	v := s.plan.Go.Job(name)
	v.Selected = true
	v.Reasons = append(v.Reasons, reasons(cs)...)
}

// goJobs selects each Go job an input of which changed. The test jobs run
// for a path in a package's directory, which its code, tests or testdata
// hold, and for a path a package's recorded reads match; a package the
// tree no longer has reads nothing. The build reads the packages' sources,
// the lint every Go file, in the main module or not, and the worker build
// the server binary's packages and its own tooling.
func (s *selected) goJobs() {
	var tests, build, lint, workers []cause
	for _, f := range s.in.changed {
		changed := cause{text: "changed " + f, files: []string{f}}
		if pkg, source := s.in.graph.Owner(f); pkg != nil {
			tests = append(tests, cause{text: "changed " + f + " in package " + pkg.ImportPath, files: []string{f}})
			if source {
				build = append(build, cause{text: "changed " + f + ", a source of package " + pkg.ImportPath, files: []string{f}})
			}
		}
		if strings.HasSuffix(f, ".go") || slices.Contains(lintFiles, f) || slices.ContainsFunc(lintDirs, func(d string) bool { return under(f, d) }) {
			lint = append(lint, changed)
		}
		if slices.Contains(workerFiles, f) || slices.ContainsFunc(workerDirs, func(d string) bool { return under(f, d) }) || imageBuild(f) {
			workers = append(workers, changed)
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(s.in.maps.Reads)) {
		if pkg := s.in.graph.InDir(dir); pkg != nil {
			tests = append(tests, s.read(dir, "package "+pkg.ImportPath+" ")...)
		}
	}
	if bin := s.in.graph.InDir(serverBinaryDir); bin != nil {
		if files, ok := s.src[bin.ImportPath]; ok {
			workers = append(workers, cause{text: "the server binary " + bin.ImportPath + " changed", chain: []string{bin.ImportPath}, files: files})
		}
		workers = append(workers, s.linked(s.in.graph.Links(bin.ImportPath, false, nil), bin.ImportPath, "the server binary links ")...)
	}
	for name, cs := range map[string][]cause{GoTests: tests, GoBuild: build, GoLint: lint, GoWorkers: workers} {
		if len(cs) > 0 {
			s.selectGo(name, cs)
		}
	}
}

// emptyReasons explains each section that selected nothing. A change that
// touches no path can still select a suite whose entry the map lacks.
func (s *selected) emptyReasons() {
	none := len(s.in.changed) == 0
	set := func(empty bool, reason *string, text string) {
		switch {
		case !empty:
		case none:
			*reason = "the change touches no path"
		default:
			*reason = text
		}
	}
	set(!s.plan.FIPS.Selected, &s.plan.FIPS.Reason,
		"no changed path is in a package that imports a crypto/... or golang.org/x/crypto/... package")
	set(len(s.plan.Features.ParallelJobPartitions) == 0, &s.plan.Features.Reason,
		"no changed path is a feature or is covered or linked by one in a pull request partition")
	set(len(s.plan.CapabilityProfiles.Entries) == 0, &s.plan.CapabilityProfiles.Reason,
		"no runner-local suite runs a selected feature, covers a changed package, or applies a changed root or platform")
	set(len(s.plan.Images.Entries) == 0, &s.plan.Images.Reason,
		fmt.Sprintf("no changed path is under %s, %s or %s, is %s, or is linked by the server binary",
			runnerImagesDir, serverImageDir, strings.Join(imageToolDirs, " or "), bakeFile))
	set(!s.plan.Go.Tests.Selected, &s.plan.Go.Tests.Reason,
		"no changed path is in a package's directory or read by a package's tests")
	set(!s.plan.Go.Build.Selected, &s.plan.Go.Build.Reason,
		"no changed path is a source of a package")
	set(!s.plan.Go.Lint.Selected, &s.plan.Go.Lint.Reason,
		fmt.Sprintf("no changed path is a Go file, under %s, or %s", strings.Join(lintDirs, " or "), strings.Join(lintFiles, ", ")))
	set(!s.plan.Go.Workers.Selected, &s.plan.Go.Workers.Reason,
		fmt.Sprintf("no changed path is under %s or %s, is %s or %s, or is linked by the server binary",
			strings.Join(workerDirs, " or "), strings.Join(imageToolDirs, " or "), bakeFile, strings.Join(workerFiles, " or ")))
}
