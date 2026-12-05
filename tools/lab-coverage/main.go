// lab-coverage prepares and merges coverage profiles for the quality gate.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/coverage"
)

func main() {
	if err := run(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	collect := flag.String("collect", "", "Directory of coverage artifacts from this run")
	previous := flag.String("previous", "", "Directory of baseline profiles to retain")
	base := flag.String("base", "", "Commit of the retained profiles")
	module := flag.String("module", "github.com/weaveplatform/infraweave", "Covered Go module path")
	profiles := flag.String("profiles", "cover", "Go profile or directory of profiles and counters")
	out := flag.String("output", "cover/coverage.out", "Merged Go profile")
	flag.Parse()
	ctx := context.Background()
	if *collect != "" {
		if err := coverage.Collect(ctx, *collect, *previous, *profiles, *base, *module); err != nil {
			return err
		}
	}
	return coverage.Merge(ctx, *profiles, *out)
}
