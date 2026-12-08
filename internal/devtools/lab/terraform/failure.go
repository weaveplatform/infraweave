package terraform

import (
	"io"
	"os"
	"regexp"
	"strings"
)

// Failure is a Terraform command that exited with an error: its summary is
// Terraform's first error with the first sentence of its detail, and its
// excerpt the log around that error, both redacted.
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

// The lines and characters ReadFailure keeps: detailLines after the first
// error are searched for the detail's first paragraph, of which the summary
// keeps maxSummaryDetail characters; the excerpt holds beforeError lines
// before the error and fromError from it, and a log without an error keeps
// its last tailNoErrors lines.
const (
	detailLines      = 30
	maxSummaryDetail = 200
	beforeError      = 10
	fromError        = 40
	tailNoErrors     = 40
)

// ReadFailure returns the summary and excerpt of the failed command whose
// output the log at path holds from offset start. The summary is the
// first "Error: " line's text, with the first sentence of its detail in
// parentheses, cut at 200 characters, where the detail is its first paragraph
// without where the error is and the quoted source; the excerpt is the ten
// lines before that error and forty from it. A log without an error has no summary and its last forty lines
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
	summary := strings.TrimPrefix(lines[first], "Error: ")
	if sentence := firstSentence(lines[first+1 : min(len(lines), first+detailLines)]); sentence != "" {
		summary += " (" + sentence + ")"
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

// firstSentence joins the first paragraph of an error's detail, without the
// lines that say where the error is and the source it quotes, and cuts it
// at the end of its first sentence or at maxSummaryDetail characters. A
// paragraph ends at the first blank line after some text, so the detail's
// closing boilerplate never reaches the summary.
func firstSentence(detail []string) string {
	var words []string
	for _, l := range detail {
		if strings.TrimSpace(l) == "" {
			if len(words) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(l, "  with ") || strings.HasPrefix(l, "  on ") || sourceLine.MatchString(l) {
			continue
		}
		words = append(words, strings.TrimSpace(l))
	}
	text := strings.Join(words, " ")
	if i := strings.Index(text, ". "); i >= 0 {
		text = text[:i+1]
	}
	if r := []rune(text); len(r) > maxSummaryDetail {
		text = string(r[:maxSummaryDetail])
	}
	return text
}
