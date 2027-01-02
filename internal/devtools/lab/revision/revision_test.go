package revision_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/revision"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

var source = revision.Source{Head: "head", Base: "base", Checkout: "merge", Tree: "tree", Run: "42", Attempt: 2}

var env = map[string]string{"PR_HEAD": "head", "PR_BASE": "base", "GITHUB_RUN_ID": "42", "GITHUB_RUN_ATTEMPT": "2"}

func git(args ...string) (string, error) {
	return map[string]string{"HEAD": "merge\n", "HEAD^{tree}": "tree\n"}[args[len(args)-1]], nil
}

func TestUnitIdentityNamesTheTestedSourceAndRun(t *testing.T) {
	if s, err := revision.Identity(func(k string) string { return env[k] }, git); err != nil || s != source {
		t.Fatalf("Identity = %+v, %v", s, err)
	}
	for _, unset := range []string{"PR_HEAD", "GITHUB_RUN_ID", "GITHUB_RUN_ATTEMPT"} {
		if _, err := revision.Identity(func(k string) string {
			if k == unset {
				return ""
			}
			return env[k]
		}, git); !errors.Is(err, revision.ErrRevision) {
			t.Errorf("without %s: %v", unset, err)
		}
	}
	errGit := errors.New("not a repository")
	if _, err := revision.Identity(func(k string) string { return env[k] }, func(...string) (string, error) { return "", errGit }); !errors.Is(err, errGit) {
		t.Errorf("git failing: %v", err)
	}
}

// record runs revision with args, its flags read as the settings, in a run
// whose identity is env's with overrides.
func record(t *testing.T, overrides map[string]string, args ...string) (string, error) {
	t.Helper()
	load := func(cmd *cobra.Command) (revision.Settings, error) {
		var s revision.Settings
		if f := cmd.Flags().Lookup("directory"); f != nil {
			s.Directory = f.Value.String()
		}
		return s, nil
	}
	cmd := revision.NewCommand(load, revision.Tools{
		Getenv: func(k string) string {
			if v, ok := overrides[k]; ok {
				return v
			}
			return env[k]
		},
		Git: func(_ context.Context, args ...string) (string, error) { return git(args...) },
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestUnitRecordWritesTheRevisionTheJobTested(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "validation")
	if _, err := record(t, nil, "record", "--directory", dir); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, filepath.Join(dir, revision.File))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"head\": \"head\",\n  \"base\": \"base\",\n  \"checkout\": \"merge\",\n  \"tree\": \"tree\",\n  \"run\": \"42\",\n  \"attempt\": 2\n}\n"
	if string(raw) != want {
		t.Errorf("revision.json =\n%s\nwant\n%s", raw, want)
	}
	var s revision.Source
	if err := json.Unmarshal(raw, &s); err != nil || s != source {
		t.Errorf("revision %+v: %v", s, err)
	}
	scheduled := filepath.Join(t.TempDir(), "validation")
	if _, err := record(t, map[string]string{"PR_BASE": ""}, "record", "--directory", scheduled); err != nil {
		t.Errorf("a run of no pull request: %v", err)
	}
}

func TestUnitRecordRefusesARevisionItCannotNameOrWrite(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	occupied := t.TempDir()
	if err := os.Mkdir(filepath.Join(occupied, revision.File), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		overrides map[string]string
		args      []string
	}{
		"no directory":             {nil, []string{"record"}},
		"no head":                  {map[string]string{"PR_HEAD": ""}, []string{"record", "--directory", t.TempDir()}},
		"a directory below file":   {nil, []string{"record", "--directory", filepath.Join(file, "below")}},
		"a file in the way":        {nil, []string{"record", "--directory", file}},
		"a directory in its place": {nil, []string{"record", "--directory", occupied}},
	} {
		if _, err := record(t, tc.overrides, tc.args...); !errors.Is(err, revision.ErrRevision) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitRecordFailsWhenItsSettingsDoNotLoad(t *testing.T) {
	errSettings := errors.New("a key that names no setting")
	cmd := revision.NewCommand(func(*cobra.Command) (revision.Settings, error) { return revision.Settings{}, errSettings }, revision.Tools{})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"record", "--directory", t.TempDir()})
	if err := cmd.Execute(); !errors.Is(err, errSettings) {
		t.Errorf("record = %v", err)
	}
}

func TestUnitRevisionAloneShowsItsHelp(t *testing.T) {
	if out, err := record(t, nil); err != nil || !strings.Contains(out, "record") {
		t.Errorf("revision = %q, %v", out, err)
	}
}
