package pythonallowlist

import (
	"bytes"
	"path"
	"regexp"
	"strings"
)

// File is one tracked file: its path from the repository root, with
// forward slashes, and its content.
type File struct {
	Path    string
	Content []byte
}

// Entry allows Python at a path: one file, or with a trailing slash every
// file below a directory. Lines, when set, narrows an invocation entry to
// the lines containing it. Reason says why in the present tense; Until,
// when set, says what makes the entry removable.
type Entry struct {
	Path   string
	Lines  string
	Reason string
	Until  string
}

// Allowlist is where Python may appear.
type Allowlist struct {
	Files       []Entry // Python source and requirements files
	Invocations []Entry // lines that start Python or pip
}

// Violation is one place Python appears outside the allowlist.
type Violation struct {
	Path string
	Line int    // 0 for a file-name violation
	Text string // the offending line, or the rule for a file name
}

// maxScanned bounds the files whose lines are scanned: the larger tracked
// files are generated code and recorded API documents, which start nothing.
const maxScanned = 1 << 20

// The file-name rules, as a Violation's Text gives them.
const (
	ruleSource       = "Python source file"
	ruleRequirements = "pip requirements file"
)

// invocations match a line that starts Python or pip, installs a Python
// toolchain in CI, or has Dependabot keep pip pins. The word boundaries keep
// prose such as "Python allowlist", "pipeline install" or "pip installer"
// from matching.
var invocations = []*regexp.Regexp{
	regexp.MustCompile(`\bpython3\b`),
	regexp.MustCompile(`\bpython -m\b`),
	regexp.MustCompile(`\bpip3? (install|download)\b`),
	regexp.MustCompile(`\bpip-compile\b`),
	regexp.MustCompile(`actions/setup-python`),
	regexp.MustCompile(`package-ecosystem: "?pip"?`),
}

// fileRule returns the file-name rule p breaks, or "".
func fileRule(p string) string {
	base := path.Base(p)
	switch {
	case strings.HasSuffix(base, ".py"):
		return ruleSource
	case strings.HasPrefix(base, "requirements") &&
		(strings.HasSuffix(base, ".txt") || strings.HasSuffix(base, ".in")):
		return ruleRequirements
	}
	return ""
}

func (e Entry) covers(p string) bool {
	return p == e.Path || strings.HasSuffix(e.Path, "/") && strings.HasPrefix(p, e.Path)
}

// cover marks each entry of entries that covers p and, for an entry with
// Lines, whose Lines line contains; it reports whether any did.
func cover(entries []Entry, used []bool, p, line string) bool {
	covered := false
	for i, e := range entries {
		if e.covers(p) && (e.Lines == "" || strings.Contains(line, e.Lines)) {
			used[i] = true
			covered = true
		}
	}
	return covered
}

func scanned(content []byte) bool {
	return len(content) <= maxScanned && bytes.IndexByte(content, 0) < 0
}

func invokes(line string) bool {
	for _, re := range invocations {
		if re.MatchString(line) {
			return true
		}
	}
	return false
}

// Scan returns what breaks the allowlist, and the entries that allow
// nothing. A Python source or requirements file that a Files entry allows
// is not scanned for invocations: its own lines are Python or pip input.
// Every other file of at most 1 MiB that holds no NUL byte is.
func Scan(files []File, allow Allowlist) (violations []Violation, unused []Entry) {
	usedFiles := make([]bool, len(allow.Files))
	usedInvocations := make([]bool, len(allow.Invocations))
	for _, f := range files {
		if rule := fileRule(f.Path); rule != "" {
			if !cover(allow.Files, usedFiles, f.Path, "") {
				violations = append(violations, Violation{Path: f.Path, Text: rule})
			}
			continue
		}
		if !scanned(f.Content) {
			continue
		}
		for i, line := range strings.Split(string(f.Content), "\n") {
			if !invokes(line) {
				continue
			}
			if !cover(allow.Invocations, usedInvocations, f.Path, line) {
				violations = append(violations, Violation{Path: f.Path, Line: i + 1, Text: strings.TrimSpace(line)})
			}
		}
	}
	for i, e := range allow.Files {
		if !usedFiles[i] {
			unused = append(unused, e)
		}
	}
	for i, e := range allow.Invocations {
		if !usedInvocations[i] {
			unused = append(unused, e)
		}
	}
	return violations, unused
}

// Default is the repository's allowlist.
func Default() Allowlist {
	return Allowlist{
		Files: []Entry{
			{
				Path:   "deploy/images/runner-ansible/",
				Reason: "the Ansible runner image's callback plugin is Python because Ansible loads it; its lock files pin ansible-core's wheels",
			},
			{
				Path:   "deploy/images/tests/pulumi.py",
				Reason: "the Pulumi runner image's contract runs a Python program to prove Pulumi's Python runtime",
			},
		},
		Invocations: []Entry{
			{
				Path:   "deploy/images/runner-ansible/",
				Reason: "the image installs ansible-core into a virtual environment",
			},
			{
				Path:   "deploy/images/runner-pulumi/Dockerfile",
				Reason: "the image ships Python and pip for Pulumi programs written in Python",
			},
			{
				Path:   "deploy/images/tests/pulumi.sh",
				Reason: "the contract installs the Pulumi SDK inside the image to run pulumi.py",
			},
			{
				Path:   "test/fixtures/vendor-documents/ansible/",
				Reason: "recorded Ansible inventories name the interpreter Ansible used",
			},
			{
				Path:   "docs/research/",
				Reason: "research notes quote other products' commands",
			},
			{
				Path:   "docs/diagrams/test/image-build.drawio",
				Lines:  "pip install scim2-cli",
				Reason: "the image build diagram names the pip install that a digest-pinned scim2-cli container replaces",
			},
			{
				Path:   "docs/diagrams/test/image-build.drawio.svg",
				Lines:  "pip install scim2-cli",
				Reason: "the image build diagram's export carries the same tile as its source",
			},
			{
				Path:   "internal/devtools/image/runnerimage/ansiblelock.go",
				Reason: "the Ansible lock is resolved by pip on the image's own Alpine Python, inside a container",
			},
			{
				Path:   "internal/devtools/pythonallowlist/",
				Reason: "the guard's own patterns and test data",
			},
		},
	}
}
