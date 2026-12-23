package modulesmanifest_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/agent/modulesmanifest"
)

// TestUnitResolvedRegistryModules checks that the manifests the pinned
// terraform get and tofu get wrote for testdata's configuration, which
// calls one registry module twice, its submodule, a local module and a
// Git module, answer the registry module once, without its submodule's
// path; that a directory never initialized answers none; and that a
// manifest that cannot be read is an error naming it.
func TestUnitResolvedRegistryModules(t *testing.T) {
	for dir, host := range map[string]string{"terraform": "registry.terraform.io", "tofu": "registry.opentofu.org"} {
		got, err := modulesmanifest.Resolved(filepath.Join("testdata", dir))
		want := []modulesmanifest.Module{{Source: host + "/terraform-aws-modules/vpc/aws", Version: "6.9.0"}}
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("Resolved(%s) = %v, %v; want %v", dir, got, err, want)
		}
	}
	if got, err := modulesmanifest.Resolved(t.TempDir()); err != nil || len(got) != 0 {
		t.Errorf("Resolved of a directory with no manifest = %v, %v; want none", got, err)
	}
	manifest := filepath.Join(".terraform", "modules", "modules.json")
	if _, err := modulesmanifest.Resolved(filepath.Join("testdata", "malformed")); err == nil || !strings.Contains(err.Error(), manifest) {
		t.Errorf("Resolved of a malformed manifest = %v, want an error naming %s", err, manifest)
	}
	unreadable := t.TempDir()
	if err := os.MkdirAll(filepath.Join(unreadable, manifest), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := modulesmanifest.Resolved(unreadable); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Resolved of a manifest that is a directory = %v, want its read's error", err)
	}
}
