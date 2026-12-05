package jobtimings

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

// ErrJobs is returned for input that is no jobs API response.
var ErrJobs = errors.New("jobs")

// Job is the part of a workflow job the table reads, in the jobs API's
// spelling.
type Job struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion"`
	CreatedAt   string `json:"created_at"`   //nolint:tagliatelle // GitHub's spelling
	StartedAt   string `json:"started_at"`   //nolint:tagliatelle // GitHub's spelling
	CompletedAt string `json:"completed_at"` //nolint:tagliatelle // GitHub's spelling
}

// Decode reads the jobs of a jobs API response, a list of its pages, or a
// list of jobs.
func Decode(raw []byte) ([]Job, error) {
	var page struct {
		Jobs []Job `json:"jobs"`
	}
	if err := json.Unmarshal(raw, &page); err == nil {
		return page.Jobs, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrJobs, err)
	}
	var jobs []Job
	for _, item := range items {
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(item, &keys); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrJobs, err)
		}
		if _, ok := keys["jobs"]; ok {
			if err := json.Unmarshal(item, &page); err != nil {
				return nil, fmt.Errorf("%w: %w", ErrJobs, err)
			}
			jobs = append(jobs, page.Jobs...)
			continue
		}
		var j Job
		if err := json.Unmarshal(item, &j); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrJobs, err)
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// Seconds returns the whole seconds from start to end, both RFC 3339, and
// false when either is empty or unreadable. An end before its start is
// zero seconds.
func Seconds(start, end string) (int, bool) {
	s, err := time.Parse(time.RFC3339, start)
	if err != nil {
		return 0, false
	}
	e, err := time.Parse(time.RFC3339, end)
	if err != nil {
		return 0, false
	}
	return max(0, int(e.Sub(s)/time.Second)), true
}

// Duration writes secs as 1h 2m 3s, 2m 3s or 3s, and an unknown time,
// !ok, as an en dash.
func Duration(secs int, ok bool) string {
	switch {
	case !ok:
		return "–"
	case secs >= 3600:
		return fmt.Sprintf("%dh %dm %ds", secs/3600, secs%3600/60, secs%60)
	case secs >= 60:
		return fmt.Sprintf("%dm %ds", secs/60, secs%60)
	}
	return fmt.Sprintf("%ds", secs)
}

type row struct {
	name, result          string
	queued, running       int
	hasQueued, hasRunning bool
}

// rows are one row per job, in the order they were created. A job waits
// in the queue from created_at, when its needs are met, to started_at,
// when a runner takes it, and runs from started_at to completed_at. A
// skipped job never takes a runner, so it has neither time, and the job
// that writes the table is still running, so it has no run time.
func rows(jobs []Job) []row {
	sorted := slices.Clone(jobs)
	slices.SortStableFunc(sorted, func(a, b Job) int {
		return cmp.Or(strings.Compare(a.CreatedAt, b.CreatedAt), strings.Compare(a.Name, b.Name))
	})
	out := make([]row, 0, len(sorted))
	for _, j := range sorted {
		r := row{name: cmp.Or(j.Name, "?"), result: cmp.Or(j.Conclusion, j.Status, "unknown")}
		if r.result != "skipped" && j.StartedAt != "" {
			r.queued, r.hasQueued = Seconds(j.CreatedAt, j.StartedAt)
			r.running, r.hasRunning = Seconds(j.StartedAt, j.CompletedAt)
		}
		out = append(out, r)
	}
	return out
}

// Markdown is the run's table of each job's queue and run times, and its
// totals: how many jobs took a runner, the longest wait, and the finished
// jobs' runner time.
func Markdown(jobs []Job) string {
	var b strings.Builder
	b.WriteString("### Queue and run times\n\n| Job | Result | Queued | Running |\n|---|---|---|---|\n")
	table := rows(jobs)
	started, longest, hasLongest, runner := 0, 0, false, 0
	for _, r := range table {
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", strings.ReplaceAll(r.name, "|", `\|`), r.result,
			Duration(r.queued, r.hasQueued), Duration(r.running, r.hasRunning))
		if !r.hasQueued {
			continue
		}
		started++
		if !hasLongest || r.queued > longest {
			longest, hasLongest = r.queued, true
		}
		runner += r.running
	}
	fmt.Fprintf(&b, "\n%d of %d jobs took a runner; the longest wait was %s, and the finished jobs ran for %s in all.\n",
		started, len(table), Duration(longest, hasLongest), Duration(runner, true))
	return b.String()
}

// Write prints the table of the response in file, or read from in when
// file is -, to out.
func Write(file string, in io.Reader, out io.Writer) error {
	var raw []byte
	var err error
	if file == "-" {
		raw, err = io.ReadAll(in)
	} else {
		raw, err = os.ReadFile(file) //nolint:gosec // the response the action saved
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrJobs, err)
	}
	jobs, err := Decode(raw)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(out, Markdown(jobs)); err != nil {
		return fmt.Errorf("%w: %w", ErrJobs, err)
	}
	return nil
}
