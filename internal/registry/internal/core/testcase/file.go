package testcase

import (
	"errors"
	"fmt"

	"gopkg.in/yaml.v3"
)

// ErrMalformed refuses a configuration file that is no YAML mapping.
var ErrMalformed = errors.New("malformed module configuration yaml")

// VersionError refuses a configuration file whose version key is neither
// 1 nor 2; Version is the key's value as written.
type VersionError struct{ Version string }

func (e *VersionError) Error() string {
	return fmt.Sprintf("%q is not a valid module config version", e.Version)
}

// File is what the registry reads of a module's configuration file: the
// number a release takes when its caller gives none, empty when the file
// names none.
type File struct {
	ModuleVersion string
}

// fileDoc is the file's keys the registry reads.
type fileDoc struct {
	Version       yaml.Node `yaml:"version"`
	ModuleVersion yaml.Node `yaml:"module_version"` //nolint:tagliatelle // the configuration file's spelling
}

// ParseFile reads data, a module's .infraweave/config.yml. A file that is
// no YAML mapping is an error wrapping ErrMalformed with the parser's
// message, and one whose version is neither 1 nor 2 a *VersionError.
//
// ref: Spacelift as observed, 2026-12-20: each refused, no version recorded
func ParseFile(data []byte) (File, error) {
	var doc fileDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return File{}, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	if doc.Version.Kind != 0 && doc.Version.Value != "1" && doc.Version.Value != "2" {
		return File{}, &VersionError{Version: doc.Version.Value}
	}
	return File{ModuleVersion: doc.ModuleVersion.Value}, nil
}
