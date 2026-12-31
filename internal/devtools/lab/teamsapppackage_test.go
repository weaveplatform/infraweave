package lab

import (
	"archive/zip"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnitTheTestsTeamsAppIsPackedForItsBot(t *testing.T) {
	file := filepath.Join(t.TempDir(), "app.zip")
	tl, _ := labTools(t, t.TempDir())
	if out, errOut, code := runWith(t, tl, "teams-app-package", "22222222-2222-4222-8222-222222222222", file); code != 0 || out != file+"\n" {
		t.Fatalf("teams-app-package = %d, %q, %q", code, out, errOut)
	}
	z, err := zip.OpenReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = z.Close() }()
	if len(z.File) != 3 || z.File[0].Name != "manifest.json" {
		t.Errorf("the package holds %d files", len(z.File))
	}
	for _, args := range [][]string{{"infraweave", file}, {"22222222-2222-4222-8222-222222222222", filepath.Join(file, "none", "app.zip")}, {"22222222-2222-4222-8222-222222222222"}} {
		if _, errOut, code := runWith(t, tl, append([]string{"teams-app-package"}, args...)...); code != 1 || strings.TrimSpace(errOut) == "" {
			t.Errorf("teams-app-package %q = %d, %q", args, code, errOut)
		}
	}
}
