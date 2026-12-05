package coverage

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/platform/labcoverage"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

var cloudRevision = regexp.MustCompile(`^[0-9a-f]{40}$`)

// OverlayCloud replaces each passing cloud suite's previous profile
// independently. Files that changed since the suite ran are left out.
func OverlayCloud(ctx context.Context, artifacts, out, module string) error {
	catalog, err := suite.Load()
	if err != nil {
		return fmt.Errorf("read cloud coverage suites: %w", err)
	}
	err = filepath.WalkDir(artifacts, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || entry.Name() != journal.ResultFile || filepath.Base(filepath.Dir(path)) != "evidence" {
			return err
		}
		return overlayCloudResult(ctx, catalog, path, out, module)
	})
	if err != nil {
		return fmt.Errorf("overlay cloud coverage: %w", err)
	}
	return nil
}

func overlayCloudResult(ctx context.Context, catalog *suite.Catalog, path, out, module string) error {
	var receipt journal.Result
	if err := journal.ReadJSON(path, &receipt); err != nil {
		return fmt.Errorf("read cloud coverage receipt: %w", err)
	}
	s, err := catalog.Suite(receipt.Suite)
	checks, ok := s.Checks[receipt.Cloud]
	worker := err == nil && receipt.Cloud == "" && s.Partition == "managed-cloud-workers"
	if err != nil || !worker && (s.Kind != suite.KindCloudChecks || !ok) ||
		!receipt.Passed || receipt.Dirty || !cloudRevision.MatchString(receipt.Revision) {
		return fmt.Errorf("%w: cloud coverage needs a passing suite receipt at a recorded checkout", errProfile)
	}
	changed, err := changedSources(ctx, receipt.Revision, module)
	if err != nil {
		return err
	}
	dir := filepath.Join(filepath.Dir(filepath.Dir(path)), "coverage")
	if worker {
		return overlayWorkerRuntime(ctx, s, dir, out, changed)
	}
	p := profile{}
	for _, identity := range checks.Identities {
		if err := p.readFile(filepath.Join(dir, identity, "coverage.out"), changed); err != nil {
			return fmt.Errorf("read %s coverage for %s: %w", receipt.Suite, identity, err)
		}
	}
	return p.writeFile(filepath.Join(out, "cloud", receipt.Suite, receipt.Cloud+".out"))
}

func overlayWorkerRuntime(ctx context.Context, s suite.Suite, dir, out string, changed map[string]bool) error {
	if !labcoverage.Present(filepath.Join(dir, "server")) {
		return fmt.Errorf("%w: %s has no server snapshot", errProfile, s.Name)
	}
	for _, cloud := range s.Clouds {
		if !labcoverage.Present(filepath.Join(dir, "run-pods", cloud)) {
			return fmt.Errorf("%w: %s has no run pod snapshot for %s", errProfile, s.Name, cloud)
		}
		if err := checkControllers(filepath.Join(dir, cloud)); err != nil {
			return fmt.Errorf("%s controller snapshots: %w", cloud, err)
		}
	}
	p, err := mergedProfile(ctx, dir, "")
	if err != nil {
		return err
	}
	maps.DeleteFunc(p, func(location string, _ block) bool {
		file, _, _ := strings.Cut(location, ":")
		return changed[file]
	})
	return p.writeFile(filepath.Join(out, "cloud", s.Name, "runtime.out"))
}

func checkControllers(directory string) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("list controller snapshots: %w", err)
	}
	if len(entries) == 0 {
		return fmt.Errorf("%w: no controller snapshot", errProfile)
	}
	for _, entry := range entries {
		if !entry.IsDir() || !labcoverage.Present(filepath.Join(directory, entry.Name())) {
			return fmt.Errorf("%w: incomplete controller snapshot", errProfile)
		}
	}
	return nil
}
