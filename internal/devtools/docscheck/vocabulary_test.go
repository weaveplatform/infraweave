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

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// vocabularyFindings runs the vocabulary check alone over repo with the
// quoted-code forms quoted and the kept google forms keeps, and returns its
// findings as strings.
func vocabularyFindings(t *testing.T, repo fs.FS, quoted []quotedCode, keeps []googleKeep) []string {
	t.Helper()
	c := &checker{repo: repo, quoted: quoted, keeps: keeps}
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

// keepsMatching is the kept google forms of googleKeeps that match one of
// texts, so a fixture can use the repository's forms without the others
// being reported as allowing nothing.
func keepsMatching(texts ...string) []googleKeep {
	var out []googleKeep
	for _, k := range googleKeeps {
		if slices.ContainsFunc(texts, k.re.MatchString) {
			out = append(out, k)
		}
	}
	return out
}

// bannedWords is one fixture line per rule; the tag rule has its own line in
// the feature file.
var bannedWords = []struct{ rule, text string }{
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

// bannedLines is one line per banned word, each between prefix and suffix.
func bannedLines(prefix, suffix string) string {
	var b strings.Builder
	for _, w := range bannedWords {
		b.WriteString(prefix + w.text + suffix + "\n")
	}
	return b.String()
}

// TestUnitVocabularyRefusesEachBannedBareWord puts one line per rule in
// each kind of file the check scans and expects each finding to name the
// rule, the file and the line.
func TestUnitVocabularyRefusesEachBannedBareWord(t *testing.T) {
	tags := strings.NewReplacer(" ", "-").Replace(bannedLines("@", ""))
	// quoted is one line per quoted-code form and kept google form, which
	// pass, and per near miss of them, which is refused with refused.
	const retired = "is retired; use the terms of GLOSSARY.md's Testing section"
	quoted := []struct{ text, refused string }{
		{"io.infraweave.lab.owner", ""},
		{"iw-lab-0123-state", ""},
		{"test/acceptance/out/lab/aws", ""},
		{"google.subject", ""},
		{"the lab", `retired-lab: "lab" ` + retired},
		{"iw-labs", `retired-lab: "labs" ` + retired},
		{"the Lab runs", `retired-lab: "Lab" ` + retired},
		{"io.infraweave.labs", `retired-lab: "labs" ` + retired},
		{"test/acceptance/out/labs", `retired-lab: "labs" ` + retired},
		{"google.cloud", `google-cloud-id: "google" ` + retired},
	}
	var quotedDoc strings.Builder
	for _, q := range quoted {
		quotedDoc.WriteString(q.text + "\n")
	}
	repo := fstest.MapFS{
		"docs/testing/a.md":                                      file(bannedLines("", "")),
		"docs/implementation/definition-of-done.md":              file(bannedLines("", "")),
		"docs/research/decisions/0016-testing-and-acceptance.md": file(bannedLines("", "")),
		"test/acceptance/features/a.feature":                     file(tags + "@lab:github @policies\nFeature: f\n"),
		"GLOSSARY.md":                                            file("# G\n\n### Testing\n\n" + bannedLines("", "")),
	}
	want := make([]string, 0, len(bannedWords)*len(repo)+len(quoted)+5)
	for p := range repo {
		start := 1
		if p == "GLOSSARY.md" {
			start = 5
		}
		for i, w := range bannedWords {
			msg := retired
			word := strings.Fields(w.text)[len(strings.Fields(w.text))-1]
			if w.rule == "bare-scenario" {
				msg = `is retired; write "gherkin feature scenario"`
			}
			f := Finding{Path: p, Line: start + i, Message: "vocabulary " + w.rule + `: "` + word + `" ` + msg}
			want = append(want, f.String())
		}
	}
	want = append(want,
		`test/acceptance/features/a.feature:12: vocabulary retired-lab: "lab" `+retired,
		`test/acceptance/features/a.feature:12: vocabulary retired-tag: "@lab:github" is retired`,
		`test/acceptance/features/a.feature:12: vocabulary retired-tag: "@policies" is retired`,
		// The product files are also read line by line for google.
		`internal/x/a.go:3: vocabulary google-cloud-id: "google" names the cloud google; write gcp, or Google Cloud in prose`,
		`test/acceptance/features/a.feature:11: vocabulary google-cloud-id: "google" names the cloud google; write gcp, or Google Cloud in prose`,
	)
	repo["internal/x/a.go"] = file("package x\n\n// on google\n")
	repo["docs/testing/quoted.md"] = file(quotedDoc.String())
	for i, q := range quoted {
		if q.refused != "" {
			f := Finding{Path: "docs/testing/quoted.md", Line: 1 + i, Message: "vocabulary " + q.refused}
			want = append(want, f.String())
		}
	}
	slices.Sort(want)
	if got := vocabularyFindings(t, repo, quotedCodeForms, keepsMatching("google.subject")); !slices.Equal(got, want) {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestUnitVocabularyIgnoresTheLabTrees puts every banned word in each tree
// the check does not read, the lab's own code, files and diagrams, and
// expects no finding from any of them while a test document beside them is
// still held to the vocabulary.
func TestUnitVocabularyIgnoresTheLabTrees(t *testing.T) {
	drawio := `<mxfile><diagram name="p"><mxGraphModel><root>` + "\n" +
		bannedLines(`<mxCell style="text;html=1;" value="`, `"/>`) + "</root></mxGraphModel></diagram></mxfile>\n"
	repo := fstest.MapFS{
		"test/terraform/x/README.md":   file(bannedLines("", "")),
		"test/lab/a.md":                file(bannedLines("", "")),
		"test/lab/a.yaml":              file(bannedLines("# ", "")),
		"test/lab/a.go":                file("package a\n\n" + bannedLines("// ", "")),
		".github/workflows/a.yml":      file(bannedLines("- name: ", "")),
		".github/actions/a/action.yml": file(bannedLines("x: 1 # ", "")),
		"internal/devtools/lab/a.go":   file("package a\n\nfunc NewGoogle() {}\n\n" + bannedLines("// ", "")),
		"tools/infraweave-lab/a.go":    file("package a\n\nvar _ = []string{\n" + bannedLines(`"`, `",`) + "}\n"),
		"docs/diagrams/test/a.drawio":  file(drawio),
		"Makefile":                     file(bannedLines("## t: ", "") + "suite-run: x\n"),
		"docs/testing/a.md":            file("the suite\n"),
	}
	want := []string{`docs/testing/a.md:1: vocabulary bare-suite: "suite" is retired; use the terms of GLOSSARY.md's Testing section`}
	if got := vocabularyFindings(t, repo, nil, nil); !slices.Equal(got, want) {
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
		"docs/implementation/plan.md":                      file("the suite\n"),
		"docs/research/decisions/0001-a.md":                file("the suite\n"),
		"docs/research/decisions/0016-x.md":                file("the suite\n"),
		"test/terraform/google/README.md":                  file("Roots under test/terraform/google/.\n"),
		"internal/devtools/lab/legacy/scenario/run.go":     file("package scenario\n"),
		"internal/devtools/lab/legacy/dockerservices/a.go": file("package dockerservices\n"),
		"test/acceptance/features/a.feature":               file("@case:success @op:stackCreate\nFeature: the suite\n  Scenario: a case\n"),
		"test/acceptance/steps.go":                         file("// the suite\npackage acceptance\n"),
		"GLOSSARY.md": file("# G\n\nthe suite\n\n### Testing\n\n**Term**:\nA term.\n_Avoid_: suite, scenario, lab\n\n" +
			"### Other\n\nthe suite\n"),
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

// quotedCodeExamples is a text each quoted-code form matches whole, keyed by
// the form's source; every form of quotedCodeForms has one.
var quotedCodeExamples = map[string]string{
	`\biw-lab-[\w*.-]*`:             "iw-lab-0123-state",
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
	if got := vocabularyFindings(t, repo, forms, nil); !slices.Equal(got, want) {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestUnitVocabularyKeptGoogleFormsMustStillMatch checks that a kept google
// form used by a test document or by a product file counts as used, and
// that a form which allows nothing, because it matches no text or only
// files outside its own, is itself a finding.
func TestUnitVocabularyKeptGoogleFormsMustStillMatch(t *testing.T) {
	repo := fstest.MapFS{
		"docs/testing/a.md": file("the google.subject claim\n"),
		"internal/x/a.go":   file("// accounts.google.com issues it\n// the only.google form\n"),
	}
	keeps := []googleKeep{
		{re: regexp.MustCompile(`google\.subject`)},
		{re: regexp.MustCompile(`accounts\.google\.com`)},
		{re: regexp.MustCompile(`nowhere\.google`)},
		{re: regexp.MustCompile(`only\.google`), only: []string{"internal/x/b.go"}},
	}
	want := []string{
		googleFile + ":1: kept google form `nowhere\\.google` allows nothing; delete it",
		googleFile + ":1: kept google form `only\\.google` allows nothing; delete it",
		`internal/x/a.go:2: vocabulary google-cloud-id: "google" names the cloud google; write gcp, or Google Cloud in prose`,
	}
	slices.Sort(want)
	if got := vocabularyFindings(t, repo, nil, keeps); !slices.Equal(got, want) {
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
		"docs/testing/a.md": file("iw-lab-suite-google\nio.infraweave.lab.scenario\ntest/acceptance/out/lab\n"),
	}
	want := []string{
		`docs/testing/a.md:1: vocabulary bare-suite: "suite" is retired; use the terms of GLOSSARY.md's Testing section`,
		`docs/testing/a.md:1: vocabulary google-cloud-id: "google" is retired; use the terms of GLOSSARY.md's Testing section`,
		`docs/testing/a.md:2: vocabulary bare-scenario: "scenario" is retired; write "gherkin feature scenario"`,
	}
	if got := vocabularyFindings(t, repo, quotedCodeForms, nil); !slices.Equal(got, want) {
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
		"google.subject", "google.groups", "google.protobuf", "google.Credentials",
	} {
		c := &checker{repo: fstest.MapFS{"internal/x/a.go": file("// " + text + "\n")}, keeps: googleKeeps}
		n := 0
		if err := c.googleIdentifiers(func(string, int, string, string, ...any) { n++ }); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("the product-file scan refuses %q", text)
		}
		repo := fstest.MapFS{"docs/testing/a.md": file(text + "\n")}
		if got := vocabularyFindings(t, repo, nil, keepsMatching(text)); len(got) != 0 {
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

// TestUnitRepositoryNamesGoogleCloudGCPInProductCode runs the vocabulary
// check over the repository and expects no product or acceptance file to
// name the cloud google. It reads the whole tree, so it runs in make
// docs-check alone.
func TestUnitRepositoryNamesGoogleCloudGCPInProductCode(t *testing.T) {
	for _, f := range vocabularyFindings(t, repofiles.FS(t, "."), quotedCodeForms, googleKeeps) {
		if strings.Contains(f, "google-cloud-id") {
			t.Error(f)
		}
	}
}

// TestUnitVocabularyRefusesAGoogleIdentifier reads one file per form: a
// Go constructor and an enum name the served API no longer has are refused;
// Google's issuer, the product's name, the refusal in its two files and the
// tooling under internal/devtools pass.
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
		{"the refusal in its test", "internal/workers/adapters/postgres/pool_identity_test.go", refusal + "\n", 0},
		{"a generated file", "internal/x/a.gen.go", "const FederationProviderGOOGLEOAUTH = 1\n", 0},
		{"the upstream catalogue", "internal/policies/core/catalogue/upstream/a.rego", "google\n", 0},
		{"a recorded capture", "test/fixtures/captures/a.json", "google\n", 0},
		{"the tooling", "internal/devtools/lab/a.go", "package a\n\nfunc NewGoogle() {}\n", 0},
		{"the CEL variable in the fake", "internal/cloud/adapters/gcp/gcpfake/gcpfake.go", "cel.Variable(\"google\", t)\n", 0},
		{"the CEL variable elsewhere", "internal/x/a.go", "cel.Variable(\"google\", t)\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &checker{repo: fstest.MapFS{tc.path: file(tc.text)}, keeps: googleKeeps}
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

// TestUnitVocabularyReportsAProductFileFinding checks that the vocabulary
// check reports a product file's google at its line, under the
// google-cloud-id rule.
func TestUnitVocabularyReportsAProductFileFinding(t *testing.T) {
	repo := fstest.MapFS{"internal/x/a.go": file("package x\n\nfunc NewGoogle() {}\n")}
	got := vocabularyFindings(t, repo, nil, nil)
	if len(got) != 1 || !strings.Contains(got[0], "internal/x/a.go:3") || !strings.Contains(got[0], "google-cloud-id") {
		t.Fatalf("findings = %q", got)
	}
}
