package docscheck

import (
	"errors"
	"fmt"
	"go/scanner"
	"go/token"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

// vocabularyFile is where the pending list lives; a stale entry is reported
// against it.
const vocabularyFile = "internal/devtools/docscheck/vocabulary.go"

// pending suppresses the findings of one rule under Path, a file or a
// directory prefix ending in /, until the files there are renamed. An
// entry that suppresses nothing is itself a finding, so the list only
// shrinks.
type pending struct{ Path, Rule string }

// vocabularyPending is sorted by Path then Rule. Under internal/devtools/lab,
// test/lab and test/terraform an entry covers one root file or one directory
// of the tree's root, never the whole tree, so each rename deletes its own
// entries alone.
var vocabularyPending = []pending{
	// The Makefile, until its targets run capability profiles.
	{"Makefile", "bare-partition"},
	{"Makefile", "bare-scenario"},
	{"Makefile", "bare-suite"},
	{"Makefile", "retired-lab"},
	// infraweave-lab's packages, one entry per package directory or root file,
	// until they take the test taxonomy.
	{"internal/devtools/lab/acceptancerun/", "bare-partition"},
	{"internal/devtools/lab/acceptancerun/", "bare-scenario"},
	{"internal/devtools/lab/acceptancerun/", "bare-suite"},
	{"internal/devtools/lab/acceptancerun/", "retired-lab"},
	{"internal/devtools/lab/acceptancerun/", "retired-profile-name"},
	{"internal/devtools/lab/app/", "retired-lab"},
	{"internal/devtools/lab/baseline/", "bare-case"},
	{"internal/devtools/lab/baseline/", "bare-partition"},
	{"internal/devtools/lab/baseline/", "bare-suite"},
	{"internal/devtools/lab/baseline/", "retired-lab"},
	{"internal/devtools/lab/baseline_test.go", "retired-lab"},
	{"internal/devtools/lab/bootstrap/", "bare-case"},
	{"internal/devtools/lab/bootstrap/", "bare-partition"},
	{"internal/devtools/lab/bootstrap/", "retired-lab"},
	{"internal/devtools/lab/capabilityprofile.go", "bare-partition"},
	{"internal/devtools/lab/changed/", "bare-partition"},
	{"internal/devtools/lab/changed/", "bare-scenario"},
	{"internal/devtools/lab/ci/", "bare-partition"},
	{"internal/devtools/lab/ci/", "bare-scenario"},
	{"internal/devtools/lab/ci/", "bare-suite"},
	{"internal/devtools/lab/ci/", "google-cloud-id"},
	{"internal/devtools/lab/ci/", "retired-lab"},
	{"internal/devtools/lab/ci/", "retired-profile-name"},
	{"internal/devtools/lab/ciidentity/", "retired-lab"},
	{"internal/devtools/lab/cloudresources/", "retired-lab"},
	{"internal/devtools/lab/command/", "bare-suite"},
	{"internal/devtools/lab/command/", "retired-lab"},
	{"internal/devtools/lab/commands_test.go", "retired-lab"},
	{"internal/devtools/lab/controls.go", "bare-suite"},
	{"internal/devtools/lab/controls.go", "retired-lab"},
	{"internal/devtools/lab/controls_test.go", "bare-suite"},
	{"internal/devtools/lab/controls_test.go", "retired-lab"},
	{"internal/devtools/lab/deployedserver/", "bare-suite"},
	{"internal/devtools/lab/deployedserver/", "retired-lab"},
	{"internal/devtools/lab/deployment.go", "bare-case"},
	{"internal/devtools/lab/deployment.go", "bare-scenario"},
	{"internal/devtools/lab/deployment.go", "retired-lab"},
	{"internal/devtools/lab/deployment_test.go", "retired-lab"},
	{"internal/devtools/lab/doc.go", "bare-partition"},
	{"internal/devtools/lab/doc.go", "bare-scenario"},
	{"internal/devtools/lab/doc.go", "bare-suite"},
	{"internal/devtools/lab/doc.go", "retired-lab"},
	{"internal/devtools/lab/evidence/", "bare-case"},
	{"internal/devtools/lab/evidence/", "bare-suite"},
	{"internal/devtools/lab/evidence/", "retired-lab"},
	{"internal/devtools/lab/fipsgate/", "bare-case"},
	{"internal/devtools/lab/fipsgate/", "bare-partition"},
	{"internal/devtools/lab/fipsgate/", "bare-scenario"},
	{"internal/devtools/lab/fipsgate/", "bare-suite"},
	{"internal/devtools/lab/fipsgate/", "retired-lab"},
	{"internal/devtools/lab/fipsgate_test.go", "retired-lab"},
	{"internal/devtools/lab/hostedvcsproviders/", "bare-scenario"},
	{"internal/devtools/lab/hostedvcsproviders/", "bare-suite"},
	{"internal/devtools/lab/hostedvcsproviders/", "retired-lab"},
	{"internal/devtools/lab/issue/", "bare-scenario"},
	{"internal/devtools/lab/issue/", "bare-suite"},
	{"internal/devtools/lab/journal/", "bare-scenario"},
	{"internal/devtools/lab/journal/", "bare-suite"},
	{"internal/devtools/lab/journal/", "google-cloud-id"},
	{"internal/devtools/lab/journal/", "retired-lab"},
	{"internal/devtools/lab/kube/", "bare-scenario"},
	{"internal/devtools/lab/kube/", "bare-suite"},
	{"internal/devtools/lab/kube/", "retired-lab"},
	{"internal/devtools/lab/lab.go", "bare-partition"},
	{"internal/devtools/lab/lab.go", "bare-scenario"},
	{"internal/devtools/lab/lab.go", "bare-suite"},
	{"internal/devtools/lab/lab.go", "retired-lab"},
	{"internal/devtools/lab/lab_test.go", "bare-partition"},
	{"internal/devtools/lab/lab_test.go", "google-cloud-id"},
	{"internal/devtools/lab/localdockerservices/", "bare-scenario"},
	{"internal/devtools/lab/localdockerservices/", "bare-suite"},
	{"internal/devtools/lab/localdockerservices/", "retired-lab"},
	{"internal/devtools/lab/localk3scluster/", "bare-scenario"},
	{"internal/devtools/lab/localk3scluster/", "bare-suite"},
	{"internal/devtools/lab/localtestcontainers/", "bare-scenario"},
	{"internal/devtools/lab/localtestcontainers/", "bare-suite"},
	{"internal/devtools/lab/managedcloudplatform/", "bare-case"},
	{"internal/devtools/lab/managedcloudplatform/", "bare-partition"},
	{"internal/devtools/lab/managedcloudplatform/", "bare-scenario"},
	{"internal/devtools/lab/managedcloudplatform/", "google-cloud-id"},
	{"internal/devtools/lab/managedcloudplatform/", "retired-lab"},
	{"internal/devtools/lab/managedcloudplatform/", "retired-profile-name"},
	{"internal/devtools/lab/matrix.go", "bare-partition"},
	{"internal/devtools/lab/misses/", "bare-partition"},
	{"internal/devtools/lab/misses/", "bare-scenario"},
	{"internal/devtools/lab/misses/", "bare-suite"},
	{"internal/devtools/lab/misses/", "retired-lab"},
	{"internal/devtools/lab/mtimes_test.go", "retired-lab"},
	{"internal/devtools/lab/onboard/", "bare-scenario"},
	{"internal/devtools/lab/onboard/", "bare-suite"},
	{"internal/devtools/lab/onboard/", "google-cloud-id"},
	{"internal/devtools/lab/onboard/", "retired-lab"},
	{"internal/devtools/lab/password/", "retired-lab"},
	{"internal/devtools/lab/perpackage/", "bare-suite"},
	{"internal/devtools/lab/pki/", "retired-lab"},
	{"internal/devtools/lab/plan/", "bare-case"},
	{"internal/devtools/lab/plan/", "bare-partition"},
	{"internal/devtools/lab/plan/", "bare-scenario"},
	{"internal/devtools/lab/plan/", "bare-suite"},
	{"internal/devtools/lab/plan/", "google-cloud-id"},
	{"internal/devtools/lab/plan/", "retired-lab"},
	{"internal/devtools/lab/preflight.go", "retired-lab"},
	{"internal/devtools/lab/preflight_test.go", "retired-lab"},
	{"internal/devtools/lab/readmap/", "bare-partition"},
	{"internal/devtools/lab/reap/", "google-cloud-id"},
	{"internal/devtools/lab/reap/", "retired-lab"},
	{"internal/devtools/lab/relyingparty/", "bare-case"},
	{"internal/devtools/lab/relyingparty/", "bare-partition"},
	{"internal/devtools/lab/relyingparty/", "google-cloud-id"},
	{"internal/devtools/lab/relyingparty/", "retired-lab"},
	{"internal/devtools/lab/run.go", "bare-partition"},
	{"internal/devtools/lab/run.go", "bare-scenario"},
	{"internal/devtools/lab/run.go", "bare-suite"},
	{"internal/devtools/lab/run.go", "retired-lab"},
	{"internal/devtools/lab/run_test.go", "bare-partition"},
	{"internal/devtools/lab/run_test.go", "bare-scenario"},
	{"internal/devtools/lab/run_test.go", "bare-suite"},
	{"internal/devtools/lab/run_test.go", "google-cloud-id"},
	{"internal/devtools/lab/run_test.go", "retired-lab"},
	{"internal/devtools/lab/seedrepository.go", "retired-lab"},
	{"internal/devtools/lab/seedrepository_test.go", "retired-lab"},
	{"internal/devtools/lab/terraform/", "bare-suite"},
	{"internal/devtools/lab/terraform/", "google-cloud-id"},
	{"internal/devtools/lab/terraform/", "retired-lab"},
	{"internal/devtools/lab/testinfrastructure/", "bare-scenario"},
	{"internal/devtools/lab/testinfrastructure/", "bare-suite"},
	{"internal/devtools/lab/trace/", "bare-case"},
	{"internal/devtools/lab/trace/", "bare-scenario"},
	{"internal/devtools/lab/trace/", "bare-suite"},
	{"internal/devtools/lab/tunnel/", "bare-case"},
	{"internal/devtools/lab/tunnel/", "bare-scenario"},
	{"internal/devtools/lab/tunnel/", "google-cloud-id"},
	{"internal/devtools/lab/tunnel/", "retired-lab"},
	{"internal/devtools/lab/unit.go", "bare-case"},
	// The capability profile files and their packages, one entry per directory
	// of test/lab, until they move.
	{"test/lab/capabilityprofile/", "bare-partition"},
	{"test/lab/capabilityprofile/", "bare-scenario"},
	{"test/lab/capabilityprofile/", "bare-suite"},
	{"test/lab/capabilityprofile/", "retired-lab"},
	{"test/lab/deployment/", "bare-scenario"},
	{"test/lab/deployment/", "bare-suite"},
	{"test/lab/deployment/", "retired-lab"},
	{"test/lab/deployment/", "retired-profile-name"},
	{"test/lab/githubapp/", "bare-scenario"},
	{"test/lab/githubapp/", "retired-lab"},
	{"test/lab/hosting-environments/", "bare-case"},
	{"test/lab/hosting-environments/", "bare-partition"},
	{"test/lab/hosting-environments/", "bare-scenario"},
	{"test/lab/hosting-environments/", "retired-lab"},
	{"test/lab/vcslive/", "bare-scenario"},
	{"test/lab/vcslive/", "bare-suite"},
	{"test/lab/vcslive/", "retired-lab"},
	// The provisioned test infrastructure roots, one entry per directory of
	// test/terraform and one for its README.md, until they are renamed.
	{"test/terraform/README.md", "bare-case"},
	{"test/terraform/README.md", "bare-partition"},
	{"test/terraform/README.md", "bare-scenario"},
	{"test/terraform/README.md", "bare-suite"},
	{"test/terraform/README.md", "google-cloud-id"},
	{"test/terraform/README.md", "retired-infrastructure"},
	{"test/terraform/README.md", "retired-lab"},
	{"test/terraform/README.md", "retired-profile-name"},
	{"test/terraform/cloud/", "bare-case"},
	{"test/terraform/cloud/", "bare-scenario"},
	{"test/terraform/cloud/", "retired-lab"},
	{"test/terraform/cloud/", "retired-profile-name"},
	{"test/terraform/hosted-vcs-providers/", "bare-case"},
	{"test/terraform/hosted-vcs-providers/", "bare-scenario"},
	{"test/terraform/hosted-vcs-providers/", "bare-suite"},
	{"test/terraform/hosted-vcs-providers/", "retired-lab"},
	// infraweave-lab's commands, until they take the test taxonomy.
	{"tools/infraweave-lab/", "bare-suite"},
	{"tools/infraweave-lab/", "retired-lab"},
}

// quotedCode is one spelling of a banned word that is code: a name that a
// file outside the scanned text writes or parses, so the text has to quote
// it as it is. A match of a rule in rules is allowed when it lies inside a
// match of form, and only in the files of only when only is set. A form
// that allows nothing is itself a finding, so the list only holds spellings
// that are still code.
type quotedCode struct {
	form  *regexp.Regexp
	rules []string
	only  []string
}

// quotedCodeForms is closed: a form allows its own rules and no other. It
// holds one form per line, sorted by the form's source.
var quotedCodeForms = []quotedCode{
	// The public resolver's label in internal/devtools/lab/tunnel/reach.go,
	// which its errors carry.
	{form: regexp.MustCompile(`Google 8\.8\.8\.8`), rules: []string{"google-cloud-id"}},
	// The variable the Makefile defines to run infraweave-lab, which the
	// targets' recipes name.
	{form: regexp.MustCompile(`\$\(LAB\)`), rules: []string{"retired-lab"}},
	// The run type of internal/devtools/lab/acceptancerun/run.go and its
	// methods and fields.
	{form: regexp.MustCompile(`\bLab\.[A-Z]\w*`), rules: []string{"retired-lab"}},
	// The owner internal/devtools/lab/journal/journal.go makes, which starts
	// every cloud resource name the reapers match.
	{form: regexp.MustCompile(`\biw-lab-[\w*.-]*`), rules: []string{"retired-lab"}},
	// The Azure resource group test/terraform/cloud/workers-identity/azure/main.tf
	// creates; a new name would replace the group and what it holds.
	{form: regexp.MustCompile(`infraweave-workers-lab-rg`), rules: []string{"retired-lab"}},
	// The Docker labels and cloud tags internal/devtools/lab/journal/journal.go
	// names, which the runs write and the reapers read; io.infraweave.lab.*
	// is all of them.
	{form: regexp.MustCompile(`io\.infraweave\.lab\.[a-z*-]+`), rules: []string{"retired-lab"}},
	// The run directory internal/devtools/lab/run.go writes; a run creates
	// it, so the existing-path allowance cannot see it.
	{form: regexp.MustCompile(`test/acceptance/out/lab\b`), rules: []string{"retired-lab"}},
}

// vocabularyUnsettled are workflows the check skips whole: they keep their
// names and job names until the catalogue of capability profiles gives
// their runs a row.
var vocabularyUnsettled = []string{
	".github/workflows/nightly.yml",
	".github/workflows/vendors-upstream.yml",
}

// scanKind is how a file's text is read for the vocabulary check.
type scanKind int

const (
	scanDocs   scanKind = iota // markdown outside fenced code
	scanData                   // YAML comments and name: values
	scanMake                   // Makefile help lines and target names
	scanGo                     // Go comments and string literals
	scanTags                   // Gherkin tag lines
	scanDrawio                 // draw.io cell labels, without their HTML
)

// vocabularyRoot is a tree the check walks, the files of it that it reads
// and how it reads them.
type vocabularyRoot struct {
	dir  string
	kind scanKind
	// match says whether the file at p, under dir, is scanned.
	match func(p string) bool
}

func hasExt(ext string) func(string) bool {
	return func(p string) bool { return path.Ext(p) == ext }
}

var vocabularyRoots = []vocabularyRoot{
	{"docs/testing", scanDocs, hasExt(".md")},
	{"docs/implementation", scanDocs, func(p string) bool {
		return p == "docs/implementation/definition-of-done.md" || p == "docs/implementation/fips-ci-budgets.md"
	}},
	{"docs/research/decisions", scanDocs, func(p string) bool {
		return p == "docs/research/decisions/0016-testing-and-acceptance.md"
	}},
	{"test/terraform", scanDocs, func(p string) bool { return path.Base(p) == "README.md" }},
	{"test/lab", scanDocs, hasExt(".md")},
	{"test/lab", scanData, hasExt(".yaml")},
	{".github/workflows", scanData, func(p string) bool {
		return path.Dir(p) == ".github/workflows" && path.Ext(p) == ".yml" &&
			!slices.Contains(vocabularyUnsettled, p)
	}},
	{".github/actions", scanData, func(p string) bool { return path.Base(p) == "action.yml" }},
	{"internal/devtools/lab", scanGo, hasExt(".go")},
	{"tools/infraweave-lab", scanGo, hasExt(".go")},
	{"test/lab", scanGo, hasExt(".go")},
	{"test/acceptance/features", scanTags, hasExt(".feature")},
	// A .drawio.svg beside a diagram is its export, whose labels are the
	// .drawio file's; its extension is .svg, so it is not read twice.
	{"docs/diagrams/test", scanDrawio, hasExt(".drawio")},
	{"Makefile", scanMake, func(p string) bool { return p == "Makefile" }},
}

// vocabularyRule is one banned word or phrase. allowed reports whether
// the match at line[s:e] of file p is one of the rule's exceptions.
type vocabularyRule struct {
	id      string
	re      *regexp.Regexp
	tagOnly bool
	allowed func(c *checker, p, line string, s, e int) bool
}

var (
	wordSuite     = regexp.MustCompile(`(?i)\bsuites?\b`)
	wordScenario  = regexp.MustCompile(`(?i)\bscenarios?\b`)
	wordPartition = regexp.MustCompile(`(?i)\bpartitions?\b`)
	wordCase      = regexp.MustCompile(`(?i)\bcases?\b`)
	wordBatch     = regexp.MustCompile(`(?i)\bbatch(?:es)?\b`)
	wordCell      = regexp.MustCompile(`(?i)\bcells?\b`)
	wordSubstrate = regexp.MustCompile(`(?i)\bsubstrates?\b`)
	retiredLab    = regexp.MustCompile(`(?i)\blab[ -]suites?\b|\blab platforms?\b|\bvcs[- ]lab\b|` +
		`\bkubernetes-lab\b|\bcloud lab\b|\bcloudlab\b|\blabctl\b|\blabs?\b`)
	retiredInfra = regexp.MustCompile(`(?i)\bdockerservices\b|\bkubecluster\b|\bvcsplatform\b|` +
		`\blab platform\b|\bplatform containers\b`)
	retiredProfile = regexp.MustCompile(`(?i)\b(?:objectstore-cloud|kek-cloud|workers-cloud|workers-aws|` +
		`workers-azure|workers-google|managed-cloud-workers|scim-compliance|accept-native|test/lab/suites)\b|` +
		`\bworkers-<cloud>`)
	wordGoogle = regexp.MustCompile(`\bgoogle\b`)
	tagToken   = regexp.MustCompile(`@\S+`)
	// goSelector is a quoted package-qualified name, such as scenario.Build.
	goSelector = regexp.MustCompile(`^\w+\.\w+`)
)

// retiredTags are the Gherkin tags whose words are retired; any tag
// starting @lab: is too.
var retiredTags = []string{
	"@kubernetes-lab", "@scim-compliance", "@managed-cloud-workers", "@policies", "@bitbucket-dc",
}

// scenarioPhrases are the retired phrases around "scenario", longest first,
// and what to write instead.
var scenarioPhrases = []struct{ before, instead string }{
	{"platform capability ", "capability profile"},
	{"gherkin test ", "gherkin feature scenario"},
	{"capability ", "capability profile"},
	{"platform ", "capability profile"},
	{"test ", "gherkin feature scenario"},
}

var vocabularyRules = []vocabularyRule{
	{id: "bare-suite", re: wordSuite},
	{id: "bare-scenario", re: wordScenario, allowed: scenarioAllowed},
	{id: "bare-partition", re: wordPartition, allowed: func(_ *checker, _, l string, s, _ int) bool {
		return precededBy(l, s, "parallel job ", "parallel-job-")
	}},
	{id: "bare-case", re: wordCase, allowed: func(_ *checker, _, l string, s, e int) bool {
		return precededBy(l, s, "in ", "in that ", "in this ", "in either ", "in which ", "lower ", "upper ") ||
			followedBy(l, e, "-insensitive", "-sensitive") ||
			precededBy(l, s, "@") && followedBy(l, e, ":")
	}},
	{id: "bare-batch", re: wordBatch},
	{id: "bare-cell", re: wordCell},
	{id: "bare-substrate", re: wordSubstrate},
	{id: "retired-lab", re: retiredLab, allowed: func(_ *checker, _, l string, s, e int) bool {
		return strings.EqualFold(l[s:e], "lab") && precededBy(l, s, "infraweave-", "test/", "devtools/")
	}},
	{id: "retired-infrastructure", re: retiredInfra, allowed: func(c *checker, p, l string, s, e int) bool {
		return c.inExistingPath(p, l, s, e)
	}},
	{id: "retired-profile-name", re: retiredProfile},
	{id: "retired-tag", tagOnly: true},
	{id: "google-cloud-id", re: wordGoogle, allowed: func(c *checker, p, l string, s, e int) bool {
		if googleAllowed(p, l, s, e) || precededBy(l, s, `provider "`, "hashicorp/", "cloud.", "github.com/") ||
			followedBy(l, e, "-github-actions/", ".golang.org", ".com") {
			return true
		}
		tok := pathToken(l, s, e)
		return (strings.Contains(tok, "/google/") || strings.HasSuffix(tok, "/google")) && c.existingPath(p, tok)
	}},
}

// scenarioAllowed admits the permitted phrase, Gherkin's keywords, godog's
// identifiers and code as it is today that the text quotes: a path that
// exists, or a package-qualified name of a package directory that exists.
func scenarioAllowed(c *checker, p, l string, s, e int) bool {
	switch {
	case precededBy(l, s, "gherkin feature "),
		l[s:e] == "Scenario" && followedBy(l, e, ":", " Outline"),
		precededBy(l, s, "godog.", "sc."),
		c.inExistingPath(p, l, s, e):
		return true
	}
	span, ok := backticked(l, s, e)
	if !ok || strings.Contains(span, "/") {
		return false
	}
	sel := goSelector.FindString(l[s:])
	return strings.HasPrefix(sel, l[s:e]+".") && strings.Contains(span, sel) && c.hasPackageDir(l[s:e])
}

// vocabulary holds the test documentation, the capability profile files,
// the workflows, the Makefile and infraweave-lab's own comments and
// strings to the test taxonomy of GLOSSARY.md's Testing section.
func (c *checker) vocabulary() error {
	used := make([]bool, len(c.pending))
	c.quotedUsed = make([]bool, len(c.quoted))
	report := func(p string, line int, rule, format string, args ...any) {
		for i, w := range c.pending {
			if w.Rule == rule && (p == w.Path || strings.HasSuffix(w.Path, "/") && strings.HasPrefix(p, w.Path)) {
				used[i] = true
				return
			}
		}
		c.add(p, line, "vocabulary "+rule+": "+format, args...)
	}
	for _, root := range vocabularyRoots {
		err := fs.WalkDir(c.repo, root.dir, func(p string, d fs.DirEntry, err error) error {
			switch {
			case errors.Is(err, fs.ErrNotExist) && p == root.dir:
				return fs.SkipDir
			case err != nil:
				return err
			case d.IsDir():
				if p != root.dir && slices.Contains(skipDirs, d.Name()) {
					return fs.SkipDir
				}
				return nil
			case !root.match(p):
				return nil
			}
			b, err := fs.ReadFile(c.repo, p)
			if err != nil {
				return fmt.Errorf("read %s: %w", p, err)
			}
			c.vocabularyText(p, root.kind, string(b), report)
			return nil
		})
		if err != nil {
			return fmt.Errorf("walk %s: %w", root.dir, err)
		}
	}
	b, err := fs.ReadFile(c.repo, glossaryDoc)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", glossaryDoc, err)
	}
	c.vocabularyText(glossaryDoc, scanDocs, glossaryTesting(string(b)), report)
	if err := c.googleIdentifiers(report); err != nil {
		return fmt.Errorf("walk the product files for google: %w", err)
	}
	for i, w := range c.pending {
		if !used[i] {
			c.add(vocabularyFile, 1, "pending entry {%s, %s} matches nothing; delete it", w.Path, w.Rule)
		}
	}
	for i, q := range c.quoted {
		if !c.quotedUsed[i] {
			c.add(vocabularyFile, 1, "quoted-code form `%s` allows nothing; delete it", q.form)
		}
	}
	return nil
}

