package evidence

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Progress prints a suite run's timestamped lifecycle lines and GitHub
// Actions log groups, each scrubbed, so that a value, a private key or an
// account identifier never reaches the job log. Lines name steps, stages,
// durations and counts. It is safe for concurrent use.
type Progress struct {
	mu       sync.Mutex
	out      io.Writer
	started  time.Time
	now      func() time.Time
	redactor *Redactor
}

// NewProgress prints to out, timing every line from now; the lab passes
// standard error. r may change until the first line.
func NewProgress(out io.Writer, r *Redactor) *Progress {
	return &Progress{out: out, started: time.Now(), now: time.Now, redactor: r}
}

// Line prints "[+HH:MM:SS] where message", where padded to eight columns,
// as cloudlab.py's progress does.
func (p *Progress) Line(where, message string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	elapsed := int(p.now().Sub(p.started).Seconds())
	_, _ = fmt.Fprintf(p.out, "[+%02d:%02d:%02d] %-8s %s\n",
		elapsed/3600, elapsed/60%60, elapsed%60, where, p.redactor.Scrub(message))
}

// Group prints lines in a collapsible GitHub Actions group titled title,
// scrubbing a private key block that spans several of them.
func (p *Progress) Group(title string, lines []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var body strings.Builder
	for _, l := range lines {
		body.WriteString(strings.TrimRight(l, "\n") + "\n")
	}
	// The body is scrubbed whole, so a key block across lines goes too.
	_, _ = io.WriteString(p.out, "::group::"+p.redactor.Scrub(title)+"\n"+p.redactor.Scrub(body.String())+"::endgroup::\n")
}

// Duration renders d as cloudlab.py's duration does: 4m05s from a minute,
// 42s below it.
func Duration(d time.Duration) string {
	seconds := int(d.Seconds())
	if seconds >= 60 {
		return fmt.Sprintf("%dm%02ds", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%ds", seconds)
}
