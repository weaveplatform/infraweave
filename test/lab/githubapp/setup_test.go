package githubapp

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/private"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func TestUnitAppSetupFileIsNewPrivateAndNeverPrinted(t *testing.T) {
	one, _ := appKeyFixture(t)
	key, err := DeriveAppKey("42", one)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "secret")
	var output bytes.Buffer
	if err := WriteAppSetup(path, "42", one, &output); err != nil {
		t.Fatal(err)
	}
	data, err := repofiles.Read(t, path)
	if err != nil || string(data) != key.Secret()+"\n" {
		t.Fatal("private setup file does not contain the derived key")
	}
	if err := private.Check(path); err != nil {
		t.Fatal("setup file is not private")
	}
	if strings.Contains(output.String(), key.Secret()) || strings.Contains(output.String(), string(one)) || !strings.Contains(output.String(), key.Readiness) {
		t.Fatal("setup output is not public metadata only")
	}
	if err := WriteAppSetup(path, "42", one, &output); !errors.Is(err, ErrHook) {
		t.Fatal("setup replaced an existing file")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteAppSetup(link, "42", one, &output); !errors.Is(err, ErrHook) {
		t.Fatal("setup followed an existing symlink")
	}
	unchanged, err := repofiles.Read(t, path)
	if err != nil || !bytes.Equal(data, unchanged) {
		t.Fatal("refused setup changed the original file")
	}
}
