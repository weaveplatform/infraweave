package affected

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// The outcomes of the full test run a report compares the selection
// with, as GitHub Actions names a step's.
const (
	OutcomeSuccess   = "success"
	OutcomeFailure   = "failure"
	OutcomeCancelled = "cancelled"
	OutcomeSkipped   = "skipped"
)

// Failed answers the packages of module that go test's output reports as
// failed, sorted: each line that starts FAIL and then names a package,
// which is how go test ends a package whose tests failed or that did not
// build.
func Failed(r io.Reader, module string) ([]string, error) {
	var out []string
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadString('\n')
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == "FAIL" && strings.HasPrefix(line, "FAIL") &&
			(fields[1] == module || strings.HasPrefix(fields[1], module+"/")) {
			out = append(out, fields[1])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("affected: read the test output: %w", err)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// Report is a selection set beside the full run it would have replaced.
type Report struct {
	Selection Selection
	// Base and Head are the revisions compared, and Changed how many
	// paths differ between them.
	Base, Head string
	Changed    int
	// Total is how many packages the module has.
	Total int
	// Outcome is the full run's, or empty when there is none to compare.
	Outcome string
	// Failed are the packages the full run's output reports as failed,
	// and FailedErr why that output could not be read.
	Failed    []string
	FailedErr error
}

// Outside are the failed packages the selection would not have run.
func (r Report) Outside() []string {
	var out []string
	for _, p := range r.Failed {
		if !r.Selection.Has(p) {
			out = append(out, p)
		}
	}
	return out
}

// Verdict says, in one sentence, how the selection compares with the full
// run, and whether it holds. It does not hold when a package failed that
// the selection leaves out, and when the run failed without its output
// naming a package, since that failure cannot be placed inside the
// selection.
func (r Report) Verdict() (string, bool) {
	switch r.Outcome {
	case "":
		return "No full run to compare with.", true
	case OutcomeSuccess:
		return "The full run passed, so the selection missed no failure.", true
	case OutcomeFailure:
	default:
		return "The full run was " + r.Outcome + ", so there is nothing to compare.", true
	}
	if r.Selection.All {
		return "The full run failed, and every package is selected, so no failure is outside the selection.", true
	}
	if r.FailedErr != nil {
		return "The full run failed and its output could not be read: " + r.FailedErr.Error(), false
	}
	if len(r.Failed) == 0 {
		return "The full run failed and its output names no failed package, so the failure cannot be placed.", false
	}
	if out := r.Outside(); len(out) > 0 {
		return fmt.Sprintf("%d failed outside the selection: it would have skipped a failing test.", len(out)), false
	}
	return fmt.Sprintf("The full run failed in %d, all inside the selection.", len(r.Failed)), true
}

// Markdown renders the report for a job summary.
func (r Report) Markdown() string {
	var b strings.Builder
	b.WriteString("### Packages the change affects (report only)\n\n")
	fmt.Fprintf(&b, "%d paths differ between `%s` and `%s`. Every package ran; this is what a selected run would have run.\n\n",
		r.Changed, r.Base, r.Head)
	switch {
	case r.Selection.All:
		fmt.Fprintf(&b, "**Selection: all %d packages**, because %s.\n", r.Total, r.Selection.Reason)
	case len(r.Selection.Packages) == 0:
		fmt.Fprintf(&b, "**Selection: none of %d packages.**\n", r.Total)
	default:
		fmt.Fprintf(&b, "**Selection: %d of %d packages.**\n\n", len(r.Selection.Packages), r.Total)
		list(&b, "Selected packages", r.Selection.Packages)
	}
	verdict, ok := r.Verdict()
	mark := "Holds"
	if !ok {
		mark = "Does not hold"
	}
	fmt.Fprintf(&b, "\n**%s.** %s\n", mark, verdict)
	if out := r.Outside(); len(out) > 0 {
		b.WriteString("\n")
		list(&b, "Failed outside the selection", out)
	}
	return b.String()
}

func list(b *strings.Builder, title string, items []string) {
	fmt.Fprintf(b, "<details><summary>%s</summary>\n\n", title)
	for _, it := range items {
		fmt.Fprintf(b, "- `%s`\n", it)
	}
	b.WriteString("\n</details>\n")
}
