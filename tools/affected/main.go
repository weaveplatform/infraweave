// Command affected prints the packages a change affects: the word all,
// the word none, or one import path a line (make affected BASE=<rev>).
// With -outcome it compares that selection with a full test run, which is
// how CI's unit job reports what a selected run would have run. Logic
// lives in internal/devtools/affected.
package main

import (
	"context"
	"os"

	"github.com/weaveplatform/infraweave/internal/devtools/affected"
)

func main() {
	os.Exit(affected.Run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}
