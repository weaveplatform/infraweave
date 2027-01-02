package runnerimage

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// copyRepository copies the repository's deploy/images, without
// __pycache__, its bake file and its generated pins below dir, which becomes a root
// Generate and Recipe read as they read the repository.
func copyRepository(t *testing.T, dir string) string {
	t.Helper()
	err := repofiles.Walk(t, Directory, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "__pycache__" {
			return filepath.SkipDir
		}
		if !d.Type().IsRegular() {
			return nil
		}
		content, err := repofiles.Read(t, p)
		if err != nil {
			return err
		}
		writeFile(t, dir, filepath.ToSlash(p), string(content))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	bake, err := repofiles.Read(t, image.BakeFile)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, image.BakeFile, string(bake))
	pins, err := repofiles.Read(t, Generated)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, Generated, string(pins))
	return dir
}

// writeFile writes content to rel, slash-separated, below dir.
func writeFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// readFile reads rel, slash-separated, below dir.
func readFile(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := repofiles.Read(t, filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// editJSON rewrites the JSON file rel below dir with edit.
func editJSON(t *testing.T, dir, rel string, edit func(map[string]any)) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(t, dir, rel)), &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, rel, string(raw)+"\n")
}

// pinOpentofuDefault makes version root's OpenTofu default, the only one
// seen and without other versions, so a refresh that finds a newer
// release replaces it whatever the committed inputs hold.
func pinOpentofuDefault(t *testing.T, root, version string) {
	t.Helper()
	editJSON(t, root, Directory+"/"+upstreamFile, func(m map[string]any) {
		object(m, "seen")["opentofu"] = []any{version}
	})
	editJSON(t, root, Directory+"/"+versionsFile, func(m map[string]any) {
		m["cohorts"] = map[string]any{}
		tool := object(m, "tools", "opentofu")
		tool["version"] = version
		tool["sha256"] = map[string]any{
			"tofu_" + version + "_linux_amd64.zip": strings.Repeat("c", 64),
			"tofu_" + version + "_linux_arm64.zip": strings.Repeat("c", 64),
		}
	})
}

// object is m[keys...], each an object.
func object(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		m, _ = m[k].(map[string]any)
	}
	return m
}

// wantError fails t unless err is an ErrRunnerImage whose text holds want.
func wantError(t *testing.T, what string, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: %v; want an error containing %q", what, err, want)
	}
}
