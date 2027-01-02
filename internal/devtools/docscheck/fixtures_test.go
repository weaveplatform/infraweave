package docscheck

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func documentFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := repofiles.Read(t, filepath.Join("docs/implementation/testdata/docscheck", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}
