package docscheck

import (
	"cmp"
	"errors"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

// vocabularyFindings runs the vocabulary check alone over repo with the
// pending list waiting and the quoted-code forms quoted, and returns its
// findings as strings.
func vocabularyFindings(t *testing.T, repo fs.FS, waiting []pending, quoted []quotedCode) []string {
	t.Helper()
	c := &checker{repo: repo, pending: waiting, quoted: quoted}
	if err := c.vocabulary(); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(c.found))
	for _, f := range c.found {
		got = append(got, f.String())
	}
	slices.Sort(got)
	return got
}

// TestUnitVocabularyRefusesEachBannedBareWord puts one line per rule in
// each kind of file the check scans and expects each finding to name the
// rule, the file and the line.
func TestUnitVocabularyRefusesEachBannedBareWord(t *testing.T) {
	// words is one fixture line per rule; the tag rule has its own line in
	// the feature file.
	words := []struct{ rule, text string }{
		{"bare-suite", "the suite"},
		{"bare-scenario", "the scenario"},
		{"bare-partition", "a partition"},
		{"bare-case", "a case"},
		{"bare-batch", "a batch"},
		{"bare-cell", "a cell"},
		{"bare-substrate", "the substrate"},
		{"retired-lab", "the labs"},
		{"retired-infrastructure", "dockerservices"},
		{"retired-profile-name", "workers-aws"},
		{"google-cloud-id", "on google"},
	}
	lines := func(prefix, suffix string) string {
		var b strings.Builder
		for _, w := range words {
			b.WriteString(prefix + w.text + suffix + "\n")
		}
		return b.String()
	}
	tags := lines("@", "")
	tags = strings.NewReplacer(" ", "-").Replace(tags)
	// quoted is one comment line per quoted-code form and kept google form,
	// which pass, and per near miss of them, which is refused with refused.
	const retired, cloud = "is retired; use the terms of GLOSSARY.md's Testing section",
		"names the cloud google; write gcp, or Google Cloud in prose"
	quoted := []struct{ text, refused string }{
		{"io.infraweave.lab.owner", ""},
		{"iw-lab-0123-state", ""},
		{"infraweave-workers-lab-rg", ""},
		{"$(LAB) run", ""},
		{"Lab.Run", ""},
		{"test/acceptance/out/lab/aws", ""},
		{"Google 8.8.8.8", ""},
		{"google_storage_bucket", ""},
		{"google.subject", ""},
		{"the lab", `retired-lab: "lab" ` + retired},
		{"iw-labs", `retired-lab: "labs" ` + retired},
		{"the Lab runs", `retired-lab: "Lab" ` + retired},
		{"$(LABS)", `retired-lab: "LABS" ` + retired},
		{"io.infraweave.labs", `retired-lab: "labs" ` + retired},
		{"infraweave-workers-lab", `retired-lab: "lab" ` + retired},
		{"Google 8.8.4.4", `google-cloud-id: "Google" ` + cloud},
	}
	quotedGo := "package a\n\n"
	for _, q := range quoted {
		quotedGo += "// " + q.text + "\n"
	}
	repo := fstest.MapFS{
		"docs/testing/a.md": file(lines("", "")),
		"docs/research/decisions/0016-testing-and-acceptance.md": file(lines("", "")),
		"test/terraform/x/README.md":                             file(lines("", "")),
		"test/lab/a.md":                                          file(lines("", "")),
		"test/lab/a.yaml":                                        file(lines("# ", "")),
		".github/workflows/a.yml":                                file(lines("- name: ", "")),
		".github/actions/a/action.yml":                           file(lines("x: 1 # ", "")),
		"Makefile":                                               file(lines("## t: ", "") + "suite-run: x\n"),
		"internal/devtools/lab/a.go":                             file("package a\n\n" + lines("// ", "")),
		"tools/infraweave-lab/a.go":                              file("package a\n\nvar _ = []string{\n" + lines(`"`, `",`) + "}\n"),
		"test/lab/a.go":                                          file("package a\n\n" + lines("// ", "")),
		"test/acceptance/features/a.feature":                     file(tags + "@lab:github @policies\nFeature: f\n"),
		"GLOSSARY.md":                                            file("# G\n\n### Testing\n\n" + lines("", "")),
		"docs/diagrams/test/a.drawio": file(`<mxfile><diagram name="p"><mxGraphModel><root>` + "\n" +
			lines(`<mxCell style="text;html=1;" value="&lt;b&gt;`, `&lt;/b&gt;"/>`) + "</root></mxGraphModel></diagram></mxfile>\n"),
	}
	want := make([]string, 0, len(words)*len(repo)+4)
	for p := range repo {
		start := 1
		switch {
		case p == "tools/infraweave-lab/a.go":
			start = 4
		case strings.HasSuffix(p, ".go"):
			start = 3
		case strings.HasSuffix(p, ".drawio"):
			start = 2
		case p == "GLOSSARY.md":
			start = 5
		}
		for i, w := range words {
			msg := "is retired; use the terms of GLOSSARY.md's Testing section"
			word := strings.Fields(w.text)[len(strings.Fields(w.text))-1]
			if w.rule == "bare-scenario" {
				msg = `is retired; write "gherkin feature scenario"`
			}
			f := Finding{Path: p, Line: start + i, Message: "vocabulary " + w.rule + `: "` + word + `" ` + msg}
			want = append(want, f.String())
		}
	}
	want = append(want,
		`test/acceptance/features/a.feature:12: vocabulary retired-lab: "lab" is retired; use the terms of GLOSSARY.md's Testing section`,
		`test/acceptance/features/a.feature:12: vocabulary retired-tag: "@lab:github" is retired`,
		`test/acceptance/features/a.feature:12: vocabulary retired-tag: "@policies" is retired`,
		`Makefile:12: vocabulary bare-suite: "suite" is retired; use the terms of GLOSSARY.md's Testing section`,
		// The files under the product trees are also read line by line.
		`internal/devtools/lab/a.go:13: vocabulary google-cloud-id: "google" names the cloud google; write gcp, or Google Cloud in prose`,
		`test/acceptance/features/a.feature:11: vocabulary google-cloud-id: "google" names the cloud google; write gcp, or Google Cloud in prose`,
	)
	repo["internal/devtools/lab/quoted.go"] = file(quotedGo)
	for i, q := range quoted {
		if q.refused != "" {
			f := Finding{Path: "internal/devtools/lab/quoted.go", Line: 3 + i, Message: "vocabulary " + q.refused}
			want = append(want, f.String())
		}
	}
	slices.Sort(want)
	if got := vocabularyFindings(t, repo, nil, quotedCodeForms); !slices.Equal(got, want) {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestUnitVocabularyAdmitsTheQualifiedTerms checks that the permitted
// phrases, other people's words and code as it is today produce no
// finding, and that the files and lines outside the scan are not read.
func TestUnitVocabularyAdmitsTheQualifiedTerms(t *testing.T) {
	admitted := strings.Join([]string{
		"A platform capability profile, one gherkin feature scenario, one parallel job partition.",
		"Run it with --capability-profile through infraweave-lab and test/lab/deployment.",
		`It needs provider "google" and google_container_cluster, hashicorp/google, google.golang.org,`,
		"cloud.google.com, google-github-actions/auth and googleapis/release-please-action.",
		"In that case, in case, in this case, in either case, in which case: case-insensitive, lower case.",
		"Scenario: A pool is created",
		"Scenario Outline: pools",
		"It quotes `internal/devtools/lab/legacy/scenario/run.go`, `scenario.Build` and internal/devtools/lab/legacy/scenario/.",
		"It imports `github.com/weaveplatform/infraweave/internal/devtools/lab/legacy/dockerservices` from test/terraform/google/.",
		"It imports `github.com/google/uuid` and github.com/google/go-cmp/cmp.",
		"A godog.Scenario, a sc.Scenario and the INFRAWEAVE_LAB_ROOT variable.",
	}, "\n")
	repo := fstest.MapFS{
		"docs/testing/a.md":                                file(admitted + "\n```\nthe suite\n```\n"),
		"docs/testing/testdata/a.md":                       file("the suite\n"),
		"docs/research/decisions/0001-a.md":                file("the suite\n"),
		"docs/research/decisions/0016-x.md":                file("the suite\n"),
		"test/terraform/x/main.md":                         file("the suite\n"),
		"test/terraform/google/README.md":                  file("Roots under test/terraform/google/ hold provider \"google\".\n"),
		"test/lab/a.yaml":                                  file("suite: x # in that case\n  - name: parallel job partition\n"),
		"test/lab/a.yml":                                   file("# the suite\n"),
		".github/workflows/nightly.yml":                    file("# the suite\n"),
		".github/workflows/vendors-upstream.yml":           file("# the suite\n"),
		".github/workflows/sub/a.yml":                      file("# the suite\n"),
		".github/actions/a/other.yml":                      file("# the suite\n"),
		"Makefile":                                         file("SUITE := x\nA := suite\n\techo suite\nprofile-run: x ## run the infraweave-lab tool\n"),
		"internal/devtools/lab/legacy/scenario/run.go":     file("package scenario\n\n// ScenarioContext is godog's.\nvar suiteName = 1\n"),
		"internal/devtools/lab/legacy/dockerservices/a.go": file("package dockerservices\n"),
		"test/acceptance/features/a.feature":               file("@case:success @op:stackCreate\nFeature: the suite\n  Scenario: a case\n"),
		"test/acceptance/steps.go":                         file("// the suite\npackage acceptance\n"),
		"GLOSSARY.md": file("# G\n\nthe suite\n\n### Testing\n\n**Term**:\nA term.\n_Avoid_: suite, scenario, lab\n\n" +
			"### Other\n\nthe suite\n"),
		"docs/diagrams/test/a.drawio": file(`<mxfile><diagram name="p"><mxGraphModel><root>` + "\n" +
			`<mxCell id="suite" style="text;html=1;suite=1;" value="one &lt;b&gt;gherkin feature scenario&lt;/b&gt;"/>` + "\n" +
			`<mxCell id="lab" style="html=1;" value="&amp;lt;short id&amp;gt;.&amp;lt;test DNS zone&amp;gt; through infraweave-lab"/>` + "\n" +
			"</root></mxGraphModel></diagram></mxfile>\n"),
		"docs/diagrams/test/a.drawio.svg": file(`<svg content="the suite">the suite</svg>` + "\n"),
		"docs/diagrams/other/a.drawio":    file(`<mxfile><diagram name="p"><mxCell value="the suite"/></diagram></mxfile>` + "\n"),
	}
	if got := vocabularyFindings(t, repo, nil, nil); len(got) != 0 {
		t.Errorf("findings:\n%s", strings.Join(got, "\n"))
	}
}

// TestUnitVocabularyRefusesTheRetiredScenarioPhrases checks that each
// retired phrase is reported once, naming what to write instead, and that
// a quoted path stops admitting the word once the path is gone.
func TestUnitVocabularyRefusesTheRetiredScenarioPhrases(t *testing.T) {
	repo := fstest.MapFS{
		"docs/testing/a.md": file("a capability scenario\na platform capability scenario\na platform scenario\n" +
			"a test scenario\na gherkin test scenario\nthe scenario\n" +
			"`internal/devtools/lab/legacy/scenario/gone.go`\n`scenario`\n"),
	}
	want := []string{
		`docs/testing/a.md:1: vocabulary bare-scenario: "capability scenario" is retired; write "capability profile"`,
		`docs/testing/a.md:2: vocabulary bare-scenario: "platform capability scenario" is retired; write "capability profile"`,
		`docs/testing/a.md:3: vocabulary bare-scenario: "platform scenario" is retired; write "capability profile"`,
		`docs/testing/a.md:4: vocabulary bare-scenario: "test scenario" is retired; write "gherkin feature scenario"`,
		`docs/testing/a.md:5: vocabulary bare-scenario: "gherkin test scenario" is retired; write "gherkin feature scenario"`,
		`docs/testing/a.md:6: vocabulary bare-scenario: "scenario" is retired; write "gherkin feature scenario"`,
		`docs/testing/a.md:7: vocabulary bare-scenario: "scenario" is retired; write "gherkin feature scenario"`,
		`docs/testing/a.md:8: vocabulary bare-scenario: "scenario" is retired; write "gherkin feature scenario"`,
	}
	if got := vocabularyFindings(t, repo, nil, nil); !slices.Equal(got, want) {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestUnitVocabularyScansGoCommentsAndStringsOnly checks that a Go file's
// comments and string literals are held to the vocabulary and its
// identifiers are not.
func TestUnitVocabularyScansGoCommentsAndStringsOnly(t *testing.T) {
	repo := fstest.MapFS{
		"tools/infraweave-lab/a.go": file("package a\n\n// the suite\nvar suiteName = \"suite\"\n"),
	}
	want := []string{
		`tools/infraweave-lab/a.go:3: vocabulary bare-suite: "suite" is retired; use the terms of GLOSSARY.md's Testing section`,
		`tools/infraweave-lab/a.go:4: vocabulary bare-suite: "suite" is retired; use the terms of GLOSSARY.md's Testing section`,
	}
	if got := vocabularyFindings(t, repo, nil, nil); !slices.Equal(got, want) {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestUnitVocabularyPendingEntriesMustStillMatch checks that a pending
// entry suppresses its rule's findings under its path and nothing else,
// and that an entry over a clean file is itself a finding.
func TestUnitVocabularyPendingEntriesMustStillMatch(t *testing.T) {
	repo := fstest.MapFS{
		"docs/testing/a.md":     file("the suite\n"),
		"docs/testing/b.md":     file("the batch\n"),
		"docs/testing/clean.md": file("a platform capability profile\n"),
		"Makefile":              file("## t: the suite\n"),
	}
	waiting := []pending{
		{"Makefile", "bare-suite"},
		{"docs/testing/", "bare-suite"},
		{"docs/testing/clean.md", "bare-cell"},
	}
	want := []string{
		`docs/testing/b.md:1: vocabulary bare-batch: "batch" is retired; use the terms of GLOSSARY.md's Testing section`,
		vocabularyFile + `:1: pending entry {docs/testing/clean.md, bare-cell} matches nothing; delete it`,
	}
	if got := vocabularyFindings(t, repo, waiting, nil); !slices.Equal(got, want) {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestUnitVocabularyPendingListIsSorted keeps the pending list sorted by
// path then rule with no duplicates, so each rename's diff to it is
// deletions alone.
func TestUnitVocabularyPendingListIsSorted(t *testing.T) {
	order := func(a, b pending) int { return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Rule, b.Rule)) }
	if !slices.IsSortedFunc(vocabularyPending, order) {
		t.Error("vocabularyPending is not sorted by Path then Rule")
	}
	if len(slices.Compact(slices.Clone(vocabularyPending))) != len(vocabularyPending) {
		t.Error("vocabularyPending has a duplicate entry")
	}
	ids := make([]string, 0, len(vocabularyRules))
	for _, r := range vocabularyRules {
		ids = append(ids, r.id)
	}
	for _, w := range vocabularyPending {
		if !slices.Contains(ids, w.Rule) {
			t.Errorf("pending entry {%s, %s} names no rule", w.Path, w.Rule)
		}
	}
}

// quotedCodeExamples is a text each quoted-code form matches whole, keyed by
// the form's source; every form of quotedCodeForms has one.
var quotedCodeExamples = map[string]string{
	`Google 8\.8\.8\.8`:             "Google 8.8.8.8",
	`\$\(LAB\)`:                     "$(LAB)",
	`\bLab\.[A-Z]\w*`:               "Lab.Run",
	`\biw-lab-[\w*.-]*`:             "iw-lab-0123-state",
	`infraweave-workers-lab-rg`:     "infraweave-workers-lab-rg",
	`io\.infraweave\.lab\.[a-z*-]+`: "io.infraweave.lab.*",
	`test/acceptance/out/lab\b`:     "test/acceptance/out/lab",
}

// TestUnitVocabularyQuotedCodeFormsMustStillMatch checks that a form allows
// its rule's words inside its match and nothing else, and that a form which
// allows nothing, because it matches no text, only words of other rules or
// only files outside its own, is itself a finding.
func TestUnitVocabularyQuotedCodeFormsMustStillMatch(t *testing.T) {
	repo := fstest.MapFS{
		"docs/testing/a.md": file("the iw-lab-x owner\nthe suite\nthe only-lab owner\n"),
	}
	forms := []quotedCode{
		{form: regexp.MustCompile(`iw-lab-\w+`), rules: []string{"retired-lab"}},
		{form: regexp.MustCompile(`nowhere-lab`), rules: []string{"retired-lab"}},
		{form: regexp.MustCompile(`only-lab`), rules: []string{"retired-lab"}, only: []string{"docs/testing/b.md"}},
		{form: regexp.MustCompile(`the suite`), rules: []string{"retired-lab"}},
	}
	want := []string{
		`docs/testing/a.md:2: vocabulary bare-suite: "suite" is retired; use the terms of GLOSSARY.md's Testing section`,
		`docs/testing/a.md:3: vocabulary retired-lab: "lab" is retired; use the terms of GLOSSARY.md's Testing section`,
		vocabularyFile + ":1: quoted-code form `nowhere-lab` allows nothing; delete it",
		vocabularyFile + ":1: quoted-code form `only-lab` allows nothing; delete it",
		vocabularyFile + ":1: quoted-code form `the suite` allows nothing; delete it",
	}
	if got := vocabularyFindings(t, repo, nil, forms); !slices.Equal(got, want) {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestUnitVocabularyQuotedCodeFormsAreClosedPerRule checks that each form of
// quotedCodeForms allows its example under its own rules and under no other
// rule, and that a banned word of another rule inside a form's match is
// still refused.
func TestUnitVocabularyQuotedCodeFormsAreClosedPerRule(t *testing.T) {
	for _, q := range quotedCodeForms {
		ex, ok := quotedCodeExamples[q.form.String()]
		if !ok {
			t.Errorf("quoted-code form `%s` has no example in quotedCodeExamples", q.form)
			continue
		}
		if m := q.form.FindStringIndex(ex); m == nil || m[0] != 0 || m[1] != len(ex) {
			t.Errorf("quoted-code form `%s` does not match its example %q whole", q.form, ex)
		}
		c := &checker{quoted: []quotedCode{q}, quotedUsed: make([]bool, 1)}
		for _, r := range vocabularyRules {
			if got, want := c.quotedCodeAllowed(r.id, "docs/testing/a.md", ex, 0, len(ex)), slices.Contains(q.rules, r.id); got != want {
				t.Errorf("quoted-code form `%s` allows rule %s over %q: %v, want %v", q.form, r.id, ex, got, want)
			}
		}
	}
	if len(quotedCodeExamples) != len(quotedCodeForms) {
		t.Errorf("quotedCodeExamples has %d examples for %d forms", len(quotedCodeExamples), len(quotedCodeForms))
	}
	repo := fstest.MapFS{
		"docs/testing/a.md": file("iw-lab-suite-google\nio.infraweave.lab.scenario\nLab.Batch\n$(LAB) test/acceptance/out/lab infraweave-workers-lab-rg\n"),
		"internal/x/a.go":   file("// Google 8.8.8.8\n"),
	}
	want := []string{
		`docs/testing/a.md:1: vocabulary bare-suite: "suite" is retired; use the terms of GLOSSARY.md's Testing section`,
		`docs/testing/a.md:1: vocabulary google-cloud-id: "google" is retired; use the terms of GLOSSARY.md's Testing section`,
		`docs/testing/a.md:2: vocabulary bare-scenario: "scenario" is retired; write "gherkin feature scenario"`,
		`docs/testing/a.md:3: vocabulary bare-batch: "Batch" is retired; use the terms of GLOSSARY.md's Testing section`,
	}
	if got := vocabularyFindings(t, repo, nil, quotedCodeForms); !slices.Equal(got, want) {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestUnitVocabularyQuotedCodeFormsAreSorted keeps quotedCodeForms sorted by
// the form's source with no duplicates, each naming rules that exist, so the
// forms each rename adds merge without conflict.
func TestUnitVocabularyQuotedCodeFormsAreSorted(t *testing.T) {
	if !slices.IsSortedFunc(quotedCodeForms, func(a, b quotedCode) int { return cmp.Compare(a.form.String(), b.form.String()) }) {
		t.Error("quotedCodeForms is not sorted by the form's source")
	}
	ids := make([]string, 0, len(vocabularyRules))
	for _, r := range vocabularyRules {
		ids = append(ids, r.id)
	}
	for i, q := range quotedCodeForms {
		if i > 0 && q.form.String() == quotedCodeForms[i-1].form.String() {
			t.Errorf("quoted-code form `%s` is listed twice", q.form)
		}
		if len(q.rules) == 0 {
			t.Errorf("quoted-code form `%s` names no rule", q.form)
		}
		for _, r := range q.rules {
			if !slices.Contains(ids, r) {
				t.Errorf("quoted-code form `%s` names rule %s, which does not exist", q.form, r)
			}
		}
	}
}

// TestUnitVocabularyGoogleRuleAdmitsTheKeptForms checks that the vocabulary's
// google-cloud-id rule admits each kept form of googleKeeps that the
// product-file scan admits.
func TestUnitVocabularyGoogleRuleAdmitsTheKeptForms(t *testing.T) {
	for _, text := range []string{
		"accounts.google.com", "google.golang.org", "github.com/google/uuid", "golang.org/x/oauth2/google",
		"google.subject", "google.groups", "google.protobuf", "google.Credentials", "google_storage_bucket",
	} {
		c := &checker{repo: fstest.MapFS{"internal/x/a.go": file("// " + text + "\n")}}
		n := 0
		if err := c.googleIdentifiers(func(string, int, string, string, ...any) { n++ }); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("the product-file scan refuses %q", text)
		}
		repo := fstest.MapFS{"docs/testing/a.md": file(text + "\n")}
		if got := vocabularyFindings(t, repo, nil, nil); len(got) != 0 {
			t.Errorf("the google-cloud-id rule refuses %q:\n%s", text, strings.Join(got, "\n"))
		}
	}
}

// TestUnitVocabularyReadErrors checks that a file or tree the check cannot
// read fails it rather than passing unchecked.
func TestUnitVocabularyReadErrors(t *testing.T) {
	m := fstest.MapFS{
		"docs/testing/a.md": file("x\n"),
		"GLOSSARY.md":       file("x\n"),
	}
	for _, name := range []string{"docs/testing/a.md", "GLOSSARY.md"} {
		c := &checker{repo: failFS{m: m, name: name}}
		if err := c.vocabulary(); !errors.Is(err, errRead) {
			t.Errorf("vocabulary with %s unreadable = %v, want %v", name, err, errRead)
		}
	}
}

// TestUnitVocabularySkipsMarkedLines checks that a line ending in the allow
// marker and the lines of an off/on block are not held to the vocabulary,
// in the glossary's Testing section as in any other markdown file.
func TestUnitVocabularySkipsMarkedLines(t *testing.T) {
	repo := fstest.MapFS{
		"docs/testing/a.md": file("| suite, batch | platform capability profile | " + markerAllow + "\n\n" +
			markerOff + "\n**Lab**:\nThe scenario.\n" + markerOn + "\n"),
		"GLOSSARY.md": file("# G\n\n### Testing\n\n" + markerOff + "\n**Lab**:\nA tool.\n_Avoid_: lab\n" + markerOn + "\n" +
			"The word \"scenario\". " + markerAllow + "\n"),
	}
	if got := vocabularyFindings(t, repo, nil, nil); len(got) != 0 {
		t.Errorf("findings:\n%s", strings.Join(got, "\n"))
	}
}

// TestUnitVocabularyRejectsAnUnbalancedMarker checks that an off with no
// on, and an on with no off, are each a finding, and that the words after
// an unclosed off stay hidden rather than doubling the report.
func TestUnitVocabularyRejectsAnUnbalancedMarker(t *testing.T) {
	repo := fstest.MapFS{
		"docs/testing/a.md": file(markerOn + "\nthe platform\n" + markerOff + "\nthe suite\n"),
		"docs/testing/b.md": file(markerOff + "\nthe suite\n" + markerOff + "\nthe batch\n" + markerOn + "\n"),
	}
	want := []string{
		`docs/testing/a.md:1: vocabulary marker: ` + markerOn + ` has no ` + markerOff,
		`docs/testing/a.md:3: vocabulary marker: ` + markerOff + ` has no ` + markerOn,
		`docs/testing/b.md:1: vocabulary marker: ` + markerOff + ` has no ` + markerOn,
	}
	if got := vocabularyFindings(t, repo, nil, nil); !slices.Equal(got, want) {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestUnitVocabularyRejectsAMarkerThatHidesNothing checks that an allow
// line and an off/on block with no banned word are each a finding, so a
// marker goes when the words it hid are reworded.
func TestUnitVocabularyRejectsAMarkerThatHidesNothing(t *testing.T) {
	repo := fstest.MapFS{
		"docs/testing/a.md": file("a platform capability profile " + markerAllow + "\n\n" +
			markerOff + "\none gherkin feature scenario\n" + markerOn + "\n"),
	}
	want := []string{
		`docs/testing/a.md:1: vocabulary marker: the allow marker hides no banned word; delete it`,
		`docs/testing/a.md:3: vocabulary marker: the off/on block hides no banned word; delete it`,
	}
	if got := vocabularyFindings(t, repo, nil, nil); !slices.Equal(got, want) {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestUnitVocabularyReadsDiagramLabelsAsTheyRender checks that a diagram
// cell's label is read line by line as it renders, at the line of the
// element that holds it, including a cell wrapped in an <object> for its
// own data, and that a diagram whose labels cannot be read is a finding.
func TestUnitVocabularyReadsDiagramLabelsAsTheyRender(t *testing.T) {
	cells := strings.Join([]string{
		`<mxfile host="h">`,
		`  <diagram name="p">`,
		`    <mxGraphModel><root>`,
		`      <mxCell id="br" style="rounded=1;html=1;" value="&lt;b&gt;lab&lt;/b&gt;&lt;br&gt;zone"`,
		`        vertex="1"><mxGeometry as="geometry"/></mxCell>`,
		`      <mxCell id="plain" style="text;" value="the&#xa;batch"/>`,
		`      <mxCell id="nbsp" style="html=1;" value="a&amp;nbsp;cell"/>`,
		`      <object id="data" label="the &lt;i&gt;substrate&lt;/i&gt;" owner="ops">`,
		`        <mxCell style="html=1;" vertex="1"/>`,
		`      </object>`,
		`      <mxCell id="after" style="html=1;" value="a partition"/>`,
		`    </root></mxGraphModel>`,
		`  </diagram>`,
		`</mxfile>`,
	}, "\n")
	repo := fstest.MapFS{
		"docs/diagrams/test/a.drawio":          file(cells + "\n"),
		"docs/diagrams/test/compressed.drawio": file(`<mxfile><diagram name="Page-1">7V1rd6</diagram></mxfile>` + "\n"),
		"docs/diagrams/test/broken.drawio":     file(`<mxfile><diagram>` + "\n"),
	}
	retired := `is retired; use the terms of GLOSSARY.md's Testing section`
	want := []string{
		`docs/diagrams/test/a.drawio:11: vocabulary bare-partition: "partition" ` + retired,
		`docs/diagrams/test/a.drawio:4: vocabulary retired-lab: "lab" ` + retired,
		`docs/diagrams/test/a.drawio:6: vocabulary bare-batch: "batch" ` + retired,
		`docs/diagrams/test/a.drawio:7: vocabulary bare-cell: "cell" ` + retired,
		`docs/diagrams/test/a.drawio:8: vocabulary bare-substrate: "substrate" ` + retired,
		`docs/diagrams/test/broken.drawio:1: vocabulary: the labels cannot be read: read the XML: XML syntax error on line 2: unexpected EOF`,
		`docs/diagrams/test/compressed.drawio:1: vocabulary: the labels cannot be read: page "Page-1" is compressed; save it uncompressed`,
	}
	if got := vocabularyFindings(t, repo, nil, nil); !slices.Equal(got, want) {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestUnitRepositoryNamesGoogleCloudGCPInProductCode runs the vocabulary
// check over the repository, whose pending entries are the only trees that
// still name the cloud google. It reads the whole tree, so it runs in make
// docs-check alone.
func TestUnitRepositoryNamesGoogleCloudGCPInProductCode(t *testing.T) {
	for _, f := range vocabularyFindings(t, repofiles.FS(t, "."), vocabularyPending, quotedCodeForms) {
		if strings.Contains(f, "google-cloud-id") {
			t.Error(f)
		}
	}
}

// TestUnitVocabularyRefusesAGoogleIdentifier reads one file per form: a
// Go constructor and an enum name the served API no longer has are refused;
// Google's issuer, the product's name, and the refusal in its two files pass.
func TestUnitVocabularyRefusesAGoogleIdentifier(t *testing.T) {
	const refusal = `{"provider":"GOOGLE_SERVICE_ACCOUNT"}`
	for _, tc := range []struct {
		name, path, text string
		want             int
	}{
		{"a constructor", "internal/x/a.go", "package x\n\nfunc NewGoogle() {}\n", 1},
		{"a retired enum name", "internal/x/a.go", "var _ = `\"provider\":\"GOOGLE_SERVICE_ACCOUNT\"`\n", 1},
		{"a feature file", "test/acceptance/features/a.feature", "  Given google holds a role\n", 1},
		{"a line with two words", "internal/x/a.go", "var google, Google int\n", 2},
		{"the issuer", "internal/x/a.go", "var _ = \"https://accounts.google.com\"\n", 0},
		{"the product's name", "internal/x/a.go", "// Google Cloud's metadata server answers Google service account tokens.\n", 0},
		{"Spacelift's sign-in enum", "api/src/a.yaml", "  - GOOGLE\n", 0},
		{"the refusal in its feature", "test/acceptance/features/workers/pool_identity.feature", refusal + "\n", 0},
		{"the refusal in its test", "internal/workers/internal/adapters/pg/pool_identity_test.go", refusal + "\n", 0},
		{"a generated file", "internal/x/a.gen.go", "const FederationProviderGOOGLEOAUTH = 1\n", 0},
		{"the upstream catalogue", "internal/policies/internal/catalogue/upstream/a.rego", "google\n", 0},
		{"a recorded capture", "test/fixtures/captures/a.json", "google\n", 0},
		{"the CEL variable in the fake", "internal/cloud/gcpfake/gcpfake.go", "cel.Variable(\"google\", t)\n", 0},
		{"the CEL variable elsewhere", "internal/x/a.go", "cel.Variable(\"google\", t)\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &checker{repo: fstest.MapFS{tc.path: file(tc.text)}}
			n := 0
			if err := c.googleIdentifiers(func(string, int, string, string, ...any) { n++ }); err != nil {
				t.Fatal(err)
			}
			if n != tc.want {
				t.Fatalf("%d findings, want %d", n, tc.want)
			}
		})
	}
}

// TestUnitVocabularyReportsAProductFileFinding leaves a pending entry to
// suppress a finding of a product file like any other rule's.
func TestUnitVocabularyReportsAProductFileFinding(t *testing.T) {
	repo := fstest.MapFS{"internal/x/a.go": file("package x\n\nfunc NewGoogle() {}\n")}
	got := vocabularyFindings(t, repo, nil, nil)
	if len(got) != 1 || !strings.Contains(got[0], "internal/x/a.go:3") || !strings.Contains(got[0], "google-cloud-id") {
		t.Fatalf("findings = %q", got)
	}
	if got := vocabularyFindings(t, repo, []pending{{"internal/x/", "google-cloud-id"}}, nil); len(got) != 0 {
		t.Fatalf("findings with the entry waiting = %q", got)
	}
}
