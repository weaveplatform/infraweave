package harness

import (
	"crypto/fips140"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// TestBinaryFIPS is this test binary's FIPS 140-3 mode, only when it
// enforces the module, on when it enables it, else off, and the module's
// version.
func TestBinaryFIPS() deployment.TestBinaryFIPS {
	mode := "off"
	switch {
	case fips140.Enforced():
		mode = "only"
	case fips140.Enabled():
		mode = "on"
	}
	return deployment.TestBinaryFIPS{Mode: mode, Module: fips140.Version()}
}

// WriteTestBinaryFIPS writes TestBinaryFIPS to deployment.TestBinaryFIPSFile
// in the evidence directory dir.
func WriteTestBinaryFIPS(dir string) error {
	raw, err := json.MarshalIndent(TestBinaryFIPS(), "", "  ")
	if err != nil {
		return fmt.Errorf("the test binary's FIPS record: %w", err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("evidence directory: %w", err)
	}
	file := filepath.Join(dir, deployment.TestBinaryFIPSFile)
	if err := os.WriteFile(file, append(raw, '\n'), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", file, err)
	}
	return nil
}
