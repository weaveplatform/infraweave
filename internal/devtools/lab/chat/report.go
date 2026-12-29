package chat

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// result is how a step ended.
type result string

const (
	passed result = "passed"
	failed result = "failed"
	// notSeen is for what the service gave no occasion to see.
	notSeen result = "not seen"
	notRun  result = "not run"
)

// line is a step in the result file. Both texts are constants of this
// package: nothing the operator, the service or the API said belongs here.
type line struct {
	title, note string
	result      result
}

// report is what the result file says.
type report struct {
	service, commit string
	at              time.Time
	lines           []line
}

func (r report) String() string {
	var b strings.Builder
	count := map[result]int{}
	for _, l := range r.lines {
		count[l.result]++
	}
	fmt.Fprintf(&b, "# %s against the real service\n\n", r.service)
	fmt.Fprintf(&b, "- Commit: %s\n- Date: %s\n", r.commit, r.at.UTC().Format(time.DateOnly))
	fmt.Fprintf(&b, "- Steps: %d passed, %d failed, %d not seen, %d not run\n\n", count[passed], count[failed], count[notSeen], count[notRun])
	b.WriteString("| Step | Result | Note |\n|---|---|---|\n")
	for _, l := range r.lines {
		fmt.Fprintf(&b, "| %s | %s | %s |\n", l.title, l.result, l.note)
	}
	return b.String()
}

// write writes the report to a new file in dir and answers its path.
func (r report) write(dir string) (string, error) {
	path := filepath.Join(dir, strings.ToLower(strings.ReplaceAll(r.service, " ", "-"))+"-"+r.at.UTC().Format("20060102T150405Z")+".md")
	err := os.MkdirAll(dir, 0o750)
	if err == nil {
		err = os.WriteFile(path, []byte(r.String()), 0o600)
	}
	if err != nil {
		return "", fmt.Errorf("write the result: %w", err)
	}
	return path, nil
}
