// Command jobtimings prints a workflow run's per-job queue and run times
// as Markdown, from the jobs API's response in the file it names, or on
// standard input for -. The job-timings action appends it to the run's
// summary. Logic lives in internal/devtools/jobtimings.
package main

import (
	"fmt"
	"os"

	"github.com/weaveplatform/infraweave/internal/devtools/jobtimings"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: jobtimings <jobs.json | ->")
		os.Exit(2)
	}
	if err := jobtimings.Write(os.Args[1], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "jobtimings:", err)
		os.Exit(1)
	}
}
