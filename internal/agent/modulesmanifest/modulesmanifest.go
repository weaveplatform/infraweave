package modulesmanifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Module is a registry module an initialization resolved: its source
// address, <host>/<namespace>/<name>/<provider>, and its version.
type Module struct {
	Source  string
	Version string
}

// Resolved reads the registry modules the initialization of dir resolved,
// in the manifest's order. Only a registry module's entry carries a
// version: the root's, a local module's and a Git module's do not.
func Resolved(dir string) ([]Module, error) {
	file := filepath.Join(dir, ".terraform", "modules", "modules.json")
	b, err := os.ReadFile(file) //nolint:gosec // the run's own working directory
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("read the modules manifest: %w", err)
	}
	var manifest struct {
		Modules []struct {
			Source  string `json:"Source"`  //nolint:tagliatelle // the tools' name
			Version string `json:"Version"` //nolint:tagliatelle // the tools' name
		} `json:"Modules"` //nolint:tagliatelle // the tools' name
	}
	if err := json.Unmarshal(b, &manifest); err != nil {
		return nil, fmt.Errorf("read the modules manifest %s: %w", file, err)
	}
	var out []Module
	for _, m := range manifest.Modules {
		if m.Version == "" {
			continue
		}
		source, _, _ := strings.Cut(m.Source, "//")
		if r := (Module{Source: source, Version: m.Version}); !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out, nil
}
