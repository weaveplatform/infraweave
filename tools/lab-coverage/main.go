// lab-coverage prepares and merges coverage profiles for the quality gate.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/coverage"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

var errVCSRevision = errors.New("the nightly VCS coverage receipt has no revision")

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
	vcs := flag.String("vcs", "", "Directory of the latest verified nightly VCS profile")
	cloud := flag.String("cloud", "", "Directory of verified cloud suite coverage artifacts")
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
	if *vcs != "" {
		var receipt struct {
			Revision string `json:"revision"`
		}
		if err := journal.ReadJSON(filepath.Join(*vcs, "revision.json"), &receipt); err != nil {
			return err
		}
		if receipt.Revision == "" {
			return errVCSRevision
		}
		if err := coverage.OverlayVCS(ctx, filepath.Join(*vcs, "vcs.out"), *profiles, receipt.Revision, *module); err != nil {
			return err
		}
	}
	if *cloud != "" {
		if err := coverage.OverlayCloud(ctx, *cloud, *profiles, *module); err != nil {
			return err
		}
	}
	return coverage.Merge(ctx, *profiles, *out)
}
