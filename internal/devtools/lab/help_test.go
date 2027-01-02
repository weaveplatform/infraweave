package lab

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/password"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// designDocument describes every command of the tree, one heading each.
const designDocument = "docs/testing/infraweave-lab.md"

// enumerated are the flags whose values are a closed set, by name: the
// help of each must name every value.
var enumerated = map[string][]string{
	"format":              {testselection.FormatJSON, testselection.FormatText},
	"scheme":              {password.PBKDF2, password.Bcrypt},
	"hosting-environment": capabilityprofile.HostingEnvironments,
	"platform": func() []string {
		values := make([]string, 0, len(capabilityprofile.Infrastructures))
		for _, p := range capabilityprofile.Infrastructures {
			values = append(values, string(p))
		}
		return values
	}(),
}

// commands is every command of the tree below and including root, in
// depth-first order.
func commands(root *cobra.Command) []*cobra.Command {
	all := make([]*cobra.Command, 0, 1+len(root.Commands()))
	all = append(all, root)
	for _, c := range root.Commands() {
		all = append(all, commands(c)...)
	}
	return all
}

// ownFlags are the flags a command defines itself; cobra adds help and
// version, whose usage is its own, while it executes.
func ownFlags(cmd *cobra.Command) []*pflag.Flag {
	var flags []*pflag.Flag
	cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if f.Name != "help" && f.Name != "version" {
			flags = append(flags, f)
		}
	})
	return flags
}

// helpProblems lists every command without a Short, Long or Example and
// every flag whose usage does not say what it does, its values, its
// default and when to use it. A flag whose default is not its type's zero
// value states it through the "(default ...)" pflag prints after the
// usage.
func helpProblems(root *cobra.Command) []string {
	var problems []string
	for _, cmd := range commands(root) {
		path := cmd.CommandPath()
		for field, text := range map[string]string{"Short": cmd.Short, "Long": cmd.Long, "Example": cmd.Example} {
			if strings.TrimSpace(text) == "" {
				problems = append(problems, fmt.Sprintf("%s has no %s", path, field))
			}
		}
		for _, f := range ownFlags(cmd) {
			problems = append(problems, flagProblems(path, f)...)
		}
	}
	return problems
}

func flagProblems(path string, f *pflag.Flag) []string {
	name := path + " --" + f.Name
	usage := f.Usage
	if strings.TrimSpace(usage) == "" {
		return []string{name + " has no usage"}
	}
	var problems []string
	what, _, _ := strings.Cut(usage, "\n")
	if strings.HasPrefix(what, "Values:") || strings.TrimSpace(what) == "" {
		problems = append(problems, name+" does not say what it does on its first line")
	}
	for _, label := range []string{"Values:", "When:"} {
		if !strings.Contains(usage, "\n"+label+" ") {
			problems = append(problems, name+" has no "+label+" line")
		}
	}
	set := pflag.NewFlagSet(path, pflag.ContinueOnError)
	set.AddFlag(f)
	if !strings.Contains(usage, "\nDefault: ") && !strings.Contains(set.FlagUsages(), "(default ") {
		problems = append(problems, name+" states no default")
	}
	for _, value := range enumerated[f.Name] {
		if !regexp.MustCompile(`\b` + regexp.QuoteMeta(value) + `\b`).MatchString(usage) {
			problems = append(problems, name+" does not describe the value "+value)
		}
	}
	return problems
}

// documentedCommand is a heading of the design document that names one
// command: ### `infraweave-lab tunnel url`.
var documentedCommand = regexp.MustCompile("(?m)^#{2,4} `(infraweave-lab[a-z -]*)`$")

