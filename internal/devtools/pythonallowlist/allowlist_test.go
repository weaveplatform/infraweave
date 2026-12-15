package pythonallowlist

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

// tracked returns the files git tracks under root, and every directory
// above one, or nil sets when root is no git checkout: then every walked
// file counts.
func tracked(t *testing.T, root string) (files, dirs map[string]bool) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		return nil, nil
	}
	out, err := exec.CommandContext(t.Context(), "git", "-C", root, "ls-files", "-z").Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	files, dirs = map[string]bool{}, map[string]bool{}
	for p := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		files[p] = true
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	return files, dirs
}

// repositoryFiles reads every tracked regular file through repofiles, so
// that Go's test cache and the selection maps see each listing and file the
// guard depends on. Untracked directories are not entered.
func repositoryFiles(t *testing.T) []File {
	t.Helper()
	trackedFiles, trackedDirs := tracked(t, repofiles.Root(t))
	var files []File
	err := repofiles.Walk(t, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && (d.Name() == ".git" || trackedDirs != nil && !trackedDirs[p]) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || trackedFiles != nil && !trackedFiles[p] {
			return nil
		}
		content, err := repofiles.Read(t, p)
		if err != nil {
			return err
		}
		files = append(files, File{Path: p, Content: content})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// shown keeps a violation's line readable: a diagram export is one line of
// a hundred kilobytes.
func shown(text string) string {
	const limit = 200
	if r := []rune(text); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return text
}

func TestUnitTheRepositoryKeepsThePythonAllowlist(t *testing.T) {
	files := repositoryFiles(t)
	if len(files) == 0 {
		t.Fatal("read no files from the repository")
	}
	violations, unused := Scan(files, Default())
	for _, v := range violations {
		t.Errorf("%s:%d: %s", v.Path, v.Line, shown(v.Text))
	}
	for _, e := range unused {
		t.Errorf("allowlist entry %s allows nothing; delete it", e.Path)
	}
}

func TestUnitScanFlagsPythonSourceAndRequirementsFiles(t *testing.T) {
	files := []File{
		{Path: "a/b.py"},
		{Path: "requirements.txt"},
		{Path: "x/requirements-dev.in"},
		{Path: "a/requirements.md"},
		{Path: "a/py.go"},
		{Path: "a/requirements.lock"},
	}
	violations, _ := Scan(files, Allowlist{})
	want := []Violation{
		{Path: "a/b.py", Text: ruleSource},
		{Path: "requirements.txt", Text: ruleRequirements},
		{Path: "x/requirements-dev.in", Text: ruleRequirements},
	}
	if !slices.Equal(violations, want) {
		t.Errorf("violations %+v; want %+v", violations, want)
	}
}

func TestUnitScanFlagsEachInvocation(t *testing.T) {
	for _, tc := range []struct {
		line  string
		flags bool
	}{
		{"RUN python3 -m venv /opt/venv", true},
		{"python -m spaceforge run", true},
		{"pip install -r requirements.txt", true},
		{"pip3 install ansible-core", true},
		{"/tmp/lock/bin/pip download ansible-core", true},
		{"pip-compile --generate-hashes", true},
		{"- uses: actions/setup-python@v6", true},
		{`  - package-ecosystem: "pip"`, true},
		{"  - package-ecosystem: pip", true},
		{"Python allowlist", false},
		{"python", false},
		{"pipeline install", false},
		{"pip installer", false},
		{"python3x", false},
		{`  - package-ecosystem: "gomod"`, false},
	} {
		t.Run(tc.line, func(t *testing.T) {
			violations, _ := Scan([]File{{Path: "x/run.sh", Content: []byte("set -eu\n" + tc.line + "\n")}}, Allowlist{})
			if !tc.flags {
				if len(violations) != 0 {
					t.Errorf("violations %+v; want none", violations)
				}
				return
			}
			want := []Violation{{Path: "x/run.sh", Line: 2, Text: strings.TrimSpace(tc.line)}}
			if !slices.Equal(violations, want) {
				t.Errorf("violations %+v; want %+v", violations, want)
			}
		})
	}
}

func TestUnitScanAllowsAFileADirectoryAndNarrowedLines(t *testing.T) {
	allow := Allowlist{
		Files: []Entry{
			{Path: "images/ansible/", Reason: "r"},
			{Path: "images/tests/program.py", Reason: "r"},
		},
		Invocations: []Entry{
			{Path: "images/ansible/", Reason: "r"},
			{Path: "images/pulumi/Dockerfile", Reason: "r"},
			{Path: "docs/diagram.svg", Lines: "pip install tool", Reason: "r"},
		},
	}
	files := []File{
		{Path: "images/ansible/plugins/callback.py", Content: []byte("import json\npython3\n")},
		{Path: "images/ansible/Dockerfile", Content: []byte("RUN python3 -m venv /opt/venv\n")},
		{Path: "images/tests/program.py", Content: []byte("print(1)\n")},
		{Path: "images/tests/other.py"},
		{Path: "images/ansiblex/Dockerfile", Content: []byte("RUN python3 -m venv /opt/venv\n")},
		{Path: "images/pulumi/Dockerfile", Content: []byte("RUN apk add python3\n")},
		{Path: "images/pulumi/Dockerfile.extra", Content: []byte("RUN apk add python3\n")},
		{Path: "docs/diagram.svg", Content: []byte("<text>pip install tool → container</text>\r\n<text>pip install other</text>\r\n")},
	}
	violations, unused := Scan(files, allow)
	want := []Violation{
		{Path: "images/tests/other.py", Text: ruleSource},
		{Path: "images/ansiblex/Dockerfile", Line: 1, Text: "RUN python3 -m venv /opt/venv"},
		{Path: "images/pulumi/Dockerfile.extra", Line: 1, Text: "RUN apk add python3"},
		{Path: "docs/diagram.svg", Line: 2, Text: "<text>pip install other</text>"},
	}
	if !slices.Equal(violations, want) {
		t.Errorf("violations %+v; want %+v", violations, want)
	}
	if len(unused) != 0 {
		t.Errorf("unused %+v; want none", unused)
	}
}

func TestUnitScanReportsEntriesThatAllowNothing(t *testing.T) {
	allow := Allowlist{
		Files: []Entry{
			{Path: "images/ansible/", Reason: "used"},
			{Path: "tools/gone/", Reason: "allows no file"},
			{Path: "images/ansible/Dockerfile", Reason: "names a file that is no Python source"},
		},
		Invocations: []Entry{
			{Path: "images/ansible/Dockerfile", Reason: "used"},
			{Path: "ci/workflow.yml", Reason: "matches no line"},
			{Path: "images/ansible/Dockerfile", Lines: "pip-compile", Reason: "its lines match nothing"},
			{Path: "images/ansible/plugin.py", Reason: "its file is allowed, so its lines are not scanned"},
		},
	}
	files := []File{
		{Path: "images/ansible/plugin.py", Content: []byte("python3\n")},
		{Path: "images/ansible/Dockerfile", Content: []byte("RUN python3 -m venv /opt/venv\n")},
		{Path: "ci/workflow.yml", Content: []byte("run: go test ./...\n")},
	}
	violations, unused := Scan(files, allow)
	if len(violations) != 0 {
		t.Errorf("violations %+v; want none", violations)
	}
	want := []Entry{allow.Files[1], allow.Files[2], allow.Invocations[1], allow.Invocations[2], allow.Invocations[3]}
	if !slices.Equal(unused, want) {
		t.Errorf("unused %+v; want %+v", unused, want)
	}
}

func TestUnitScanSkipsBinaryAndLargeFiles(t *testing.T) {
	line := []byte("RUN python3 -m venv /opt/venv\n")
	large := bytes.Repeat([]byte("x"), maxScanned+1-len(line))
	large = append(large, line...)
	atLimit := append(bytes.Repeat([]byte("x"), maxScanned-len(line)-1), '\n')
	atLimit = append(atLimit, line...)
	files := []File{
		{Path: "bin/tool", Content: append([]byte("\x00ELF\n"), line...)},
		{Path: "gen/large.go", Content: large},
		{Path: "gen/limit.go", Content: atLimit},
	}
	violations, _ := Scan(files, Allowlist{})
	want := []Violation{{Path: "gen/limit.go", Line: 2, Text: "RUN python3 -m venv /opt/venv"}}
	if !slices.Equal(violations, want) {
		t.Errorf("violations %+v; want %+v", violations, want)
	}
}

func TestUnitDefaultEntriesEachHaveAReason(t *testing.T) {
	allow := Default()
	for kind, entries := range map[string][]Entry{"Files": allow.Files, "Invocations": allow.Invocations} {
		seen := map[string]bool{}
		for _, e := range entries {
			name := fmt.Sprintf("%s entry %s", kind, e.Path)
			if e.Path == "" || strings.HasPrefix(e.Path, "/") || strings.Contains(e.Path, `\`) {
				t.Errorf("%s: path is not slash-separated from the repository root", name)
			}
			if strings.TrimSpace(e.Reason) == "" {
				t.Errorf("%s has no reason", name)
			}
			if key := e.Path + "\x00" + e.Lines; seen[key] {
				t.Errorf("%s is listed twice", name)
			} else {
				seen[key] = true
			}
		}
	}
}
