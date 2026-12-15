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

// everythingFiles and everythingDirs are the closed run-everything list,
// with the gate workflow and what it uses, which gateFiles finds: the
// module's dependencies, the Makefile, which holds every job's flags, the
// coverage configuration, which decides the verdict of a job that reads
// every package, and the selector itself, whose defect would under-select
// without a sign. Every other path selects only what reads, links, places
// or applies it.
var (
	everythingFiles = []string{"go.mod", "go.sum", "Makefile", ".testcoverage.yml"}
	everythingDirs  = []string{"internal/devtools/lab/plan"}
)

// profileDir holds the capability profile files, the placement file and
// each hosting environment's settings file. Its package embeds them, so a
// change to one would count as a source of every package that loads the
// catalogue; the plan selects by what the file defines instead.
const profileDir = "test/lab/hosting-environments"

// placementFile places every gherkin feature scenario in a capability
// profile tag group or a parallel job partition.
var placementFile = path.Join(profileDir, capabilityprofile.PlacementFile)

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
	// shippedBinariesDir holds the main packages infraweave ships, which the
	// features' harness builds and runs as subprocesses.
	shippedBinariesDir = "cmd"
	// platformsDir holds the package of each provisioned test infrastructure,
	// named for it, which infraweave-lab runs a capability profile through.
	platformsDir = "internal/devtools/lab"
	// deployedPackage is the package below platformsDir that deploys the
	// server a capability profile of target deployed runs against.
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
	// lintFiles are the version of the golangci-lint the lint job
	// installs and its configuration.
	lintFiles = []string{".github/golangci-lint-version", ".golangci.yml"}
	// workerDirs hold the worker image's build tooling and Dockerfile, the
	// server image's beside them, and the chart it packages.
	workerDirs = []string{serverImageDir, "deploy/helm"}
	// workerFiles are the runner image files the worker build reads: the
	// lock of the published runner images.
	workerFiles = []string{"deploy/images/images.lock.json"}
)

// What the reference and generated checks read and write beyond the Go
// packages their tools link. A directory selects for any path below it, so
// a file added there selects without a change here.
var (
	// generatedDirs: make generate bundles api/src into api/*.openapi.yaml,
	// runs oapi-codegen from api/oapi-*.yaml and stubgen into
	// internal/platform/gen, internal/agent/wire and pkg/client, renders
	// docs/data through dataview, and writes internal/platform/runnerimages;
	// make verify-generate diffs each output directory.
	generatedDirs = []string{"api", "docs/data", "internal/platform/gen", "internal/agent/wire", "pkg/client", "internal/platform/runnerimages"}
	// generatedFiles: the single files make generate reads or writes: the
	// dataview outputs, specref actions' catalogue and output, the worker
	// chart's CRD that workerchart reads, its values and the schema it
	// writes, and what infraweave-image runner generate reads (versions.json,
	// the image lock, the Ansible dependency lock) and renders (each runner
	// Dockerfile).
	generatedFiles = []string{
		"docs/implementation/tiers.md", "internal/features/catalogue.gen.go",
		"internal/access/api/actions.yaml", "internal/access/api/actions.gen.go",
		"deploy/helm/infraweave-workers/crds/workerpools.yaml", "deploy/helm/infraweave-workers/values.yaml",
		"deploy/helm/infraweave-workers/values.schema.json",
		"deploy/images/versions.json", "deploy/images/images.lock.json", "deploy/images/runner-ansible/requirements.lock",
		"deploy/images/runner-terraform/Dockerfile", "deploy/images/runner-opentofu/Dockerfile",
		"deploy/images/runner-pulumi/Dockerfile", "deploy/images/runner-ansible/Dockerfile",
		"deploy/images/runner-test-support/Dockerfile",
	}
	// generatorTools are the main packages make generate and make bundle
	// run with go run.
	generatorTools = []string{
		"tools/openapi-bundle", "tools/stubgen", "tools/specref", "tools/dataview", "tools/workerchart", "tools/infraweave-image",
	}
	// referenceDirs: make verify-reference reads each product's reference
	// directory and parity baseline and the bundled specs under api, its
	// inventory registers under docs/data and its report under
	// docs/research/reference, and the action catalogue and its generated
	// Go under internal/access/api.
	referenceDirs = []string{"api", "docs/data", "docs/research/reference", "internal/access/api"}
	// referenceTools are the main packages make verify-reference runs with
	// go run.
	referenceTools = []string{"tools/specref"}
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
	// via names the entry whose causes continue this one: a capability
	// profile's selected parallel job partition or image.
	via string
}

