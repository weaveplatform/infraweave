// job-timings reads GitHub Actions jobs from stdin and writes a Markdown
// summary of their queue and execution times.
package main

import (
	"bytes"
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

type job struct {
	Name       string    `json:"name"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	Created    time.Time `json:"created_at"`   //nolint:tagliatelle // GitHub's response fields
	Started    time.Time `json:"started_at"`   //nolint:tagliatelle // GitHub's response fields
	Completed  time.Time `json:"completed_at"` //nolint:tagliatelle // GitHub's response fields
}

var errUsage = errors.New("usage: job-timings [jobs.json|-]")

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || (len(args) == 1 && args[0] == "-") {
		return timings(in, out)
	}
	if len(args) != 1 {
		return errUsage
	}
	file, err := os.Open(args[0]) //nolint:gosec // the requested jobs file
	if err != nil {
		return fmt.Errorf("read job timings: %w", err)
	}
	defer file.Close()
	return timings(file, out)
}

func decodeJobs(in io.Reader) ([]job, error) {
	type page struct {
		job
		Jobs []job `json:"jobs"`
	}
	var raw json.RawMessage
	if err := json.NewDecoder(in).Decode(&raw); err != nil {
		return nil, err
	}
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		var response page
		if err := json.Unmarshal(raw, &response); err != nil {
			return nil, err
		}
		return response.Jobs, nil
	}
	var pages []page
	if err := json.Unmarshal(raw, &pages); err != nil {
		return nil, err
	}
	var jobs []job
	for _, item := range pages {
		if item.Jobs != nil {
			jobs = append(jobs, item.Jobs...)
		} else {
			jobs = append(jobs, item.job)
		}
	}
	return jobs, nil
}

func timings(in io.Reader, out io.Writer) error {
	jobs, err := decodeJobs(in)
	if err != nil {
		return fmt.Errorf("decode job timings: %w", err)
	}
	slices.SortFunc(jobs, func(a, b job) int {
		return cmp.Or(a.Created.Compare(b.Created), cmp.Compare(a.Name, b.Name))
	})
	var table strings.Builder
	table.WriteString("### Queue and run times\n\n| Job | Result | Queued | Running |\n|---|---|---|---|\n")
	started, longest, total := 0, -1, 0
	for _, job := range jobs {
		result := cmp.Or(job.Conclusion, job.Status, "unknown")
		wait, run := -1, -1
		if result != "skipped" && !job.Started.IsZero() {
			wait, run = seconds(job.Created, job.Started), seconds(job.Started, job.Completed)
			if wait >= 0 {
				started++
				longest = max(longest, wait)
				total += max(0, run)
			}
		}
		name := strings.NewReplacer("|", "\\|", "\r", " ", "\n", " ").Replace(cmp.Or(job.Name, "?"))
		fmt.Fprintf(&table, "| %s | %s | %s | %s |\n", name, result, duration(wait), duration(run))
	}
	fmt.Fprintf(&table, "\n%d of %d jobs took a runner; the longest wait was %s, and the finished jobs ran for %s in all.\n",
		started, len(jobs), duration(longest), duration(total))
	if _, err := io.WriteString(out, table.String()); err != nil {
		return fmt.Errorf("write job timings: %w", err)
	}
	return nil
}

func seconds(start, end time.Time) int {
	if start.IsZero() || end.IsZero() {
		return -1
	}
	return max(0, int(end.Sub(start)/time.Second))
}

func duration(secs int) string {
	switch {
	case secs < 0:
		return "–"
	case secs >= 3600:
		return fmt.Sprintf("%dh %dm %ds", secs/3600, secs/60%60, secs%60)
	case secs >= 60:
		return fmt.Sprintf("%dm %ds", secs/60, secs%60)
	default:
		return fmt.Sprintf("%ds", secs)
	}
}
