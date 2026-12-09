package plan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// flags reads the settings straight from the flags, as infraweave-lab's
// loader does without an environment or a file.
func flags(cmd *cobra.Command) (Settings, error) {
	var s Settings
	s.Base, _ = cmd.Flags().GetString("base")
	s.Head, _ = cmd.Flags().GetString("head")
	s.Maps, _ = cmd.Flags().GetString("maps")
	s.Format, _ = cmd.Flags().GetString("format")
	s.Measure.Commits, _ = cmd.Flags().GetInt("commits")
	return s, nil
}

func runPlan(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := NewCommand(flags, planner(t, dir))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

// --explain names the chain from a selected feature, capability profile, image or the
// FIPS shards to the changed file, and every entry a changed path
// selected.
func TestUnitPlanExplain(t *testing.T) {
	dir, base := fixtureRepo(t)
	edit(t, dir, "internal/base/base.go")
	edit(t, dir, "docs/diagrams/flow.drawio.svg")
	edit(t, dir, "internal/seal/seal.go")
	write(t, dir, "NOTES.md", "notes\n")
	write(t, dir, "docs/runbooks/restore.md", "steps\n")
	maps := fixtureMaps(t)
	for target, want := range map[string]string{
		"docs/runbooks/restore.md": "feature features/stacks/create.feature\n" +
			"  changed docs/runbooks/restore.md, which a confirmed selection miss joined to its entry (recorded)\n",
		"fips":                  "fips shards\n  changed internal/seal/seal.go, whose package imports crypto/hmac, crypto/sha256\n",
		"internal/seal/seal.go": "fips shards\n",
		"NOTES.md": "feature features/kube/pods.feature\n" +
			"  the features' test binary lists the root, where NOTES.md is added or deleted (recorded)\n",
		"test/acceptance/features/policies/check.feature": "feature features/policies/check.feature\n" +
			"  uses step package example.com/fixture/test/acceptance/steps/policies, which links example.com/fixture/internal/base\n",
		"local-machine/policy-workflows": "capability-profile local-machine/policy-workflows\n  runs selected feature features/policies/check.feature\n" +
			"      uses step package example.com/fixture/test/acceptance/steps/policies, which links example.com/fixture/internal/base\n" +
			"        example.com/fixture/test/acceptance/steps/policies imports example.com/fixture/internal/store\n",
		"server-image":    "image server-image\n  the server binary links example.com/fixture/internal/base\n",
		"docs/diagrams/":  "go tests\n",
		"tests":           "  package example.com/fixture/internal/docscheck reads docs/diagrams/flow.drawio.svg (recorded)\n",
		"lint":            "go lint\n  changed internal/base/base.go\n",
		"internal/lonely": "internal/lonely: not selected\n",
	} {
		out, err := runPlan(t, dir, "--base", base, "--maps", maps, "--explain", target)
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("--explain %s (%v):\n%s\nwant:\n%s", target, err, out, want)
		}
	}
}

func TestUnitPlanCommand(t *testing.T) {
	dir, base := fixtureRepo(t)
	edit(t, dir, "internal/leaf/leaf.go")
	maps := fixtureMaps(t)
	out, err := runPlan(t, dir, "--base", base, "--maps", maps)
	var p Plan
	if err != nil || json.Unmarshal([]byte(out), &p) != nil || len(p.Images.Entries) != 1 || p.FIPS.Selected {
		t.Errorf("plan (%v):\n%s", err, out)
	}
	if out, err := runPlan(t, dir, "--base", base, "--maps", maps, "--explain", "fips"); err != nil || out != "fips: not selected\n" {
		t.Errorf("--explain fips without FIPS (%v): %q", err, out)
	}
	out, err = runPlan(t, dir, "--base", base, "--maps", maps, "--format", "text")
	if err != nil || !strings.HasPrefix(out, "base: "+base+"\nhead: worktree\n") {
		t.Errorf("plan --format text (%v):\n%s", err, out)
	}
	if _, err := runPlan(t, dir, "--format", "yaml"); !errors.Is(err, ErrFormat) {
		t.Errorf("--format yaml: %v", err)
	}
	if _, err := runPlan(t, t.TempDir(), "--base", base); err == nil {
		t.Error("a plan outside a repository passed")
	}
	cmd := NewCommand(func(*cobra.Command) (Settings, error) { return Settings{}, errors.New("settings") }, planner(t, dir))
	cmd.SetArgs(nil)
	cmd.SetOut(&bytes.Buffer{})
	if err := cmd.Execute(); err == nil || err.Error() != "settings" {
		t.Errorf("a settings error: %v", err)
	}
	for _, name := range []string{"base", "head", "maps", "format"} {
		if got := cmd.Flags().Lookup(name).Annotations[SettingKey]; len(got) != 1 || got[0] != "plan."+name {
			t.Errorf("--%s binds %v", name, got)
		}
	}
	if cmd.Flags().Lookup("explain").Annotations != nil {
		t.Error("--explain is no setting")
	}
}

func TestUnitDefaultRunsGitGoAndGH(t *testing.T) {
	d := Default()
	if d.Git == nil || d.Go == nil || d.GH == nil || d.GH(".") == nil || d.Catalog == nil || d.Dir != "." {
		t.Errorf("Default() = %+v", d)
	}
	if c, err := d.Catalog(); err != nil || len(c.Definitions()) == 0 {
		t.Errorf("the embedded suites: %v", err)
	}
}
