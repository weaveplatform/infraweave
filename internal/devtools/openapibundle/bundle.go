package openapibundle

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/weaveplatform/infraweave/test/openapibundle"
)

const filePerm = 0o644

// BundleAll bundles every service directory under srcRoot into
// <outDir>/<service>.openapi.yaml and returns the services written, sorted.
func BundleAll(srcRoot, outDir string) ([]string, error) {
	entries, err := os.ReadDir(srcRoot)
	if err != nil {
		return nil, fmt.Errorf("openapibundle: %w", err)
	}
	var done []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		out, err := openapibundle.Bundle(filepath.Join(srcRoot, e.Name()))
		if err != nil {
			return done, fmt.Errorf("%s: %w", e.Name(), err)
		}
		target := filepath.Join(outDir, e.Name()+".openapi.yaml")
		if err := os.WriteFile(target, out, filePerm); err != nil { //nolint:gosec // a committed, generated bundle is world-readable like every file in the repository
			return done, fmt.Errorf("openapibundle: %w", err)
		}
		done = append(done, e.Name())
	}
	return done, nil
}