// quotedCodeAllowed reports whether the match of rule at line[s:e] of file
// p lies inside a quoted-code form of that rule, and marks the form used.
func (c *checker) quotedCodeAllowed(rule, p, line string, s, e int) bool {
	for i, q := range c.quoted {
		if !slices.Contains(q.rules, rule) || q.only != nil && !slices.Contains(q.only, p) {
			continue
		}
		for _, m := range q.form.FindAllStringIndex(line, -1) {
			if m[0] <= s && e <= m[1] {
				c.quotedUsed[i] = true
				return true
			}
		}
	}
	return false
}

// vocabularyLine reports every banned word of one scanned piece of text.
func (c *checker) vocabularyLine(p string, t scanned, tags bool, report func(p string, line int, rule, format string, args ...any)) {
	for _, r := range vocabularyRules {
		if r.tagOnly {
			if !tags {
				continue
			}
			for _, tag := range tagToken.FindAllString(t.text, -1) {
				if slices.Contains(retiredTags, tag) || strings.HasPrefix(tag, "@lab:") {
					report(p, t.line, r.id, "%q is retired", tag)
				}
			}
			continue
		}
		for _, m := range r.re.FindAllStringIndex(t.text, -1) {
			s, e := m[0], m[1]
			if r.allowed != nil && r.allowed(c, p, t.text, s, e) || c.quotedCodeAllowed(r.id, p, t.text, s, e) {
				continue
			}
			word := t.text[s:e]
			switch {
			case r.id != "bare-scenario":
				report(p, t.line, r.id, "%q is retired; use the terms of GLOSSARY.md's Testing section", word)
			default:
				phrase, instead := word, "gherkin feature scenario"
				for _, ph := range scenarioPhrases {
					if precededBy(t.text, s, ph.before) {
						phrase, instead = t.text[s-len(ph.before):e], ph.instead
						break
					}
				}
				report(p, t.line, r.id, "%q is retired; write %q", phrase, instead)
			}
		}
	}
}