// input is everything selection reads. A nil graph, read map or features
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
	// gate are the changed paths that are the gate workflow or that it
	// uses; gateErr is set when the workflows could not be read.
	gate    []string
	gateErr *Everything

	// unrecorded is the base no run recorded, when the diff starts at the
	// older maps instead.
	unrecorded string

	// class is the class of the diff, and releasePullRequest whether the
	// head branch is release-please's.
	class              string
	releasePullRequest bool
}

func under(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// pathRule returns the run-everything rule a changed path triggers: one
// on the closed list, or among gate, the changed paths that are the gate
// workflow or that it uses.
func pathRule(changed, gate []string) *Everything {
	for _, p := range changed {
		if slices.Contains(everythingFiles, p) || slices.ContainsFunc(everythingDirs, func(d string) bool { return under(p, d) }) ||
			slices.Contains(gate, p) {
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
	// featureRunCauses caches featureRun once computed.
	featureRunCauses *[]cause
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

// managedCloudPlatformPackage provisions the managed cloud platform, which
// a pull request never runs, so the plan's infrastructure causes leave it
// out; a scheduled run's derived inputs read it.
const managedCloudPlatformPackage = "managedcloudplatform"

// ImageBinaryDir is the main package the server and worker images both
// copy as /usr/local/bin/infraweave.
const ImageBinaryDir = serverBinaryDir

// InfrastructurePackageDir returns the directory, relative to the
// repository, of the package that provisions infrastructure i.
func InfrastructurePackageDir(i capabilityprofile.Infrastructure) (string, error) {
	name, ok := infrastructurePackages[i]
	if i == capabilityprofile.InfrastructureManagedCloudPlatform {
		name, ok = managedCloudPlatformPackage, true
	}
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownInfrastructure, i)
	}
	return path.Join(platformsDir, name), nil
}

// choose builds the plan of in.
func choose(in input) (*Plan, error) {
	p := &Plan{
		Schema: Schema, Base: in.base, Head: in.head,
		Class: in.class, ReleasePullRequest: in.releasePullRequest,
		Features: FeaturesSection{ParallelJobPartitions: []Entry{}}, CapabilityProfiles: Section{Entries: []Entry{}},
		Images: Section{Entries: []Entry{}}, FIPS: Verdict{Reasons: []string{}},
		Checks: Checks{Workflows: Verdict{Reasons: []string{}}, Reference: Verdict{Reasons: []string{}}, Generated: Verdict{Reasons: []string{}}},
		Go: Go{
			Tests: Tests{Mode: TestsNone, Packages: []string{}, Systems: []string{}, Reasons: []string{}},
			Build: Verdict{Reasons: []string{}}, Lint: Verdict{Reasons: []string{}}, Workers: Verdict{Reasons: []string{}},
		},
		causes: map[string][]cause{},
	}
	if in.maps != nil {
		p.Maps = &in.maps.Commit
	}
	if in.unrecorded != "" {
		p.Unrecorded = &in.unrecorded
	}
	s := &selected{
		in: in, plan: p, src: map[string][]string{}, own: map[string][]string{}, labPackages: map[string][]cause{},
	}
	for _, rule := range []*Everything{in.revision, pathRule(in.changed, in.gate), in.gateErr, in.goList, in.featErr, in.mapsErr} {
		if rule != nil {
			p.Everything = rule
			s.everything()
			s.records()
			return p, nil
		}
	}
	s.changes()
	if err := s.selectParallelJobPartitions(); err != nil {
		return nil, err
	}
	s.images()
	if err := s.suites(); err != nil {
		return nil, err
	}
	s.fips()
	s.goJobs()
	s.checks()
	s.emptyReasons()
	s.records()
	return p, nil
}

// records sets what the run records: coverage when every package's unit
// tests run, which replaces the unit entries of main's baseline, or when
// an acceptance job runs, and reads when any recording job runs. Mode
// packages records reads alone: its unit profile would hold only the
// packages it lists.
func (s *selected) records() {
	p := s.plan
	acceptance := len(p.Features.ParallelJobPartitions) > 0 || slices.ContainsFunc(p.CapabilityProfiles.Entries, func(e Entry) bool {
		if e.Name == deployedServerJourneysProfileKey {
			return true
		}
		return slices.ContainsFunc(s.in.catalog.Definitions(), func(d capabilityprofile.Definition) bool { return d.ID() == e.Name && InGateMatrix(d) })
	})
	p.Records = Records{
		Coverage: p.Go.Tests.Mode == TestsAll || acceptance,
		Reads:    p.Go.Tests.Mode != TestsNone || acceptance,
	}
}

// everything fills every section with all its entries and selects FIPS.
func (s *selected) everything() {
	c := cause{text: "everything: " + s.plan.Everything.Rule}
	for _, q := range s.in.catalog.Placement().ParallelJobPartitions {
		s.add(partitionPrefix+q.Name, c)
		s.plan.Features.ParallelJobPartitions = append(s.plan.Features.ParallelJobPartitions, Entry{Name: q.Name, Reasons: []string{c.text}})
	}
	for _, st := range s.in.catalog.Definitions() {
		if st.ProvisionedTestInfrastructure.RunnerLocal() {
			s.entry(&s.plan.CapabilityProfiles, "capability-profile:", st.ID(), []cause{c})
		}
	}
	s.entry(&s.plan.Images, "image:", RunnerImages, []cause{c})
	s.entry(&s.plan.Images, "image:", ServerImage, []cause{c})
	s.selectFIPS([]cause{c})
	s.selectTests(TestsAll, nil, []cause{c})
	for _, name := range []string{GoBuild, GoLint, GoWorkers} {
		s.selectGo(name, []cause{c})
	}
	for _, name := range CheckNames {
		s.selectCheck(name, []cause{c})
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

// changes sorts the changed paths by the package that owns them: a source
// of the package, which changes what it compiles to, or any other file
// under its directory, such as a test or testdata. A YAML file of
// profileDir, which its package embeds, counts as the package's own file:
// the catalogue's own tests read it, and for a run it changes only what it
// defines, which profileFileCauses selects.
func (s *selected) changes() {
	for _, f := range s.in.changed {
		pkg, source := s.in.graph.Owner(f)
		switch {
		case pkg == nil:
		case source && !isProfileFile(f):
			s.src[pkg.ImportPath] = append(s.src[pkg.ImportPath], f)
		default:
			s.own[pkg.ImportPath] = append(s.own[pkg.ImportPath], f)
		}
	}
	s.srcPkgs = slices.Sorted(maps.Keys(s.src))
}

// isProfileFile reports whether p is a YAML file of profileDir.
func isProfileFile(p string) bool { return under(p, profileDir) && strings.HasSuffix(p, ".yaml") }

// profileFileCauses is a cause for each changed file of profileDir that
// defines how st runs: its own capability profile file, the settings file
// of its hosting environment, and, with placement, when st runs gherkin
// feature scenarios, the placement file, which decides the gherkin feature
// scenarios each tag group and parallel job partition holds.
func (s *selected) profileFileCauses(st capabilityprofile.Definition, placement bool) []cause {
	own := path.Join(profileDir, st.HostingEnvironment, st.Name+".yaml")
	environment := path.Join(profileDir, st.HostingEnvironment, capabilityprofile.EnvironmentFile)
	var cs []cause
	for _, f := range s.in.changed {
		switch {
		case f == own:
			cs = append(cs, cause{text: "changed " + f, files: []string{f}})
		case f == environment:
			cs = append(cs, cause{text: "changed " + f + ", the settings of its hosting environment", files: []string{f}})
		case f == placementFile && placement && st.Runs != capabilityprofile.RunsGoPackages:
			cs = append(cs, cause{text: "changed " + f + ", which places the gherkin feature scenarios it runs", files: []string{f}})
		}
	}
	return cs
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

// selectParallelJobPartitions selects each pull-request parallel job
// partition that places a gherkin feature scenario of a changed feature
// file, and every one for a change that reaches whatever the features run
// (featureRun) or the local testcontainers infrastructure that a
// capability profile placed in them runs on. The placement file, which
// decides which job runs each gherkin feature scenario, selects every one,
// and so do the capability profile file and the hosting environment's
// settings file of a capability profile placed in them, whose run they
// are. A selected parallel job partition runs whole.
func (s *selected) selectParallelJobPartitions() error {
	placement := s.in.catalog.Placement()
	run := s.featureRun()
	local, err := s.onLocalTestcontainers()
	if err != nil {
		return err
	}
	var defined []cause
	if slices.Contains(s.in.changed, placementFile) {
		defined = append(defined, cause{text: "changed " + placementFile + ", which places gherkin feature scenarios in jobs", files: []string{placementFile}})
	}
	for _, st := range s.in.catalog.Definitions() {
		if !st.ProvisionedTestInfrastructure.RunnerLocal() || !PlacedInParallelJobPartitions(st) {
			continue
		}
		for _, c := range s.profileFileCauses(st, false) {
			c.text = "capability profile " + st.ID() + " runs it, and " + c.text
			defined = append(defined, c)
		}
	}
	for _, q := range placement.ParallelJobPartitions {
		var cs []cause
		for _, f := range s.in.features {
			if s.changedFeature(f) && slices.Contains(f.pullRequestPartitions(placement), q.Name) {
				cs = append(cs, cause{text: "changed " + f.repoPath() + ", which places a gherkin feature scenario here", files: []string{f.repoPath()}})
			}
		}
		cs = append(cs, defined...)
		cs = append(cs, run...)
		cs = append(cs, local...)
		if len(cs) > 0 {
			s.add(partitionPrefix+q.Name, cs...)
			s.plan.Features.ParallelJobPartitions = append(s.plan.Features.ParallelJobPartitions, Entry{Name: q.Name, Reasons: reasons(cs)})
		}
	}
	return nil
}

// changedFeature reports whether f's file is among the changed paths.
func (s *selected) changedFeature(f feature) bool { return slices.Contains(s.in.changed, f.repoPath()) }

// isFeatureFile reports whether p is a feature file of the features' test
// binary, which selects only the parallel job partitions that place it.
func isFeatureFile(p string) bool {
	return under(p, path.Join(AcceptanceDir, "features")) && strings.HasSuffix(p, ".feature")
}

// featureRun is a cause for each change that reaches what every gherkin
// feature scenario runs, so it selects every parallel job partition and
// every capability profile that runs gherkin feature scenarios: a file of
// the features' test binary's directory other than a feature file, a
// package that binary links with its tests, step packages included, a path
// it read, and a package that a binary under cmd links. The features run
// those binaries as subprocesses, and in run containers, without linking
// them, so the import graph of cmd is the only record of what they run.
// It is computed once.
func (s *selected) featureRun() []cause {
	if s.featureRunCauses != nil {
		return *s.featureRunCauses
	}
	g := s.in.graph
	var cs []cause
	for _, pkg := range g.Packages() {
		if !pkg.Features {
			continue
		}
		for _, f := range s.own[pkg.ImportPath] {
			if !isFeatureFile(f) {
				cs = append(cs, cause{text: "changed " + f + " of the features' test binary", files: []string{f}})
			}
		}
		cs = append(cs, s.linked(g.Links(pkg.ImportPath, true, nil), "", "the features' test binary links ")...)
		cs = append(cs, s.read(pkg.Dir, "the features' test binary ")...)
	}
	for _, bin := range s.shippedBinaries() {
		if files, ok := s.src[bin.ImportPath]; ok {
			cs = append(cs, cause{text: "the shipped binary " + bin.ImportPath + " changed", chain: []string{bin.ImportPath}, files: files})
		}
		cs = append(cs, s.linked(g.Links(bin.ImportPath, false, nil), bin.ImportPath, "the shipped binary "+bin.ImportPath+" links ")...)
	}
	s.featureRunCauses = &cs
	return cs
}

func (s *selected) shippedBinaries() []*graph.Package { return ShippedBinaries(s.in.graph) }

// ShippedBinaries are the packages of g under shippedBinariesDir, cmd:
// every main package infraweave ships, which the features' harness builds
// and runs as subprocesses, so a binary added later is covered without a
// list to keep. A package there that is not a main package only widens the
// selection.
func ShippedBinaries(g *graph.Graph) []*graph.Package {
	var out []*graph.Package
	for _, pkg := range g.Packages() {
		if under(pkg.Dir, shippedBinariesDir) {
			out = append(out, pkg)
		}
	}
	return out
}

// onLocalTestcontainers is a cause for each changed package the local
// testcontainers infrastructure's package is or links, through each
// capability profile on that infrastructure placed in the parallel job
// partitions: their jobs run its gherkin feature scenarios on it, so they
// are what select it.
func (s *selected) onLocalTestcontainers() ([]cause, error) {
	var cs []cause
	for _, st := range s.in.catalog.Definitions() {
		if st.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureLocalTestcontainers || !inParallelJobPartitions(st) {
			continue
		}
		causes, err := s.infrastructureCauses(st.ProvisionedTestInfrastructure)
		if err != nil {
			return nil, err
		}
		for _, c := range causes {
			c.text = "capability profile " + st.ID() + " runs it, and " + c.text
			cs = append(cs, c)
		}
	}
	return cs, nil
}

// PlacedInParallelJobPartitions reports whether st runs the gherkin
// feature scenarios of the pull-request parallel job partitions, each of
// which its run takes whole, rather than those of a capability profile tag
// group or a tag expression.
func PlacedInParallelJobPartitions(st capabilityprofile.Definition) bool {
	return st.Runs != capabilityprofile.RunsGoPackages && st.GherkinPlacement == capabilityprofile.PlacementParallelJobPartitions
}

// inParallelJobPartitions reports whether st may run a gherkin feature
// scenario of a pull-request parallel job partition: one placed there, or
// one with no placement, which a tag expression filters from them.
func inParallelJobPartitions(st capabilityprofile.Definition) bool {
	return st.Runs != capabilityprofile.RunsGoPackages &&
		(st.GherkinPlacement == "" || st.GherkinPlacement == capabilityprofile.PlacementParallelJobPartitions)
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

// deployedCauses select a capability profile of target deployed, which
// runs the server image the pull request builds and the package that
// deploys it: the server image's selection, and a change to that package or
// one it links.
func (s *selected) deployedCauses() []cause {
	var cs []cause
	if slices.ContainsFunc(s.plan.Images.Entries, func(e Entry) bool { return e.Name == ServerImage }) {
		cs = append(cs, cause{text: "runs the selected server image", via: "image:" + ServerImage})
	}
	return append(cs, s.labPackageCauses(deployedPackage, "the deployed server's package ")...)
}

// suites selects each runner-local capability profile that a change to
// what gherkin feature scenarios run reaches (featureRun), that runs a
// gherkin feature scenario of a changed feature file or a selected
// parallel job partition, that applies a changed Terraform root, whose
// provisioned test infrastructure's package is or links a changed package,
// or whose capability profile file, hosting environment settings or
// placement changed (profileFileCauses).
func (s *selected) suites() error {
	p := s.in.catalog.Placement()
	for _, st := range s.in.catalog.Definitions() {
		if !st.ProvisionedTestInfrastructure.RunnerLocal() {
			continue
		}
		cs := s.profileFileCauses(st, true)
		if st.Runs != capabilityprofile.RunsGoPackages {
			cs = append(cs, s.featureRun()...)
		}
		for _, f := range s.in.features {
			if !s.changedFeature(f) {
				continue
			}
			if runs, _ := f.runs(st, p); runs {
				cs = append(cs, cause{text: "runs a gherkin feature scenario of changed " + f.repoPath(), files: []string{f.repoPath()}})
			}
		}
		if PlacedInParallelJobPartitions(st) {
			for _, q := range s.plan.Features.ParallelJobPartitions {
				cs = append(cs, cause{text: "runs selected parallel job partition " + q.Name, via: partitionPrefix + q.Name})
			}
		}
		for _, r := range st.TerraformRoots {
			for _, f := range s.in.changed {
				if under(f, r) {
					cs = append(cs, cause{text: "changed " + f + " in root " + r, files: []string{f}})
				}
			}
		}
		if st.Runs != capabilityprofile.RunsGoPackages {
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

// images selects the runner images by their definitions, the bake file and
// the image tool, which builds them and generates their pins, and the server
// image by its definition and build tooling or a package its binary links.
func (s *selected) images() {
	var runner, server []cause
	for _, f := range s.in.changed {
		if (under(f, runnerImagesDir) && !slices.Contains(runnerImagesIgnored, f)) || imageBuild(f) {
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
// which build every image.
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

// selectGo selects the Go job named name, other than the tests, for cs.
func (s *selected) selectGo(name string, cs []cause) {
	s.add(goPrefix+name, cs...)
	v := s.plan.Go.verdict(name)
	v.Selected = true
	v.Reasons = append(v.Reasons, reasons(cs)...)
}

// linuxOnly are the systems of mode packages. No Go code changed, so what
// a test does with a changed file does not depend on the system's build.
var linuxOnly = []string{"linux"}

// selectTests selects the Go tests in mode for cs: in mode all every
// package on every system with the native suite, in mode packages the
// packages of dirs on Linux, with the native suite when one of them has
// TestAcc tests.
func (s *selected) selectTests(mode string, dirs []string, cs []cause) {
	s.add(goPrefix+GoTests, cs...)
	t := &s.plan.Go.Tests
	t.Mode = mode
	t.Reasons = append(t.Reasons, reasons(cs)...)
	if mode == TestsAll {
		t.Packages, t.Systems, t.Acceptance = []string{allPackages}, slices.Clone(graph.GOOS), true
		return
	}
	t.Systems = slices.Clone(linuxOnly)
	for _, d := range dirs {
		t.Packages = append(t.Packages, packagePattern(d))
		if pkg := s.in.graph.InDir(d); pkg != nil && pkg.Acc {
			t.Acceptance = true
		}
	}
}

// packagePattern is the go list pattern of the package in dir, relative
// to the module root.
func packagePattern(dir string) string {
	if dir == "." {
		return dir
	}
	return "./" + dir
}

// goJobs selects each Go job an input of which changed. The tests run in
// mode all for a path in a package's directory, which its code, tests or
// testdata hold: Go's test cache then reruns what that path reaches. A
// path only a package's recorded reads match changes no package's code, so
// it runs the tests of the reading packages alone, in mode packages; a
// package the tree no longer has reads nothing. The build reads the
// packages' sources, the lint every Go file, in the main module or not,
// and the worker build the server binary's packages and its own tooling.
func (s *selected) goJobs() {
	var owned, build, lint, workers []cause
	for _, f := range s.in.changed {
		changed := cause{text: "changed " + f, files: []string{f}}
		if pkg, source := s.in.graph.Owner(f); pkg != nil {
			owned = append(owned, cause{text: "changed " + f + " in package " + pkg.ImportPath, files: []string{f}})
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
	var readers []string
	var read []cause
	for _, dir := range slices.Sorted(maps.Keys(s.in.maps.Reads)) {
		if pkg := s.in.graph.InDir(dir); pkg != nil {
			if cs := s.read(dir, "package "+pkg.ImportPath+" "); len(cs) > 0 {
				readers = append(readers, dir)
				read = append(read, cs...)
			}
		}
	}
	switch {
	case len(owned) > 0:
		s.selectTests(TestsAll, nil, append(owned, read...))
	case len(read) > 0:
		s.selectTests(TestsPackages, readers, read)
	}
	if bin := s.in.graph.InDir(serverBinaryDir); bin != nil {
		if files, ok := s.src[bin.ImportPath]; ok {
			workers = append(workers, cause{text: "the server binary " + bin.ImportPath + " changed", chain: []string{bin.ImportPath}, files: files})
		}
		workers = append(workers, s.linked(s.in.graph.Links(bin.ImportPath, false, nil), bin.ImportPath, "the server binary links ")...)
	}
	for name, cs := range map[string][]cause{GoBuild: build, GoLint: lint, GoWorkers: workers} {
		if len(cs) > 0 {
			s.selectGo(name, cs)
		}
	}
}

// checks selects the workflow lint for each changed path under
// workflowsDir or actionsDir, which it checks, and the reference and
// generated checks for each changed path their lists hold and each
// changed package their tools are or link.
func (s *selected) checks() {
	var workflows, reference, generated []cause
	for _, f := range s.in.changed {
		changed := cause{text: "changed " + f, files: []string{f}}
		if isGitHubConfiguration(f) {
			workflows = append(workflows, changed)
		}
		if listed(f, referenceDirs, nil) {
			reference = append(reference, changed)
		}
		if listed(f, generatedDirs, generatedFiles) {
			generated = append(generated, changed)
		}
	}
	reference = append(reference, s.toolCauses(referenceTools)...)
	generated = append(generated, s.toolCauses(generatorTools)...)
	for name, cs := range map[string][]cause{CheckWorkflows: workflows, CheckReference: reference, CheckGenerated: generated} {
		if len(cs) > 0 {
			s.selectCheck(name, cs)
		}
	}
}

// listed reports whether p is one of files or under one of dirs.
func listed(p string, dirs, files []string) bool {
	return slices.Contains(files, p) || slices.ContainsFunc(dirs, func(d string) bool { return under(p, d) })
}

// toolCauses is a cause for each changed path under the directory of one
// of tools, which covers a tool deleted from the graph, and for each
// changed package a tool links.
func (s *selected) toolCauses(tools []string) []cause {
	var cs []cause
	for _, dir := range tools {
		name := path.Base(dir)
		for _, f := range s.in.changed {
			if under(f, dir) {
				cs = append(cs, cause{text: "changed " + f + " of the tool " + name, files: []string{f}})
			}
		}
		if pkg := s.in.graph.InDir(dir); pkg != nil {
			cs = append(cs, s.linked(s.in.graph.Links(pkg.ImportPath, false, nil), pkg.ImportPath, "the tool "+name+" links ")...)
		}
	}
	return cs
}

// selectCheck selects the check named name for cs.
func (s *selected) selectCheck(name string, cs []cause) {
	s.add(checkPrefix+name, cs...)
	v := s.plan.Checks.Check(name)
	v.Selected = true
	v.Reasons = append(v.Reasons, reasons(cs)...)
}

// emptyReasons explains each section that selected nothing.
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
		"no changed path is a feature file of a pull-request parallel job partition, or in, linked or read by the features' test binary or linked by a binary under cmd")
	set(
		len(s.plan.CapabilityProfiles.Entries) == 0,
		&s.plan.CapabilityProfiles.Reason,
		"no runner-local capability profile runs a changed feature file or a selected parallel job partition, runs what a change reaches, or applies a changed root or provisioned test infrastructure",
	)
	set(len(s.plan.Images.Entries) == 0, &s.plan.Images.Reason,
		fmt.Sprintf("no changed path is under %s, %s or %s, is %s, or is linked by the server binary",
			runnerImagesDir, serverImageDir, strings.Join(imageToolDirs, " or "), bakeFile))
	set(s.plan.Go.Tests.Mode == TestsNone, &s.plan.Go.Tests.Reason,
		"no changed path is in a package's directory or read by a package's tests")
	set(!s.plan.Go.Build.Selected, &s.plan.Go.Build.Reason,
		"no changed path is a source of a package")
	set(!s.plan.Go.Lint.Selected, &s.plan.Go.Lint.Reason,
		fmt.Sprintf("no changed path is a Go file, under %s, or %s", strings.Join(lintDirs, " or "), strings.Join(lintFiles, ", ")))
	set(!s.plan.Go.Workers.Selected, &s.plan.Go.Workers.Reason,
		fmt.Sprintf("no changed path is under %s or %s, is %s or %s, or is linked by the server binary",
			strings.Join(workerDirs, " or "), strings.Join(imageToolDirs, " or "), bakeFile, strings.Join(workerFiles, " or ")))
	set(!s.plan.Checks.Workflows.Selected, &s.plan.Checks.Workflows.Reason,
		fmt.Sprintf("no changed path is under %s or %s", workflowsDir, actionsDir))
	set(!s.plan.Checks.Reference.Selected, &s.plan.Checks.Reference.Reason,
		fmt.Sprintf("no changed path is under %s or the tool %s, or in a package it links",
			strings.Join(referenceDirs, ", "), strings.Join(referenceTools, ", ")))
	set(!s.plan.Checks.Generated.Selected, &s.plan.Checks.Generated.Reason,
		fmt.Sprintf("no changed path is under %s, is one of the %d files make generate reads or writes, or is under the tools %s or in a package they link",
			strings.Join(generatedDirs, ", "), len(generatedFiles), strings.Join(generatorTools, ", ")))
}
