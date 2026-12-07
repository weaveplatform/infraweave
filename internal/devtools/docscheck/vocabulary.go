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

// vocabularyPending is sorted by Path then Rule; each later rename deletes
// its own entries.
var vocabularyPending = []pending{
	{".github/workflows/", "bare-batch"},                                                 // until the workflows run capability profiles
	{".github/workflows/", "bare-case"},                                                  // until the workflows run capability profiles
	{".github/workflows/", "bare-partition"},                                             // until the workflows run capability profiles
	{".github/workflows/", "bare-scenario"},                                              // until the workflows run capability profiles
	{".github/workflows/", "bare-suite"},                                                 // until the workflows run capability profiles
	{".github/workflows/", "retired-lab"},                                                // until the workflows run capability profiles
	{".github/workflows/", "retired-profile-name"},                                       // until the workflows run capability profiles
	{"Makefile", "bare-partition"},                                                       // until the make targets run capability profiles
	{"Makefile", "bare-scenario"},                                                        // until the make targets run capability profiles
	{"Makefile", "bare-suite"},                                                           // until the make targets run capability profiles
	{"Makefile", "retired-lab"},                                                          // until the make targets run capability profiles
	{"Makefile", "retired-profile-name"},                                                 // until the make targets run capability profiles
	{"docs/research/decisions/0016-testing-and-acceptance.md", "bare-case"},              // until the decision takes the test taxonomy throughout
	{"docs/research/decisions/0016-testing-and-acceptance.md", "bare-partition"},         // until the decision takes the test taxonomy throughout
	{"docs/research/decisions/0016-testing-and-acceptance.md", "bare-scenario"},          // until the decision takes the test taxonomy throughout
	{"docs/research/decisions/0016-testing-and-acceptance.md", "bare-suite"},             // until the decision takes the test taxonomy throughout
	{"docs/research/decisions/0016-testing-and-acceptance.md", "google-cloud-id"},        // until the cloud ID is gcp
	{"docs/research/decisions/0016-testing-and-acceptance.md", "retired-infrastructure"}, // until the decision takes the test taxonomy throughout
	{"docs/research/decisions/0016-testing-and-acceptance.md", "retired-lab"},            // until the decision takes the test taxonomy throughout
	{"docs/research/decisions/0016-testing-and-acceptance.md", "retired-profile-name"},   // until the decision takes the test taxonomy throughout
	{"docs/testing/", "bare-batch"},                                                      // until the testing pages take the test taxonomy
	{"docs/testing/", "bare-case"},                                                       // until the testing pages take the test taxonomy
	{"docs/testing/", "bare-partition"},                                                  // until the testing pages take the test taxonomy
	{"docs/testing/", "bare-scenario"},                                                   // until the testing pages take the test taxonomy
	{"docs/testing/", "bare-suite"},                                                      // until the testing pages take the test taxonomy
	{"docs/testing/", "google-cloud-id"},                                                 // until the cloud ID is gcp
	{"docs/testing/", "retired-infrastructure"},                                          // until the testing pages take the test taxonomy
	{"docs/testing/", "retired-lab"},                                                     // until the testing pages take the test taxonomy
	{"docs/testing/", "retired-profile-name"},                                            // until the testing pages take the test taxonomy
	{"internal/devtools/lab/", "bare-case"},                                              // until infraweave-lab's packages take the test taxonomy
	{"internal/devtools/lab/", "bare-partition"},                                         // until infraweave-lab's packages take the test taxonomy
	{"internal/devtools/lab/", "bare-scenario"},                                          // until infraweave-lab's packages take the test taxonomy
	{"internal/devtools/lab/", "bare-suite"},                                             // until infraweave-lab's packages take the test taxonomy
	{"internal/devtools/lab/", "google-cloud-id"},                                        // until the cloud ID is gcp
	{"internal/devtools/lab/", "retired-infrastructure"},                                 // until infraweave-lab's packages take the test taxonomy
	{"internal/devtools/lab/", "retired-lab"},                                            // until infraweave-lab's packages take the test taxonomy
	{"internal/devtools/lab/", "retired-profile-name"},                                   // until infraweave-lab's packages take the test taxonomy
	{"test/acceptance/features/", "retired-lab"},                                         // until the feature tags name capability profiles
	{"test/acceptance/features/", "retired-profile-name"},                                // until the feature tags name capability profiles
	{"test/acceptance/features/", "retired-tag"},                                         // until the feature tags name capability profiles
	{"test/lab/", "bare-case"},                                                           // until the capability profile files move
	{"test/lab/", "bare-partition"},                                                      // until the capability profile files move
	{"test/lab/", "bare-scenario"},                                                       // until the capability profile files move
	{"test/lab/", "bare-suite"},                                                          // until the capability profile files move
	{"test/lab/", "google-cloud-id"},                                                     // until the cloud ID is gcp
	{"test/lab/", "retired-infrastructure"},                                              // until the capability profile files move
	{"test/lab/", "retired-lab"},                                                         // until the capability profile files move
	{"test/lab/", "retired-profile-name"},                                                // until the capability profile files move
	{"test/lab/suite/", "bare-batch"},                                                    // until the capability profile files move
	{"test/terraform/", "bare-batch"},                                                    // until the provisioned test infrastructure roots are renamed
	{"test/terraform/", "bare-case"},                                                     // until the provisioned test infrastructure roots are renamed
	{"test/terraform/", "bare-scenario"},                                                 // until the provisioned test infrastructure roots are renamed
	{"test/terraform/", "bare-suite"},                                                    // until the provisioned test infrastructure roots are renamed
	{"test/terraform/", "google-cloud-id"},                                               // until the cloud ID is gcp
	{"test/terraform/", "retired-lab"},                                                   // until the provisioned test infrastructure roots are renamed
	{"test/terraform/", "retired-profile-name"},                                          // until the provisioned test infrastructure roots are renamed
	{"test/terraform/lab/", "bare-partition"},                                            // until the provisioned test infrastructure roots are renamed
	{"test/terraform/lab/", "retired-infrastructure"},                                    // until the provisioned test infrastructure roots are renamed
	{"tools/infraweave-lab/", "bare-suite"},                                              // until infraweave-lab's commands take the test taxonomy
	{"tools/infraweave-lab/", "retired-lab"},                                             // until infraweave-lab's commands take the test taxonomy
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
	scanDocs scanKind = iota // markdown outside fenced code
	scanData                 // YAML comments and name: values
	scanMake                 // Makefile help lines and target names
	scanGo                   // Go comments and string literals
	scanTags                 // Gherkin tag lines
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
	retiredLab    = regexp.MustCompile(`(?i)\blab[ -]suites?\b|\blab platforms?\b|\bvcs-lab\b|` +
		`\bkubernetes-lab\b|\bvcs lab\b|\bcloud lab\b|\bcloudlab\b|\blabctl\b|\blabs?\b`)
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
	"@vcs-lab", "@kubernetes-lab", "@scim-compliance", "@managed-cloud-workers", "@policies", "@bitbucket-dc",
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
		if precededBy(l, s, `provider "`, "hashicorp/", "cloud.") ||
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
	for i, w := range c.pending {
		if !used[i] {
			c.add(vocabularyFile, 1, "pending entry {%s, %s} matches nothing; delete it", w.Path, w.Rule)
		}
	}
	return nil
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
			if r.allowed != nil && r.allowed(c, p, t.text, s, e) {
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
	if kind == scanDocs {
		text, markers = docsText(src)
	} else {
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