// The vocabulary markers of a markdown file. A line that names a retired
// word on purpose, such as a row of a table of retired phrases, ends in
// markerAllow; a longer passage sits between markerOff and markerOn.
const (
	markerAllow = "<!-- vocabulary:allow -->"
	markerOff   = "<!-- vocabulary:off -->"
	markerOn    = "<!-- vocabulary:on -->"
)

// vocabularyText reports the banned words of one file's text, read as
// kind. A marked line's words are not reported: they are what keeps its
// marker in place, so a marker that hides nothing is itself a finding.
func (c *checker) vocabularyText(p string, kind scanKind, src string, report func(p string, line int, rule, format string, args ...any)) {
	var text []scanned
	var markers []textMarker
	switch kind {
	case scanDocs:
		text, markers = docsText(src)
	case scanDrawio:
		var err error
		if text, err = drawioText(src); err != nil {
			c.add(p, 1, "vocabulary: the labels cannot be read: %v", err)
			return
		}
	default:
		text = scanText(kind, src)
	}
	hidden := map[int]bool{}
	for _, t := range text {
		if t.marker == 0 {
			c.vocabularyLine(p, t, kind == scanTags, report)
			continue
		}
		c.vocabularyLine(p, t, false, func(string, int, string, string, ...any) { hidden[t.marker] = true })
	}
	for _, m := range markers {
		switch {
		case m.problem != "":
			c.add(p, m.line, "vocabulary marker: %s", m.problem)
		case !hidden[m.line]:
			c.add(p, m.line, "vocabulary marker: %s hides no banned word; delete it", m.what)
		}
	}
}

