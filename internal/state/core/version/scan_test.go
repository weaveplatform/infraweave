package version

import (
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/state/statetest"
)

// TestUnitImportable checks which state files an import takes, by what
// each says of itself, while a write takes every plain or encrypted
// state whatever its version.
//
// ref: decision 0010 § "Upload, import and download URLs"
func TestUnitImportable(t *testing.T) {
	for body, want := range map[string]bool{
		statetest.PlainState:                true,
		statetest.EncryptedState:            true,
		statetest.RecordedEncryptedState(t): true,
		`{"version":4,"serial":0,"lineage":"l","resources":[{"version":[4]}]}`: true,
		`{"version":4.0,"serial":1,"lineage":"l"}`:                             false,
		`{"version":{"major":4},"serial":1,"lineage":"l"}`:                     false,
		`{"version":["4"],"serial":1,"lineage":"l"}`:                           false,
		`{"version":5,"serial":1,"lineage":"l"}`:                               false,
	} {
		m, err := scan(strings.NewReader(body))
		if err != nil || m.Importable() != want {
			t.Errorf("%s: importable %t, %v; want %t", body, m.Importable(), err, want)
		}
	}
}
