package testselection

import (
	"errors"
	"io/fs"
	"maps"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// gateTree is a tree of workflows and local actions: the gate workflow
// uses an action, which uses another, and a reusable workflow, which uses
// a third; another workflow uses an action of its own, and one action is
// used by nothing.
var gateTree = map[string]string{
	".github/workflows/gate.yml": "on: pull_request\njobs:\n" +
		"  build:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@0000000000000000000000000000000000000000\n      - uses: ./.github/actions/used\n" +
		"  called:\n    uses: ./.github/workflows/reusable.yml\n" +
		"  gate:\n    name: Quality gate\n    needs: [build, called]\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo gate\n",
	".github/workflows/reusable.yml":        "on: workflow_call\njobs:\n  call:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: ./.github/actions/called\n",
	".github/workflows/other.yml":           "on: workflow_dispatch\njobs:\n  other:\n    name: other\n    runs-on: ubuntu-latest\n    steps:\n      - uses: ./.github/actions/other-only\n",
	".github/actions/used/action.yml":       "runs:\n  using: composite\n  steps:\n    - uses: ./.github/actions/nested/\n",
	".github/actions/nested/action.yaml":    "runs:\n  using: composite\n  steps:\n    - run: echo nested\n      shell: bash\n",
	".github/actions/called/action.yml":     "runs:\n  using: composite\n  steps:\n    - run: echo called\n      shell: bash\n",
	".github/actions/other-only/action.yml": "runs:\n  using: composite\n  steps:\n    - run: echo other\n      shell: bash\n",
	".github/actions/unused/action.yml":     "runs:\n  using: composite\n  steps:\n    - run: echo unused\n      shell: bash\n",
}

// gone removes a file from gateTree in a table entry's edits.
const gone = "\x00gone"

// gateFiles is the changed paths that are the gate workflow or that it
// uses, followed through its jobs' and steps' local uses, reusable
// workflows and composite actions included. What it cannot read counts as
// used by the gate.
func TestUnitGateFilesFollowsUses(t *testing.T) {
	t.Parallel()
	all := []string{".github/workflows/gate.yml", ".github/workflows/other.yml", ".github/workflows/reusable.yml"}
	for name, c := range map[string]struct {
		changed   []string
		edits     map[string]string
		workflows []string
		want      []string
	}{
		"the gate workflow":                    {changed: []string{".github/workflows/gate.yml"}, want: []string{".github/workflows/gate.yml"}},
		"another workflow":                     {changed: []string{".github/workflows/other.yml"}},
		"a reusable workflow the gate calls":   {changed: []string{".github/workflows/reusable.yml"}, want: []string{".github/workflows/reusable.yml"}},
		"an action the gate uses":              {changed: []string{".github/actions/used/action.yml"}, want: []string{".github/actions/used/action.yml"}},
		"a file beside an action's metadata":   {changed: []string{".github/actions/used/script.sh"}, want: []string{".github/actions/used/script.sh"}},
		"an action an action uses":             {changed: []string{".github/actions/nested/action.yaml"}, want: []string{".github/actions/nested/action.yaml"}},
		"an action a reusable workflow uses":   {changed: []string{".github/actions/called/action.yml"}, want: []string{".github/actions/called/action.yml"}},
		"an action another workflow uses":      {changed: []string{".github/actions/other-only/action.yml"}},
		"an action nothing uses":               {changed: []string{".github/actions/unused/action.yml"}},
		"a path outside .github":               {changed: []string{"docs/guide.md"}},
		"a file in .github outside workflows":  {changed: []string{".github/golangci-lint-version"}},
		"a file below the workflows directory": {changed: []string{".github/workflows/notes/readme.md"}},
		"a changed workflow that does not parse": {
			changed: []string{".github/workflows/other.yml", ".github/actions/unused/action.yml"},
			edits:   map[string]string{".github/workflows/other.yml": "jobs: [\n"},
			want:    []string{".github/workflows/other.yml", ".github/actions/unused/action.yml"},
		},
		"a changed workflow that is no mapping": {
			changed: []string{".github/workflows/other.yml"},
			edits:   map[string]string{".github/workflows/other.yml": "changed\n"},
			want:    []string{".github/workflows/other.yml"},
		},
		"an unchanged workflow that does not parse": {
			changed: []string{".github/actions/unused/action.yml"},
			edits:   map[string]string{".github/workflows/other.yml": "jobs: [\n"},
			want:    []string{".github/actions/unused/action.yml"},
		},
		"no gate workflow": {
			changed:   []string{".github/workflows/other.yml", ".github/actions/unused/action.yml"},
			edits:     map[string]string{".github/workflows/gate.yml": gone},
			workflows: []string{".github/workflows/other.yml", ".github/workflows/reusable.yml"},
			want:      []string{".github/workflows/other.yml", ".github/actions/unused/action.yml"},
		},
		"a deleted gate workflow, read at the base": {
			changed:   []string{".github/workflows/gate.yml"},
			workflows: []string{".github/workflows/other.yml", ".github/workflows/reusable.yml"},
			want:      []string{".github/workflows/gate.yml"},
		},
		"a used action without metadata": {
			changed: []string{".github/actions/unused/action.yml"},
			edits:   map[string]string{".github/actions/used/action.yml": gone},
			want:    []string{".github/actions/unused/action.yml"},
		},
		"a used action whose metadata does not parse": {
			changed: []string{".github/actions/unused/action.yml"},
			edits:   map[string]string{".github/actions/used/action.yml": "runs: [\n"},
			want:    []string{".github/actions/unused/action.yml"},
		},
		"a missing reusable workflow": {
			changed:   []string{".github/actions/unused/action.yml"},
			edits:     map[string]string{".github/workflows/reusable.yml": gone},
			workflows: []string{".github/workflows/gate.yml", ".github/workflows/other.yml"},
			want:      []string{".github/actions/unused/action.yml"},
		},
		"a reusable workflow that does not parse": {
			changed: []string{".github/actions/unused/action.yml"},
			edits:   map[string]string{".github/workflows/reusable.yml": "jobs: [\n"},
			want:    []string{".github/actions/unused/action.yml"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			files := maps.Clone(gateTree)
			for p, content := range c.edits {
				if content == gone {
					delete(files, p)
				} else {
					files[p] = content
				}
			}
			read := func(p string) ([]byte, error) {
				if content, ok := files[p]; ok {
					return []byte(content), nil
				}
				return nil, fs.ErrNotExist
			}
			workflows := c.workflows
			if workflows == nil {
				workflows = all
			}
			got, err := gateFiles(read, workflows, c.changed)
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(got)
			want := slices.Sorted(slices.Values(c.want))
			if !slices.Equal(got, want) {
				t.Errorf("gate files of %v = %v; want %v", c.changed, got, want)
			}
		})
	}
}

// A workflow that cannot be read fails gateFiles, which the test selection turns
// into everything; a change outside .github reads nothing.
func TestUnitGateFilesFailsOnAnUnreadableWorkflow(t *testing.T) {
	t.Parallel()
	broken := errors.New("disk")
	read := func(p string) ([]byte, error) {
		if p == ".github/workflows/gate.yml" {
			return nil, broken
		}
		return []byte(gateTree[p]), nil
	}
	if _, err := gateFiles(read, []string{".github/workflows/gate.yml"}, []string{".github/actions/unused/action.yml"}); !errors.Is(err, broken) {
		t.Errorf("gateFiles = %v; want the read error", err)
	}
	unread := func(p string) ([]byte, error) {
		t.Errorf("read %s for a change outside .github", p)
		return nil, fs.ErrNotExist
	}
	if got, err := gateFiles(unread, []string{".github/workflows/gate.yml"}, []string{"docs/guide.md"}); err != nil || got != nil {
		t.Errorf("gateFiles = %v, %v", got, err)
	}
	failing := func(p string) ([]byte, error) {
		if p == ".github/actions/used/action.yml" {
			return nil, broken
		}
		return []byte(gateTree[p]), nil
	}
	if _, err := gateFiles(failing, []string{".github/workflows/gate.yml"}, []string{".github/actions/unused/action.yml"}); !errors.Is(err, broken) {
		t.Errorf("gateFiles = %v; want the action's read error", err)
	}
}

// In the repository, the gate workflow and the actions it uses are gate
// files, and the scheduled VCS workflow is not.
func TestUnitGateFilesOfTheRepository(t *testing.T) {
	t.Parallel()
	entries, err := fs.ReadDir(repofiles.FS(t, workflowsDir), ".")
	if err != nil {
		t.Fatal(err)
	}
	var workflows []string
	for _, e := range entries {
		if p := workflowsDir + "/" + e.Name(); isWorkflow(p) {
			workflows = append(workflows, p)
		}
	}
	read := func(p string) ([]byte, error) { return repofiles.Read(t, p) }
	changed := []string{
		".github/actions/go-cache/action.yml", ".github/actions/go-mod-download/action.yml", ".github/actions/job-timings/action.yml",
		".github/workflows/quality-gate.yml", ".github/workflows/vcs-provider-integration.yml",
	}
	got, err := gateFiles(read, workflows, changed)
	if err != nil {
		t.Fatal(err)
	}
	if want := changed[:4]; !slices.Equal(got, want) {
		t.Errorf("gate files = %v; want %v", got, want)
	}
}
