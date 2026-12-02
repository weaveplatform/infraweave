package affected

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repository is the module this package is part of.
var repository = filepath.Join("..", "..", "..")

// notRead are the strings in test files that spell an existing path
// without the test reading it, each as file: pattern, with why. An entry
// that no test file spells any more fails the test, so the list cannot
// outlive what it excuses.
var notRead = map[string]string{
	"internal/agent/launcher/internal_test.go: internal/agent/**":                       `".." is a run name the launcher refuses`,
	"internal/agent/source/source_test.go: internal/**":                                 `"../.." is a project root the source refuses`,
	"internal/policies/internal/inputs/plan_test.go: internal/policies/internal/**":     `".." is a changed path the input refuses`,
	"internal/runs/internal/core/report/report_test.go: internal/runs/internal/core/**": `".." is an upload name the report refuses`,

	"internal/platform/objectstore/objectstore_test.go: internal/platform/objectstore/**":           `"a/.." is a key the store refuses`,
	"internal/platform/objectstore/objectstore_test.go: internal/platform/objectstore/s3/**":        "s3 is a driver's name in the settings",
	"internal/platform/objectstore/objectstore_test.go: internal/platform/objectstore/gcs/**":       "gcs is a driver's name in the settings",
	"internal/platform/objectstore/objectstore_test.go: internal/platform/objectstore/azureblob/**": "azureblob is a driver's name in the settings",
	"internal/platform/objectstore/objectstore_test.go: internal/platform/objectstore/fs/**":        "fs is a driver's name in the settings",

	"internal/platform/crypt/kek/kek_test.go: internal/platform/crypt/kek/awskms/**":  "awskms is a provider's name in the settings",
	"internal/platform/crypt/kek/kek_test.go: internal/platform/crypt/kek/gcpkms/**":  "gcpkms is a provider's name in the settings",
	"internal/platform/crypt/kek/kek_test.go: internal/platform/crypt/kek/azurekv/**": "azurekv is a provider's name in the settings",
	"internal/platform/crypt/kek/kek_test.go: internal/platform/crypt/kek/vault/**":   "vault is a provider's name in the settings",
}

// TestUnitRepositoryReads fails when a test file of this repository names
// a path outside its package that the input map does not lead back to the
// package: a change to that path would not select the test that reads
// it.
func TestUnitRepositoryReads(t *testing.T) {
	g, err := Load(t.Context(), repository)
	if err != nil {
		t.Fatal(err)
	}
	m, err := ReadMap(filepath.Join(repository, MapFile))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := NewPlan(g, m)
	if err != nil {
		t.Fatal(err)
	}
	reads, err := Reads(g, repository)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "git", "ls-files", "-z")
	cmd.Dir = repository
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	files := strings.Split(strings.TrimRight(string(out), "\x00"), "\x00")

	excused := map[string]bool{}
	for _, u := range plan.Unmapped(reads, files) {
		key := u.File + ": " + u.Pattern
		if _, ok := notRead[key]; ok {
			excused[key] = true
			continue
		}
		t.Errorf("%s:%d names %s, and a change to %s (%d files in all) would not select %s; name the package in %s",
			u.File, u.Line, u.Pattern, u.Files[0], len(u.Files), strings.TrimPrefix(u.Package, g.Module+"/"), MapFile)
	}
	for key := range notRead {
		if !excused[key] {
			t.Errorf("notRead excuses %q, which no test file names uncovered any more", key)
		}
	}
}