// scanned is one piece of a file's text the vocabulary applies to. marker
// is the line of the marker that exempts it, or 0.
type scanned struct {
	line   int
	text   string
	marker int
}

// textMarker is an allow line or an off/on block of a markdown file, or a
// marker without its partner when problem is set.
type textMarker struct {
	line    int
	what    string
	problem string
}

// docsText is a markdown file's lines outside fenced code and without the
// _Avoid_: lines, which name the avoided words on purpose, and its
// vocabulary markers.
func docsText(src string) ([]scanned, []textMarker) {
	var out []scanned
	var markers []textMarker
	fenced, off := false, 0
	unclosed := func() textMarker { return textMarker{line: off, problem: markerOff + " has no " + markerOn} }
	for i, l := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fenced = !fenced
		case fenced || trimmed == "" || strings.HasPrefix(trimmed, "_Avoid_:"):
		case trimmed == markerOff:
			if off != 0 {
				markers = append(markers, unclosed())
			}
			off = i + 1
			markers = append(markers, textMarker{line: off, what: "the off/on block"})
		case trimmed == markerOn:
			if off == 0 {
				markers = append(markers, textMarker{line: i + 1, problem: markerOn + " has no " + markerOff})
			}
			off = 0
		case strings.HasSuffix(trimmed, markerAllow):
			markers = append(markers, textMarker{line: i + 1, what: "the allow marker"})
			out = append(out, scanned{i + 1, strings.TrimSuffix(trimmed, markerAllow), i + 1})
		default:
			out = append(out, scanned{i + 1, l, off})
		}
	}
	if off != 0 {
		markers = append(markers, unclosed())
	}
	return out, markers
}

