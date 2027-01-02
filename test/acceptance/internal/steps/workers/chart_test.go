package workers

import (
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// loadChartOnly makes the test binary load the chart and stop, so a child
// process records the reads of workerChart alone.
const loadChartOnly = "INFRAWEAVE_TEST_WORKER_CHART_ONLY"

func TestUnitWorkerChartRecordsEachFile(t *testing.T) {
	if os.Getenv(loadChartOnly) == "1" {
		if _, err := workerChart(t); err != nil {
			t.Fatal(err)
		}
		return
	}
	recording := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestUnitWorkerChartRecordsEachFile$", "-test.count=1")
	cmd.Env = append(os.Environ(), loadChartOnly+"=1", repofiles.EnvVar+"="+recording)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("load the chart with recording on: %v\n%s", err, out)
	}
	m, err := repofiles.Merge(recording, strings.Repeat("0", 40))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	if err := repofiles.Walk(t, chartPath, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			want = append(want, p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	got := m.Reads["test/acceptance/internal/steps/workers"]
	if len(want) == 0 || !slices.Equal(got.Files, want) {
		t.Errorf("recorded files %q, want the chart's %q", got.Files, want)
	}
	if !slices.Equal(got.Dirs, []string{chartPath}) {
		t.Errorf("recorded directories %q, want %q", got.Dirs, []string{chartPath})
	}
}
