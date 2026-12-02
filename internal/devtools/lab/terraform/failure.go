package terraform

import (
	"io"
	"os"
	"regexp"
	"strings"
)

// Failure is a Terraform command that exited with an error: its summary is
// Terraform's first error with its last line of detail, and its excerpt
// the log around that error, both redacted.
type Failure struct {
	Verb, Where, Stage string
	Summary            string
	Excerpt            []string
}

func (f *Failure) Error() string {
	detail := ""
	if f.Summary != "" {
		detail = ": " + f.Summary
	}
	return "Terraform " + f.Verb + " failed in " + f.Where + " " + f.Stage + detail + "; its log is in the evidence"
}

// Unwrap makes a Failure ErrFailed.
func (f *Failure) Unwrap() error { return ErrFailed }

// sourceLine is a line of the source snippet Terraform quotes under an
// error, such as "  18:   provisioner \"local-exec\" {".
var sourceLine = regexp.MustCompile(`^\s*\d+:`)

// The lines ReadFailure keeps: the detail it reads after the first error,
// the excerpt's lines before and from it, and the tail of a log without
// an error.
const (
	detailLines  = 30
	beforeError  = 10
	fromError    = 40
	tailNoErrors = 40
)

// ReadFailure returns the summary and excerpt of the failed command whose
// output the log at path holds from offset start. The summary is the
// first "Error: " line's text, with the last line of its detail in
// parentheses, where the detail leaves out where the error is and the
// quoted source; the excerpt is the ten lines before that error and forty
// from it. A log without an error has no summary and its last forty lines
// as the excerpt; one that cannot be read has neither.
func ReadFailure(path string, start int64) (string, []string) {
	f, err := os.Open(path) //nolint:gosec // the stage's own log
	if err != nil {
		return "", nil
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return "", nil
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return "", nil
	}
	lines := splitLines(string(raw))
	first := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "Error: ") {
			first = i
			break
		}
	}
	if first < 0 {
		return "", lines[max(0, len(lines)-tailNoErrors):]
	}
	var detail []string
	for _, l := range lines[first+1 : min(len(lines), first+detailLines)] {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "  with ") || strings.HasPrefix(l, "  on ") ||
			sourceLine.MatchString(l) {
			continue
		}
		detail = append(detail, strings.TrimSpace(l))
	}
	summary := strings.TrimPrefix(lines[first], "Error: ")
	if len(detail) > 0 {
		summary += " (" + detail[len(detail)-1] + ")"
	}
	return summary, lines[max(0, first-beforeError):min(len(lines), first+fromError)]
}

// splitLines splits text at its line ends, without an empty last line for
// a final newline.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}