// documentProblems lists every command the document does not describe,
// every command it describes that the tree lacks, and every flag a
// command's section does not name.
func documentProblems(root *cobra.Command, document string) []string {
	headings := documentedCommand.FindAllStringSubmatchIndex(document, -1)
	sections := map[string]string{}
	for i, h := range headings {
		end := len(document)
		if i+1 < len(headings) {
			end = headings[i+1][0]
		}
		sections[document[h[2]:h[3]]] = document[h[1]:end]
	}
	var problems []string
	tree := map[string]bool{}
	for _, cmd := range commands(root) {
		path := cmd.CommandPath()
		tree[path] = true
		section, ok := sections[path]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s has no heading in %s", path, designDocument))
			continue
		}
		for _, f := range ownFlags(cmd) {
			if !strings.Contains(section, "`--"+f.Name) {
				problems = append(problems, fmt.Sprintf("%s's section in %s does not name --%s", path, designDocument, f.Name))
			}
		}
	}
	for path := range sections {
		if !tree[path] {
			problems = append(problems, fmt.Sprintf("%s documents %s, which is no command", designDocument, path))
		}
	}
	for _, path := range missingCommands(document) {
		if tree[path] {
			problems = append(problems, fmt.Sprintf("%s lists %s as a command that does not exist, but the tree has it", designDocument, path))
		}
	}
	slices.Sort(problems)
	return problems
}

// missingCommandsTable is the "Commands that do not exist" section of the
// design document, up to the next heading.
var missingCommandsTable = regexp.MustCompile("(?s)\n### Commands that do not exist\n(.*?)(?:\n#{1,3} |\\z)")

// missingCommandPath is one command named in a table row's first cell.
var missingCommandPath = regexp.MustCompile("`(infraweave-lab[a-z -]*)`")

// missingCommands is every command path in the first cell of a row of the
// "Commands that do not exist" table. A document without the table names
// none.
func missingCommands(document string) []string {
	table := missingCommandsTable.FindStringSubmatch("\n" + document)
	if table == nil {
		return nil
	}
	var paths []string
	for _, row := range strings.Split(table[1], "\n") {
		if !strings.HasPrefix(row, "|") {
			continue
		}
		cell, _, _ := strings.Cut(strings.TrimPrefix(row, "|"), "|")
		for _, m := range missingCommandPath.FindAllStringSubmatch(cell, -1) {
			paths = append(paths, m[1])
		}
	}
	return paths
}

// --help is the tool's manual: every command explains itself and shows an
// example, and every flag says what it does, its values, its default and
// when to use it.
func TestUnitHelpDescribesEveryCommandAndFlag(t *testing.T) {
	for _, problem := range helpProblems(NewRoot()) {
		t.Error(problem)
	}
}

// The design document describes exactly the commands of the tree, and
// each command's section names its flags.
func TestUnitDesignDocumentDescribesEveryCommand(t *testing.T) {
	raw, err := repofiles.Read(t, designDocument)
	if err != nil {
		t.Fatal(err)
	}
	// A Windows checkout ends the document's lines with CRLF, and the
	// heading pattern ends at a bare newline.
	document := strings.ReplaceAll(string(raw), "\r\n", "\n")
	for _, problem := range documentProblems(NewRoot(), document) {
		t.Error(problem)
	}
}

// The checks fail on what they guard against: a blank usage, a usage that
// names no values or default, a missing Long or Example, an undocumented
// command or flag and a documented command the tree lacks.
func TestUnitHelpChecksRefuseIncompleteHelp(t *testing.T) {
	root := NewRoot()
	tls, _, err := root.Find([]string{"tls", "issue"})
	if err != nil {
		t.Fatal(err)
	}
	tls.Long = ""
	tls.Flags().Lookup("directory").Usage = ""
	hash, _, err := root.Find([]string{"password", "hash"})
	if err != nil {
		t.Fatal(err)
	}
	hash.Example = ""
	hash.Flags().Lookup("scheme").Usage = "Hash scheme.\nValues: pbkdf2.\nWhen: always."
	matrix, _, err := root.Find([]string{"matrix", "parallel-job-partitions"})
	if err != nil {
		t.Fatal(err)
	}
	matrix.Flags().Lookup("fips").Usage = "Values: true or false."
	got := helpProblems(root)
	for _, want := range []string{
		"infraweave-lab tls issue has no Long",
		"infraweave-lab tls issue --directory has no usage",
		"infraweave-lab password hash has no Example",
		"infraweave-lab password hash --scheme states no default",
		"infraweave-lab password hash --scheme does not describe the value bcrypt",
		"infraweave-lab matrix parallel-job-partitions --fips does not say what it does on its first line",
		"infraweave-lab matrix parallel-job-partitions --fips has no When: line",
		"infraweave-lab matrix parallel-job-partitions --fips states no default",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("helpProblems lacks %q: %q", want, got)
		}
	}

	document := "## `infraweave-lab`\n`--config`\n### `infraweave-lab tls`\n### `infraweave-lab onboard`\n"
	got = documentProblems(root, document)
	for _, want := range []string{
		"infraweave-lab tls issue has no heading in " + designDocument,
		designDocument + " documents infraweave-lab onboard, which is no command",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("documentProblems lacks %q: %q", want, got)
		}
	}
	document = "## `infraweave-lab`\n### `infraweave-lab tls issue`\nIt writes a fixture.\n"
	if got := documentProblems(root, document); !slices.Contains(got, "infraweave-lab tls issue's section in "+designDocument+" does not name --directory") {
		t.Errorf("documentProblems lacks the undocumented flag: %q", got)
	}

	document = "### Commands that do not exist\n\n| Command | Why |\n|---|---|\n| `infraweave-lab onboard`, `infraweave-lab tls issue` | a reason |\n"
	listed := designDocument + " lists infraweave-lab tls issue as a command that does not exist, but the tree has it"
	got = documentProblems(root, document)
	if !slices.Contains(got, listed) {
		t.Errorf("documentProblems lacks the missing-commands row that names a command of the tree: %q", got)
	}
	if slices.Contains(got, strings.Replace(listed, "tls issue", "onboard", 1)) {
		t.Errorf("documentProblems refuses a missing-commands row that names no command of the tree: %q", got)
	}
	if got := documentProblems(root, "### Commands that do not exist\n"); slices.Contains(got, listed) {
		t.Errorf("documentProblems refuses an empty missing-commands table: %q", got)
	}
}

