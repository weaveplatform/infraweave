package bootstrap

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// VariablesFile is the file a root takes its inputs from, which stays out
// of the repository.
const VariablesFile = "terraform.tfvars"

// ErrInputs is returned for a root whose variables file is missing, does
// not parse, or leaves a required variable unset.
var ErrInputs = errors.New("inputs")

// MissingInputs returns the variables of the root in dir that declare no
// default and that its terraform.tfvars does not set, sorted. It reads
// only names, never a value.
func MissingInputs(dir string) ([]string, error) {
	required, err := requiredVariables(dir)
	if err != nil {
		return nil, err
	}
	set, err := setVariables(filepath.Join(dir, VariablesFile))
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, name := range required {
		if !set[name] {
			missing = append(missing, name)
		}
	}
	return missing, nil
}

// requiredVariables are the variable blocks of dir's .tf files without a
// default, sorted.
func requiredVariables(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.tf"))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInputs, err)
	}
	var required []string
	for _, path := range files {
		body, err := parse(path)
		if err != nil {
			return nil, err
		}
		for _, block := range body.Blocks {
			if block.Type != "variable" || len(block.Labels) != 1 {
				continue
			}
			if _, ok := block.Body.Attributes["default"]; !ok {
				required = append(required, block.Labels[0])
			}
		}
	}
	slices.Sort(required)
	return required, nil
}

// setVariables are the names terraform.tfvars at path sets.
func setVariables(path string) (map[string]bool, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInputs, filepath.Base(path), err)
	}
	body, err := parse(path)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for name := range body.Attributes {
		set[name] = true
	}
	return set, nil
}

// parse parses the HCL file at path. A diagnostic names the file and the
// position alone, as the summary of an invalid value can quote it.
func parse(path string) (*hclsyntax.Body, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // a root's own files
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInputs, err)
	}
	file, diags := hclsyntax.ParseConfig(raw, filepath.Base(path), hcl.InitialPos)
	if diags.HasErrors() {
		where := make([]string, 0, len(diags))
		for _, d := range diags {
			if d.Subject != nil {
				where = append(where, fmt.Sprintf("line %d", d.Subject.Start.Line))
			}
		}
		return nil, fmt.Errorf("%w: %s does not parse at %s", ErrInputs, filepath.Base(path), strings.Join(where, ", "))
	}
	return file.Body.(*hclsyntax.Body), nil //nolint:forcetypeassert // hclsyntax always parses to its own body
}
