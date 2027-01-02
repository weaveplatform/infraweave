package openapibundle

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/openapibundle"
)

func TestUnitBundleAll(t *testing.T) {
	root := t.TempDir()
	if err := os.CopyFS(filepath.Join(root, "beta"), repofiles.FS(t, "test/openapibundle/testdata/ok")); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(root, "alpha"), repofiles.FS(t, "test/openapibundle/testdata/ok")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("x"), filePerm); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	done, err := BundleAll(root, out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(done, ",") != "alpha,beta" {
		t.Errorf("services = %v", done)
	}
	data, err := repofiles.Read(t, filepath.Join(out, "beta.openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "api/src/beta/") {
		t.Errorf("header names the wrong service:\n%.120s", data)
	}

	if _, err := BundleAll(filepath.Join(root, "missing"), out); err == nil {
		t.Error("missing source root: want error")
	}
	if err := os.Remove(filepath.Join(root, "alpha", openapibundle.InfoFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := BundleAll(
		root,
		out,
	); !errors.Is(err, openapibundle.ErrNoInfo) ||
		!strings.HasPrefix(err.Error(), "alpha: ") {
		t.Errorf("broken service: got %v", err)
	}
	if err := os.RemoveAll(filepath.Join(root, "alpha")); err != nil {
		t.Fatal(err)
	}
	if _, err := BundleAll(root, filepath.Join(out, "missing")); err == nil {
		t.Error("unwritable output: want error")
	}
}
