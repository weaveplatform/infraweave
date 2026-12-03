package bootstrap_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
)

func writeRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const variablesTF = `variable "a" { type = string }
variable "b" {
  type    = string
  default = null
}
variable "c" {}
`

func TestUnitMissingInputsAreTheVariablesWithoutDefaultThatTFVarsLeavesUnset(t *testing.T) {
	dir := writeRoot(t, map[string]string{"variables.tf": variablesTF, "terraform.tfvars": "c = \"value-not-read\"\n"})
	missing, err := bootstrap.MissingInputs(dir)
	if err != nil || !slices.Equal(missing, []string{"a"}) {
		t.Errorf("MissingInputs = %v, %v; want [a]", missing, err)
	}
	dir = writeRoot(t, map[string]string{"variables.tf": variablesTF, "terraform.tfvars": "a = 1\nc = 2\n"})
	if missing, err := bootstrap.MissingInputs(dir); err != nil || len(missing) != 0 {
		t.Errorf("MissingInputs = %v, %v; want none", missing, err)
	}
}

func TestUnitMissingInputsRefusesFilesThatDoNotParseWithoutQuotingThem(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"no tfvars":       {"variables.tf": variablesTF},
		"bad tfvars":      {"variables.tf": variablesTF, "terraform.tfvars": "a = \"s3cr3t-value\n"},
		"bad variables":   {"variables.tf": "variable \"a\" {\n", "terraform.tfvars": ""},
		"unreadable file": {"variables.tf": variablesTF, "terraform.tfvars/": ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for f, body := range files {
				p := filepath.Join(dir, f)
				var err error
				if strings.HasSuffix(f, "/") {
					err = os.Mkdir(p, 0o700)
				} else {
					err = os.WriteFile(p, []byte(body), 0o600)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			_, err := bootstrap.MissingInputs(dir)
			if !errors.Is(err, bootstrap.ErrInputs) || strings.Contains(err.Error(), "s3cr3t") {
				t.Errorf("MissingInputs = %v", err)
			}
		})
	}
	if _, err := bootstrap.MissingInputs("["); !errors.Is(err, bootstrap.ErrInputs) {
		t.Errorf("MissingInputs of a bad pattern = %v", err)
	}
}
