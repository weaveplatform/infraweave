package image

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const workerRepository = "ghcr.io/weaveplatform/infraweave-worker"

var pinnedDigest = "sha256:" + strings.Repeat("a", 64)

func TestUnitPinValuesPinsTheChartsControllerImage(t *testing.T) {
	raw, err := repofiles.Read(t, filepath.Join(ChartDirectory, "values.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	pinned, err := PinValues(text, workerRepository+"@"+pinnedDigest)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pinned, "    digest: \""+pinnedDigest+"\"\n") {
		t.Errorf("the digest is not pinned:\n%s", pinned)
	}
	if strings.Count(pinned, `digest: ""`) != strings.Count(text, `digest: ""`)-1 {
		t.Errorf("more than the controller image changed")
	}
}

func TestUnitPinValuesRefusesATagOrAMovedBlock(t *testing.T) {
	raw, err := repofiles.Read(t, filepath.Join(ChartDirectory, "values.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = PinValues(string(raw), workerRepository+":latest")
	if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "the chart's image must be pinned by digest: "+workerRepository+":latest") {
		t.Errorf("a tag: %v", err)
	}
	_, err = PinValues("controller: {}\n", workerRepository+"@"+pinnedDigest)
	if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "values.yaml no longer holds the controller image block the chart command pins") {
		t.Errorf("a moved block: %v", err)
	}
}

func chartFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := newFixture(t)
	values := "controller:\n  # kept\n" + valuesImage + "bootstrapImage:\n  digest: \"\"\n"
	dir := filepath.Join(f.root, filepath.FromSlash(ChartDirectory))
	if err := os.MkdirAll(filepath.Join(dir, "templates"), 0o750); err != nil {
		t.Fatal(err)
	}
	for file, content := range map[string]string{"values.yaml": values, "Chart.yaml": "name: x\n", "templates/a.yaml": "a\n"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(file)), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return f, values
}

func TestUnitChartPackagesAPinnedCopyAndLeavesTheSourceUntouched(t *testing.T) {
	f, values := chartFixture(t)
	reference := workerRepository + "@" + pinnedDigest
	got, err := Chart(t.Context(), f.t, ChartSettings{Version: "1.2.3", Image: reference, Out: "charts"})
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(f.root, "charts")
	if want := filepath.Join(out, "infraweave-workers-1.2.3.tgz"); got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
	calls := f.h.ran("helm package")
	if len(calls) != 1 {
		t.Fatalf("helm ran %d times: %v", len(calls), f.h.calls)
	}
	args := calls[0].args
	if !slices.Equal(args[2:], []string{"--version", "1.2.3", "--app-version", "1.2.3", "--destination", out}) {
		t.Errorf("args = %q", args)
	}
	if args[1] == filepath.Join(f.root, filepath.FromSlash(ChartDirectory)) {
		t.Error("helm packaged the repository's chart, not a copy")
	}
	if !strings.Contains(f.h.packagedValues, "    digest: \""+pinnedDigest+"\"\n") || !strings.Contains(f.h.packagedValues, "# kept\n") {
		t.Errorf("the copy's values.yaml is not pinned:\n%s", f.h.packagedValues)
	}
	if _, err := os.Stat(args[1]); err == nil {
		t.Error("the temporary copy is left behind")
	}
	after, err := os.ReadFile(filepath.Join(f.root, filepath.FromSlash(ChartDirectory), "values.yaml")) //nolint:forbidigo // a file the test wrote to its own temporary directory
	if err != nil || string(after) != values {
		t.Errorf("the repository's values.yaml changed: %q, %v", after, err)
	}
	if !strings.Contains(f.stderr.String(), "Successfully packaged chart") {
		t.Errorf("helm's line is not on standard error: %q", f.stderr.String())
	}
}

func TestUnitChartFailsNamingHelm(t *testing.T) {
	f, _ := chartFixture(t)
	f.h.fail = "helm package"
	_, err := Chart(t.Context(), f.t, ChartSettings{Version: "1.2.3", Image: workerRepository + "@" + pinnedDigest, Out: "charts"})
	if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "helm package") || !strings.Contains(err.Error(), "the fake failed") {
		t.Errorf("err = %v", err)
	}
}

func TestUnitChartRefusesBeforeItCopiesAnything(t *testing.T) {
	f, _ := chartFixture(t)
	for name, s := range map[string]ChartSettings{
		"a tag":      {Version: "1", Image: workerRepository + ":latest", Out: "charts"},
		"no version": {Image: workerRepository + "@" + pinnedDigest, Out: "charts"},
	} {
		if _, err := Chart(t.Context(), f.t, s); !errors.Is(err, ErrImage) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.root, "charts")); err == nil {
		t.Error("a refused chart created its output directory")
	}
	if len(f.h.calls) != 0 {
		t.Errorf("ran %v", f.h.calls)
	}
}

func TestUnitChartRefusesAValuesFileWithoutTheImageBlock(t *testing.T) {
	f, _ := chartFixture(t)
	if err := os.WriteFile(filepath.Join(f.root, filepath.FromSlash(ChartDirectory), "values.yaml"), []byte("controller: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Chart(t.Context(), f.t, ChartSettings{Version: "1", Image: workerRepository + "@" + pinnedDigest, Out: "charts"})
	if !errors.Is(err, ErrImage) || len(f.h.calls) != 0 {
		t.Errorf("err = %v, ran %v", err, f.h.calls)
	}
}

func TestUnitChartNeedsTheChartDirectory(t *testing.T) {
	f := newFixture(t)
	if _, err := Chart(t.Context(), f.t, ChartSettings{Version: "1", Image: workerRepository + "@" + pinnedDigest, Out: "charts"}); !errors.Is(err, ErrImage) {
		t.Errorf("err = %v", err)
	}
}