// settingKeys are the keys of every setting t declares, through its
// mapstructure tags: a struct field is a section whose own fields are its
// keys, so Maps' MaxAge is maps.max-age.
func settingKeys(t reflect.Type, prefix string) []string {
	var keys []string
	for f := range t.Fields() {
		name := f.Tag.Get("mapstructure")
		if name == "" {
			continue
		}
		if f.Type.Kind() == reflect.Struct {
			keys = append(keys, settingKeys(f.Type, prefix+name+".")...)
			continue
		}
		keys = append(keys, prefix+name)
	}
	return keys
}

// settingsSection is the text of the document's ## Settings section.
var settingsSection = regexp.MustCompile("(?ms)^## Settings\n(.*?)(?:^## |\\z)")

// settingsProblems lists every key of Config the design document's
// Settings section does not name in backticks.
func settingsProblems(document string) []string {
	m := settingsSection.FindStringSubmatch(document)
	if m == nil {
		return []string{designDocument + " has no ## Settings section"}
	}
	var problems []string
	for _, key := range settingKeys(reflect.TypeFor[Config](), "") {
		if !strings.Contains(m[1], "`"+key+"`") {
			problems = append(problems, fmt.Sprintf("the Settings section of %s does not name %s", designDocument, key))
		}
	}
	return problems
}

// The design document's Settings section names every key a --config file
// may hold.
func TestUnitDesignDocumentNamesEverySetting(t *testing.T) {
	raw, err := repofiles.Read(t, designDocument)
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range settingsProblems(strings.ReplaceAll(string(raw), "\r\n", "\n")) {
		t.Error(problem)
	}
}

// The settings check finds the nested keys and fails on a key the section
// lacks, even when another section names it.
func TestUnitSettingsCheckRefusesAnUndocumentedKey(t *testing.T) {
	keys := settingKeys(reflect.TypeFor[Config](), "")
	for _, want := range []string{"fips", "select-tests.maps", "run.hosting-environment", "fips-gate.everything", "maps.max-age"} {
		if !slices.Contains(keys, want) {
			t.Errorf("settingKeys lacks %q: %q", want, keys)
		}
	}
	document := "## Settings\n`fips`\n## Commands\n`select-tests.maps`\n"
	got := settingsProblems(document)
	if slices.Contains(got, "the Settings section of "+designDocument+" does not name fips") {
		t.Errorf("settingsProblems reports the named key fips: %q", got)
	}
	if !slices.Contains(got, "the Settings section of "+designDocument+" does not name select-tests.maps") {
		t.Errorf("settingsProblems lacks the key named outside the section: %q", got)
	}
	if got := settingsProblems("## Commands\n"); !slices.Equal(got, []string{designDocument + " has no ## Settings section"}) {
		t.Errorf("settingsProblems without the section = %q", got)
	}
}
