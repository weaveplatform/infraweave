package docscheck

import (
	"cmp"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

// vocabularyFindings runs the vocabulary check alone over repo with the
// pending list waiting and returns its findings as strings.
func vocabularyFindings(t *testing.T, repo fs.FS, waiting []pending) []string {
	t.Helper()
	c := &checker{repo: repo, pending: waiting}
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
	slices.Sort(want)
	if got := vocabularyFindings(t, repo, nil); !slices.Equal(got, want) {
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
	if got := vocabularyFindings(t, repo, nil); len(got) != 0 {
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
	if got := vocabularyFindings(t, repo, nil); !slices.Equal(got, want) {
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
	if got := vocabularyFindings(t, repo, nil); !slices.Equal(got, want) {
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
	if got := vocabularyFindings(t, repo, waiting); !slices.Equal(got, want) {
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
	if got := vocabularyFindings(t, repo, nil); len(got) != 0 {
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
	if got := vocabularyFindings(t, repo, nil); !slices.Equal(got, want) {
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
	if got := vocabularyFindings(t, repo, nil); !slices.Equal(got, want) {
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
		`docs/diagrams/test/broken.drawio:1: vocabulary: the labels cannot be read: XML syntax error on line 2: unexpected EOF`,
		`docs/diagrams/test/compressed.drawio:1: vocabulary: the labels cannot be read: page "Page-1" is compressed; save it uncompressed`,
	}
	if got := vocabularyFindings(t, repo, nil); !slices.Equal(got, want) {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestUnitRepositoryNamesGoogleCloudGCPInProductCode runs the vocabulary
// check over the repository, whose pending entries are the only trees that
// still name the cloud google. It reads the whole tree, so it runs in make
// docs-check alone.
func TestUnitRepositoryNamesGoogleCloudGCPInProductCode(t *testing.T) {
	for _, f := range vocabularyFindings(t, repofiles.FS(t, "."), vocabularyPending) {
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
	got := vocabularyFindings(t, repo, nil)
	if len(got) != 1 || !strings.Contains(got[0], "internal/x/a.go:3") || !strings.Contains(got[0], "google-cloud-id") {
		t.Fatalf("findings = %q", got)
	}
	if got := vocabularyFindings(t, repo, []pending{{"internal/x/", "google-cloud-id"}}); len(got) != 0 {
		t.Fatalf("findings with the entry waiting = %q", got)
	}
}