func scanText(kind scanKind, src string) []scanned {
	if kind == scanGo {
		return goText(src)
	}
	var out []scanned
	for i, l := range strings.Split(src, "\n") {
		t := ""
		switch kind {
		case scanData:
			t = hashComment(l)
			key := strings.TrimPrefix(strings.TrimSpace(l), "- ")
			if v, ok := strings.CutPrefix(key, "name:"); ok {
				t = v
			}
		case scanMake:
			t = makeText(l)
		case scanTags:
			if strings.HasPrefix(strings.TrimSpace(l), "@") {
				t = l
			}
		}
		if t != "" {
			out = append(out, scanned{line: i + 1, text: t})
		}
	}
	return out
}

// makeTarget is a rule line's targets, before a colon that starts no
// variable assignment.
var makeTarget = regexp.MustCompile(`^([A-Za-z0-9_./%-]+(?:[ \t]+[A-Za-z0-9_./%-]+)*)[ \t]*::?(?:[^=]|$)`)

// makeText is the part of a Makefile line the vocabulary applies to: a ##
// help line, or the target names of a rule.
func makeText(l string) string {
	var t string
	if m := makeTarget.FindStringSubmatch(l); m != nil {
		t = m[1]
	}
	if i := strings.Index(l, "##"); i >= 0 && (i == 0 || l[i-1] == ' ' || l[i-1] == '\t') {
		t = strings.TrimSpace(t + " " + l[i:])
	}
	return t
}

