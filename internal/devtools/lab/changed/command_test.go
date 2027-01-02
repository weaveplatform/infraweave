package changed_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/changed"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func run(t *testing.T, s changed.Settings, w *world) (string, error) {
	t.Helper()
	cmd := changed.NewCommand(func(*cobra.Command) (changed.Settings, error) { return s, nil }, w.tools())
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(nil)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestUnitChangedPrintsItsDecisionAndAppendsItToTheOutput(t *testing.T) {
	output := filepath.Join(t.TempDir(), "github-output")
	s := settings()
	s.Output = output

	w := passing()
	w.goList = storeList
	out, err := run(t, s, w)
	if err != nil || out != "**postgres-next** has nothing to run: nothing it covers changed since its last pass, `111111111111`, https://example.test/runs/20.\n" {
		t.Errorf("unchanged: %q, %v", out, err)
	}

	w = passing()
	w.goList, w.changed = storeList, []string{"internal/store/pg/pg.go"}
	out, err = run(t, s, w)
	if err != nil ||
		out != "**postgres-next** runs: changed internal/store/pg/pg.go, inputs of ./internal/store/pg. Its last pass: `111111111111`, https://example.test/runs/20.\n" {
		t.Errorf("changed: %q, %v", out, err)
	}

	w = &world{ghErr: errFake}
	out, err = run(t, s, w)
	if err != nil || !strings.HasPrefix(out, "**postgres-next** runs: its last pass could not be found: ") {
		t.Errorf("no pass: %q, %v", out, err)
	}

	raw, err := repofiles.Read(t, output)
	if err != nil {
		t.Fatal(err)
	}
	want := "run=false\nlast-pass=" + passCommit + "\nrun=true\nlast-pass=" + passCommit + "\nrun=true\nlast-pass=\n"
	if string(raw) != want {
		t.Errorf("output file %q, want %q", raw, want)
	}
}

func TestUnitChangedFailsOnSettingsAndAnUnwritableOutput(t *testing.T) {
	if _, err := run(t, changed.Settings{}, passing()); !errors.Is(err, changed.ErrSettings) {
		t.Errorf("no settings: %v", err)
	}
	s := settings()
	s.Output = filepath.Join(t.TempDir(), "missing", "output")
	w := passing()
	w.goList = storeList
	if _, err := run(t, s, w); err == nil || !strings.HasPrefix(err.Error(), "output: ") {
		t.Errorf("unwritable output: %v", err)
	}
	cmd := changed.NewCommand(func(*cobra.Command) (changed.Settings, error) { return changed.Settings{}, errFake }, w.tools())
	cmd.SetArgs(nil)
	if err := cmd.Execute(); !errors.Is(err, errFake) {
		t.Errorf("settings that do not load: %v", err)
	}
}

func TestUnitChangedNamesEveryFlagASettingBinds(t *testing.T) {
	cmd := changed.NewCommand(nil, changed.Tools{})
	for _, name := range []string{"workflow", "job", "packages", "paths", "parallel-job-partitions", "inputs", "output", "hosting-environment", "capability-profile", "key"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("changed has no --%s", name)
		}
	}
}
