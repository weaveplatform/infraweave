package testselection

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
	s.HeadRef, _ = cmd.Flags().GetString("head-ref")
	return s, nil
}

func runSelection(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := NewCommand(flags, selector(t, dir))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

// --explain names the chain from a selected parallel job partition,
// capability profile, image or the FIPS shards to the changed file, and
// every entry a changed path, a feature file included, selected.
func TestUnitSelectionExplain(t *testing.T) {
	t.Parallel()
	dir, base := fixtureRepo(t)
	edit(t, dir, "internal/base/base.go")
	edit(t, dir, "docs/diagrams/flow.drawio.svg")
	edit(t, dir, "internal/seal/seal.go")
	edit(t, dir, "test/acceptance/features/kube/pods.feature")
	write(t, dir, "NOTES.md", "notes\n")
	maps := fixtureMaps(t)
	for target, want := range map[string]string{
		"fips":                  "fips shards\n  changed internal/seal/seal.go, whose package imports crypto/hmac, crypto/sha256\n",
		"internal/seal/seal.go": "fips shards\n",
		"NOTES.md":              "  the features' test binary lists the root, where NOTES.md is added or deleted (recorded)\n",
		"test/acceptance/features/kube/pods.feature": "  runs a gherkin feature scenario of changed test/acceptance/features/kube/pods.feature\n",
		"local-machine/product-feature-acceptance": "capability-profile local-machine/product-feature-acceptance\n" +
			"  the features' test binary links example.com/fixture/internal/base\n",
		"server":          "image server\n  the image's binary links example.com/fixture/internal/base\n",
		"docs/diagrams/":  "go tests\n",
		"tests":           "  package example.com/fixture/internal/docscheck reads docs/diagrams/flow.drawio.svg (recorded)\n",
		"lint":            "go lint\n  changed internal/base/base.go\n",
		"internal/lonely": "internal/lonely: not selected\n",
	} {
		out, err := runSelection(t, dir, "--base", base, "--maps", maps, "--explain", target)
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("--explain %s (%v):\n%s\nwant:\n%s", target, err, out, want)
		}
	}
}

// --explain <parallel job partition> prints why it runs, down to the
// changed file, and a capability profile placed in the
// parallel job partitions continues into each selected one's chain.
func TestUnitSelectionExplainsAParallelJobPartition(t *testing.T) {
	t.Parallel()
	dir, base := fixtureRepo(t)
	edit(t, dir, "internal/mid/mid.go")
	edit(t, dir, "test/acceptance/features/policies/check.feature")
	maps := fixtureMaps(t)
	for target, want := range map[string]string{
		"core": "parallel-job-partition core\n" +
			"  changed test/acceptance/features/policies/check.feature, which places a gherkin feature scenario here\n" +
			"  the shipped binary example.com/fixture/cmd/infraweave links example.com/fixture/internal/mid\n" +
			"    example.com/fixture/cmd/infraweave imports example.com/fixture/internal/top\n" +
			"    example.com/fixture/internal/top imports example.com/fixture/internal/mid\n" +
			"    changed internal/mid/mid.go\n",
		"terraform": "parallel-job-partition terraform\n" +
			"  the shipped binary example.com/fixture/cmd/infraweave links example.com/fixture/internal/mid\n",
		"local-machine/product-feature-acceptance": "  runs selected parallel job partition terraform\n" +
			"      the shipped binary example.com/fixture/cmd/infraweave links example.com/fixture/internal/mid\n",
		"test/acceptance/features/policies/check.feature": "parallel-job-partition core\n" +
			"  changed test/acceptance/features/policies/check.feature, which places a gherkin feature scenario here\n",
	} {
		out, err := runSelection(t, dir, "--base", base, "--maps", maps, "--explain", target)
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("--explain %s (%v):\n%s\nwant:\n%s", target, err, out, want)
		}
	}
	if out, _ := runSelection(
		t,
		dir,
		"--base",
		base,
		"--maps",
		maps,
		"--explain",
		"test/acceptance/features/policies/check.feature",
	); strings.Contains(
		out,
		"parallel-job-partition terraform",
	) {
		t.Errorf("a feature file placed only in core explains terraform:\n%s", out)
	}
}

func TestUnitSelectionCommand(t *testing.T) {
	t.Parallel()
	dir, base := fixtureRepo(t)
	edit(t, dir, "internal/leaf/leaf.go")
	maps := fixtureMaps(t)
	out, err := runSelection(t, dir, "--base", base, "--maps", maps)
	var p Selection
	if err != nil || json.Unmarshal([]byte(out), &p) != nil || len(p.Images.Entries) != 2 || p.FIPS.Selected {
		t.Errorf("test selection (%v):\n%s", err, out)
	}
	if out, err := runSelection(t, dir, "--base", base, "--maps", maps, "--explain", "fips"); err != nil || out != "fips: not selected\n" {
		t.Errorf("--explain fips without FIPS (%v): %q", err, out)
	}
	out, err = runSelection(t, dir, "--base", base, "--maps", maps, "--format", "text")
	if err != nil || !strings.HasPrefix(out, "base: "+base+"\nhead: worktree\n") {
		t.Errorf("select-tests --format text (%v):\n%s", err, out)
	}
	if _, err := runSelection(t, dir, "--format", "yaml"); !errors.Is(err, ErrFormat) {
		t.Errorf("--format yaml: %v", err)
	}
	if _, err := runSelection(t, t.TempDir(), "--base", base); err == nil {
		t.Error("a test selection outside a repository passed")
	}
	cmd := NewCommand(func(*cobra.Command) (Settings, error) { return Settings{}, errors.New("settings") }, selector(t, dir))
	cmd.SetArgs(nil)
	cmd.SetOut(&bytes.Buffer{})
	if err := cmd.Execute(); err == nil || err.Error() != "settings" {
		t.Errorf("a settings error: %v", err)
	}
	for _, name := range []string{"base", "head", "maps", "format"} {
		if got := cmd.Flags().Lookup(name).Annotations[SettingKey]; len(got) != 1 || got[0] != "select-tests."+name {
			t.Errorf("--%s binds %v", name, got)
		}
	}
	if cmd.Flags().Lookup("explain").Annotations != nil {
		t.Error("--explain is no setting")
	}
}

func TestUnitDefaultRunsGitGoAndGH(t *testing.T) {
	t.Parallel()
	d := Default()
	if d.Git == nil || d.Go == nil || d.GH == nil || d.GH(".") == nil || d.Catalog == nil || d.Dir != "." {
		t.Errorf("Default() = %+v", d)
	}
	if c, err := d.Catalog(); err != nil || len(c.Definitions()) == 0 {
		t.Errorf("the embedded capability profiles: %v", err)
	}
}