// goText is the comments and string literals of a Go file, one piece per
// line. Identifiers and keywords are never scanned.
func goText(src string) []scanned {
	fset := token.NewFileSet()
	file := fset.AddFile("", -1, len(src))
	var s scanner.Scanner
	s.Init(file, []byte(src), nil, scanner.ScanComments)
	var out []scanned
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			return out
		}
		if tok != token.COMMENT && tok != token.STRING {
			continue
		}
		line := fset.Position(pos).Line
		for i, l := range strings.Split(lit, "\n") {
			out = append(out, scanned{line: line + i, text: l})
		}
	}
}

// glossaryTesting is GLOSSARY.md with every line outside its Testing
// section, from the ### heading to the next heading, blanked, so that
// findings keep the file's line numbers.
func glossaryTesting(src string) string {
	lines := strings.Split(src, "\n")
	in, fenced := false, false
	for i, l := range lines {
		trimmed := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fenced = !fenced
		case !fenced && (strings.HasPrefix(l, "### ") || strings.HasPrefix(l, "## ")):
			in = trimmed == "### Testing"
			lines[i] = ""
		}
		if !in {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}

func precededBy(l string, s int, words ...string) bool {
	return slices.ContainsFunc(words, func(w string) bool {
		return s >= len(w) && strings.EqualFold(l[s-len(w):s], w)
	})
}

func followedBy(l string, e int, words ...string) bool {
	return slices.ContainsFunc(words, func(w string) bool {
		return len(l)-e >= len(w) && strings.EqualFold(l[e:e+len(w)], w)
	})
}

// backticked is the code span of l around l[s:e], if there is one.
func backticked(l string, s, e int) (string, bool) {
	open := strings.LastIndexByte(l[:s], '`')
	if open < 0 || strings.Count(l[:s], "`")%2 == 0 {
		return "", false
	}
	end := strings.IndexByte(l[e:], '`')
	if end < 0 {
		return "", false
	}
	return l[open+1 : e+end], true
}

// pathDelims end the path-like token around a match.
const pathDelims = " \t\"'`()[]<>,;{}=|*"

// modulePath is the prefix of the repository's import paths.
const modulePath = "github.com/weaveplatform/infraweave/"

// pathToken is the path-like token of l around l[s:e], without trailing
// punctuation or a #fragment.
func pathToken(l string, s, e int) string {
	start := strings.LastIndexAny(l[:s], pathDelims) + 1
	end := len(l)
	if i := strings.IndexAny(l[e:], pathDelims); i >= 0 {
		end = e + i
	}
	tok, _, _ := strings.Cut(l[start:end], "#")
	return strings.TrimRight(tok, ".:…/")
}

// inExistingPath reports whether l[s:e] is part of a path that exists in
// the repository.
func (c *checker) inExistingPath(p, l string, s, e int) bool {
	return c.existingPath(p, pathToken(l, s, e))
}

// existingPath reports whether tok, a repository path, an import path of
// this module or a path relative to file p, names a file or directory.
func (c *checker) existingPath(p, tok string) bool {
	if !strings.Contains(tok, "/") {
		return false
	}
	tok = strings.TrimPrefix(tok, modulePath)
	if strings.HasPrefix(tok, "./") || strings.HasPrefix(tok, "../") {
		tok = path.Join(path.Dir(p), tok)
	}
	tok = strings.TrimPrefix(tok, "/")
	if !fs.ValidPath(tok) {
		return false
	}
	_, err := fs.Stat(c.repo, tok)
	return err == nil
}

// hasPackageDir reports whether a directory named name exists under the Go
// trees the vocabulary scans, so that a quoted name.Identifier is code as
// it is today.
func (c *checker) hasPackageDir(name string) bool {
	if c.dirNames == nil {
		c.dirNames = map[string]bool{}
		for _, root := range vocabularyRoots {
			if root.kind != scanGo {
				continue
			}
			_ = fs.WalkDir(c.repo, root.dir, func(_ string, d fs.DirEntry, err error) error {
				if err == nil && d.IsDir() {
					c.dirNames[d.Name()] = true
				}
				return nil
			})
		}
	}
	return c.dirNames[name]
}
