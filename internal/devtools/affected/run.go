package affected

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// The exit codes of Run.
const (
	// ExitOK: the selection is printed, and the comparison, when asked
	// for, holds.
	ExitOK = 0
	// ExitReport: the selection would have skipped a failure of the full
	// run, the run's failure cannot be placed, or the summary cannot be
	// written.
	ExitReport = 1
	// ExitUsage: the arguments are wrong.
	ExitUsage = 2
)

// Run is the affected command. It prints to stdout what the change
// between -base and -head selects: the word all, the word none, or one
// import path a line. The reason for all goes to stderr.
//
// Nothing that goes wrong while reading the change, the import graph or
// the input map is an error: each selects all, so that a caller that
// trusts the output never runs less than it should.
//
// With -outcome, the outcome of a full test run, Run also compares the
// selection with the packages that -results, the run's go test output,
// reports as failed, and with -summary appends the comparison as markdown
// to that file.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("affected", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "the module root, which is the top of its repository")
	base := fs.String("base", "", "the revision the change is measured from; without one, everything is selected")
	head := fs.String("head", "HEAD", "the revision the change leads to, which must be the commit checked out")
	outcome := fs.String("outcome", "", "the full test run's outcome (success, failure, cancelled or skipped), to compare with")
	results := fs.String("results", "", "the full test run's go test output, read when -outcome is failure")
	summary := fs.String("summary", "", "a file to append the comparison to, as markdown")
	if err := fs.Parse(args); err != nil {
		return ExitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "affected: unexpected argument %q\n", fs.Arg(0))
		return ExitUsage
	}
	if !slices.Contains([]string{"", OutcomeSuccess, OutcomeFailure, OutcomeCancelled, OutcomeSkipped}, *outcome) {
		fmt.Fprintf(stderr, "affected: -outcome %q is not success, failure, cancelled or skipped\n", *outcome)
		return ExitUsage
	}

	r, module := compute(ctx, *dir, *base, *head)
	switch {
	case r.Selection.All:
		fmt.Fprintln(stdout, "all")
		fmt.Fprintln(stderr, "affected: all, because "+r.Selection.Reason)
	case len(r.Selection.Packages) == 0:
		fmt.Fprintln(stdout, "none")
	default:
		for _, p := range r.Selection.Packages {
			fmt.Fprintln(stdout, p)
		}
	}
	if *outcome == "" && *summary == "" {
		return ExitOK
	}

	r.Outcome = *outcome
	if *outcome == OutcomeFailure {
		r.Failed, r.FailedErr = readFailed(*results, module)
	}
	verdict, ok := r.Verdict()
	fmt.Fprintln(stderr, "affected: "+verdict)
	for _, p := range r.Outside() {
		fmt.Fprintln(stderr, "affected: failed outside the selection: "+p)
	}
	if *summary != "" {
		if err := appendTo(*summary, r.Markdown()); err != nil {
			fmt.Fprintf(stderr, "affected: %v\n", err)
			return ExitReport
		}
	}
	if !ok {
		return ExitReport
	}
	return ExitOK
}

// compute reads the graph, the change and the map, and selects; it also
// answers the module's path. Whatever it cannot read selects everything.
func compute(ctx context.Context, dir, base, head string) (Report, string) {
	r := Report{Base: base, Head: head}
	g, err := Load(ctx, dir)
	if err != nil {
		r.Selection = Everything("%v", err)
		return r, ""
	}
	r.Total = len(g.Packages())
	changed, err := Changed(ctx, dir, base, head)
	if err != nil {
		r.Selection = Everything("%v", err)
		return r, g.Module
	}
	r.Changed = len(changed)
	m, err := ReadMap(filepath.Join(dir, MapFile))
	if err != nil {
		r.Selection = Everything("%v", err)
		return r, g.Module
	}
	plan, err := NewPlan(g, m)
	if err != nil {
		r.Selection = Everything("%v", err)
		return r, g.Module
	}
	r.Selection = plan.Select(changed)
	return r, g.Module
}

// readFailed reads the failed packages of module from the test output at
// file.
func readFailed(file, module string) ([]string, error) {
	f, err := os.Open(file) //nolint:gosec // the path is the caller's own log
	if err != nil {
		return nil, fmt.Errorf("affected: read the test output: %w", err)
	}
	defer func() { _ = f.Close() }()
	return Failed(f, module)
}

func appendTo(file, text string) error {
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // the caller's own summary
	if err != nil {
		return fmt.Errorf("affected: write the summary: %w", err)
	}
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("affected: write the summary: %w", err)
	}
	return nil
}
