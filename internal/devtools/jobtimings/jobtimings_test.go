package jobtimings_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/jobtimings"
)

func job(name, conclusion, created, started, completed, status string) jobtimings.Job {
	return jobtimings.Job{Name: name, Status: status, Conclusion: conclusion, CreatedAt: created, StartedAt: started, CompletedAt: completed}
}

func jobs() []jobtimings.Job {
	return []jobtimings.Job{
		job("unit (ubuntu-latest)", "success", "2026-12-03T10:00:10Z", "2026-12-03T10:00:40Z", "2026-12-03T10:12:40Z", "completed"),
		job("plan", "success", "2026-12-03T10:00:00Z", "2026-12-03T10:00:05Z", "2026-12-03T10:00:09Z", "completed"),
		job("lab-suite", "skipped", "2026-12-03T10:00:10Z", "2026-12-03T10:00:10Z", "2026-12-03T10:00:10Z", "completed"),
		job("timings", "", "2026-12-03T11:00:00Z", "2026-12-03T12:00:03Z", "", "in_progress"),
	}
}

func TestUnitEachJobHasItsWaitAndRunTime(t *testing.T) {
	out := jobtimings.Markdown(jobs())
	for _, want := range []string{
		"| plan | success | 5s | 4s |",
		"| unit (ubuntu-latest) | success | 30s | 12m 0s |",
		"| lab-suite | skipped | – | – |",
		"| timings | in_progress | 1h 0m 3s | – |",
		"3 of 4 jobs took a runner; the longest wait was 1h 0m 3s, and the finished jobs ran for 12m 4s in all.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Index(out, "| plan ") > strings.Index(out, "| unit ") {
		t.Errorf("plan, created first, is not first:\n%s", out)
	}
	if !strings.HasPrefix(out, "### Queue and run times\n\n| Job | Result | Queued | Running |\n|---|---|---|---|\n") {
		t.Errorf("header:\n%s", out)
	}
}

func TestUnitARunWithNoJobsHasAnEmptyTable(t *testing.T) {
	if out := jobtimings.Markdown(nil); !strings.Contains(out, "0 of 0 jobs took a runner; the longest wait was –") {
		t.Errorf("Markdown(nil) = %q", out)
	}
}

func TestUnitAJobsNameKeepsItsPipeAndAnUnnamedJobIsAQuestionMark(t *testing.T) {
	out := jobtimings.Markdown([]jobtimings.Job{
		job("a | b", "", "", "", "", ""),
	})
	if !strings.Contains(out, `| a \| b | unknown | – | – |`) {
		t.Errorf("Markdown = %q", out)
	}
	if out := jobtimings.Markdown([]jobtimings.Job{{}}); !strings.Contains(out, "| ? | unknown |") {
		t.Errorf("Markdown = %q", out)
	}
}

func TestUnitInputsAreAResponseItsPagesOrJobs(t *testing.T) {
	all := jobs()
	for name, value := range map[string]any{
		"a response": map[string]any{"jobs": all},
		"its pages":  []any{map[string]any{"jobs": all[:2]}, map[string]any{"jobs": all[2:]}},
		"jobs":       all,
	} {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := jobtimings.Decode(raw); err != nil || len(got) != 4 {
			t.Errorf("%s: %d jobs, %v", name, len(got), err)
		}
	}
	for name, raw := range map[string]string{
		"not JSON":        "{",
		"a scalar":        "3",
		"a list of lists": "[[1]]",
		"a bad page":      `[{"jobs": 3}]`,
		"a bad job":       `[{"name": 3}]`,
	} {
		if _, err := jobtimings.Decode([]byte(raw)); !errors.Is(err, jobtimings.ErrJobs) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitTimes(t *testing.T) {
	if _, ok := jobtimings.Seconds("", "2026-12-03T10:00:00Z"); ok {
		t.Error("no start has a time")
	}
	if _, ok := jobtimings.Seconds("2026-12-03T10:00:00Z", "soon"); ok {
		t.Error("an unreadable end has a time")
	}
	if s, ok := jobtimings.Seconds("2026-12-03T10:00:05Z", "2026-12-03T10:00:00Z"); !ok || s != 0 {
		t.Errorf("an end before its start = %d, %t", s, ok)
	}
	for secs, want := range map[int]string{7: "7s", 123: "2m 3s", 3723: "1h 2m 3s"} {
		if got := jobtimings.Duration(secs, true); got != want {
			t.Errorf("Duration(%d) = %q", secs, got)
		}
	}
	if got := jobtimings.Duration(0, false); got != "–" {
		t.Errorf("an unknown time = %q", got)
	}
}

func TestUnitWriteReadsAFileOrStandardInput(t *testing.T) {
	raw, err := json.Marshal(map[string]any{"jobs": jobs()})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "jobs.json")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := jobtimings.Write(file, nil, &out); err != nil || !strings.Contains(out.String(), "| plan |") {
		t.Errorf("Write(file) = %q, %v", out.String(), err)
	}
	list, err := json.Marshal(jobs())
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := jobtimings.Write("-", strings.NewReader(string(list)), &out); err != nil || !strings.Contains(out.String(), "| lab-suite |") {
		t.Errorf("Write(-) = %q, %v", out.String(), err)
	}
	if err := jobtimings.Write(filepath.Join(t.TempDir(), "absent.json"), nil, &out); !errors.Is(err, jobtimings.ErrJobs) {
		t.Errorf("an absent file: %v", err)
	}
	if err := jobtimings.Write("-", strings.NewReader("{"), &out); !errors.Is(err, jobtimings.ErrJobs) {
		t.Errorf("not JSON: %v", err)
	}
	if err := jobtimings.Write("-", strings.NewReader("[]"), failing{}); !errors.Is(err, jobtimings.ErrJobs) {
		t.Errorf("a failing writer: %v", err)
	}
}

type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, errors.New("closed") }
