package cloudplatform_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/google"
)

func TestUnitFixtureInputsRequireIndependentPrivateIdentityReferences(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the managed cloud runner requires POSIX private file modes")
	}
	t.Parallel()
	dir := t.TempDir()
	adc := filepath.Join(dir, "adc.json")
	shared := filepath.Join(dir, "shared.json")
	for path, mode := range map[string]os.FileMode{adc: 0o600, shared: 0o644} {
		if err := os.WriteFile(path, []byte("{}"), mode); err != nil {
			t.Fatal(err)
		}
	}
	cli := filepath.Join(dir, "cli")
	if err := os.Mkdir(cli, 0o700); err != nil {
		t.Fatal(err)
	}
	adcAlias := filepath.Join(dir, "alias.json")
	if err := os.Link(adc, adcAlias); err != nil {
		t.Fatal(err)
	}
	credentials := map[string]func(string) bool{
		"aws":    (aws.Provider{}).ValidFixtureCredential,
		"azure":  (azure.Provider{}).ValidFixtureCredential,
		"google": (google.Provider{}).ValidFixtureCredential,
	}
	required := map[string]*regexp.Regexp{"region": regexp.MustCompile(`^test-region$`)}
	for _, tc := range []struct {
		name, cloud, region, writer, deleter, problem string
		vars                                          cloudplatform.Variables
	}{
		{name: "aws", cloud: "aws", region: "test-region", writer: "writer", deleter: "deleter"},
		{name: "adc", cloud: "google", region: "test-region", writer: adc},
		{name: "cli", cloud: "azure", region: "test-region", writer: cli},
		{name: "shared credentials", cloud: "google", region: "test-region", writer: shared, problem: "distinct google"},
		{name: "directory as adc", cloud: "google", region: "test-region", writer: cli, problem: "distinct google"},
		{name: "file as cli dir", cloud: "azure", region: "test-region", writer: adc, problem: "distinct azure"},
		{name: "relative path", cloud: "azure", region: "test-region", writer: "cli", problem: "distinct azure"},
		{name: "profile command args", cloud: "aws", region: "test-region", writer: "--profile writer", problem: "distinct aws"},
		{name: "same role", cloud: "aws", region: "test-region", writer: "writer", deleter: "writer", problem: "for deleter"},
		{name: "same ADC file through a hard link", cloud: "google", region: "test-region", writer: adc, deleter: adcAlias, problem: "distinct google credential path for deleter"},
		{name: "same Azure CLI directory through an alias", cloud: "azure", region: "test-region", writer: cli, deleter: cli + "/.", problem: "distinct azure credential path for deleter"},
		{name: "unregistered validator", region: "test-region", writer: "writer", problem: "no credential validator"},
		{name: "identifier mismatch", cloud: "aws", region: "wrong", writer: "writer", problem: "identifier region"},
		{
			name: "ownership override", cloud: "aws", region: "test-region", writer: "writer",
			problem: "coordinator variable ownership", vars: cloudplatform.Variables{"ownership": json.RawMessage("{}")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			identities := []string{"writer"}
			doc := cloudplatform.FixtureInputs{
				Identifiers: map[string]string{"region": tc.region},
				Identities:  map[string]string{"writer": tc.writer},
				Variables:   cloudplatform.Variables{},
			}
			if tc.deleter != "" {
				identities = append(identities, "deleter")
				doc.Identities["deleter"] = tc.deleter
			}
			if tc.vars != nil {
				doc.Variables = tc.vars
			}
			raw, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			input := filepath.Join(t.TempDir(), "fixture.json")
			if err := os.WriteFile(input, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := cloudplatform.ReadFixtureInputs(input, tc.cloud, required, identities, credentials[tc.cloud])
			if tc.problem != "" {
				if !errors.Is(err, cloudplatform.ErrInputs) || !strings.Contains(err.Error(), tc.problem) || strings.Contains(err.Error(), dir) {
					t.Fatalf("expected %q without the private credential path, got %v", tc.problem, err)
				}
				return
			}
			if err != nil || got.Identities["writer"] != tc.writer || got.Identities["deleter"] != tc.deleter {
				t.Fatalf("test identity references were rejected or changed: %v", err)
			}
		})
	}
}
