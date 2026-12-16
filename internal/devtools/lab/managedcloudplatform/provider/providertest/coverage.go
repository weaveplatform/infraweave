package providertest

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// CoverageSubject is a provider whose cloud collects coverage, with a
// hosting deployment its cloud holds.
type CoverageSubject struct {
	Provider   provider.Provider
	Deployment provider.Deployment
}

// RunCoverage holds s to the coverage contract: the zero Deployment is
// wired; a fetch before any flush writes nothing; a flush and then a
// fetch writes meta and counters files, each in a directory of its host
// name; and a second fetch writes nothing, since the first deleted what
// it downloaded.
func RunCoverage(t *testing.T, s CoverageSubject) {
	t.Helper()
	if err := s.Provider.FlushCoverage(t.Context(), provider.Deployment{}); err != nil {
		t.Fatalf("FlushCoverage of the zero Deployment = %v, want wired", err)
	}
	fetch := func(what string) []string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "coverage")
		if err := s.Provider.FetchCoverage(t.Context(), s.Deployment, dir); err != nil {
			t.Fatalf("FetchCoverage %s = %v", what, err)
		}
		return files(t, dir)
	}
	if got := fetch("before a flush"); len(got) != 0 {
		t.Errorf("FetchCoverage before a flush wrote %v", got)
	}
	if err := s.Provider.FlushCoverage(t.Context(), s.Deployment); err != nil {
		t.Fatalf("FlushCoverage = %v", err)
	}
	got := fetch("after a flush")
	var meta, counters int
	for _, f := range got {
		host, name, ok := strings.Cut(f, "/")
		switch {
		case !ok || host == "" || strings.Contains(name, "/"):
			t.Errorf("FetchCoverage wrote %s, not <host>/<file>", f)
		case strings.HasPrefix(name, "covmeta."):
			meta++
		case strings.HasPrefix(name, "covcounters."):
			counters++
		default:
			t.Errorf("FetchCoverage wrote %s, which is no coverage file", f)
		}
	}
	if meta == 0 || counters == 0 {
		t.Errorf("FetchCoverage after a flush wrote %v, want meta and counters files", got)
	}
	if again := fetch("a second time"); len(again) != 0 {
		t.Errorf("a second FetchCoverage wrote %v: the first left its objects", again)
	}
}

// files are the regular files below dir, slash-separated and relative.
func files(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return out
}
